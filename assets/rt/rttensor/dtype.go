package rttensor

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"aether/assets/rt"
)

// DType 表示张量的底层存储精度。默认零值为 DTypeF32（float32），保持与现有代码完全兼容。
type DType uint8

const (
	DTypeF32  DType = iota // 4 字节 IEEE 754 float32
	DTypeF16               // 2 字节 IEEE 754 float16
	DTypeBF16              // 2 字节 Brain Float16 (bfloat16)
)

func (d DType) String() string {
	switch d {
	case DTypeF16:
		return "float16"
	case DTypeBF16:
		return "bfloat16"
	default:
		return "float32"
	}
}

func (d DType) elemSize() int {
	if d == DTypeF16 || d == DTypeBF16 {
		return 2
	}
	return 4
}

func parseDType(name string) DType {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "float32", "fp32", "f32", "float":
		return DTypeF32
	case "float16", "fp16", "f16", "half":
		return DTypeF16
	case "bfloat16", "bf16":
		return DTypeBF16
	}
	rt.Raise("ValueError", "未知的精度类型 %s（支持 \"float32\"、\"float16\"、\"bfloat16\"）", rt.QuoteStr(name))
	return DTypeF32
}

// ===== IEEE 754 FP16 与 BFloat16 编解码（舍入到最近偶数） =====

// floatToBF16 把 float32 舍入（round-to-nearest-even）为 bfloat16。
func floatToBF16(f float32) uint16 {
	bits := math.Float32bits(f)
	if (bits & 0x7fffffff) > 0x7f800000 {
		// NaN：保持 quiet NaN
		return uint16(bits>>16) | 0x0040
	}
	roundingBias := uint32(0x7fff) + ((bits >> 16) & 1)
	return uint16((bits + roundingBias) >> 16)
}

// bf16ToFloat 把 bfloat16 还原为 float32。
func bf16ToFloat(b uint16) float32 {
	return math.Float32frombits(uint32(b) << 16)
}

// floatToHalf 把 float32 舍入（round-to-nearest-even）为 IEEE 754 float16。
func floatToHalf(f float32) uint16 {
	bits := math.Float32bits(f)
	sign := uint16((bits >> 16) & 0x8000)
	exp := int((bits>>23)&0xff) - 127
	mant := bits & 0x007fffff

	if exp == 128 {
		// Inf 或 NaN
		if mant == 0 {
			return sign | 0x7c00
		}
		hMant := uint16(mant >> 13)
		if hMant == 0 {
			hMant = 1
		}
		return sign | 0x7c00 | hMant
	}
	if exp > 15 {
		// 上溢到 ±Inf
		return sign | 0x7c00
	}
	if exp < -14 {
		// 下溢到非规格化数或 0
		if exp < -25 {
			return sign
		}
		mant |= 0x00800000
		shift := uint(-exp - 14 + 13) // 14..24
		halfBit := uint32(1) << (shift - 1)
		rem := mant & ((uint32(1) << shift) - 1)
		hMant := mant >> shift
		if rem > halfBit || (rem == halfBit && (hMant&1) != 0) {
			hMant++
		}
		return sign | uint16(hMant)
	}
	// 规格化数：23 位尾数舍入到 10 位
	hExp := uint32(exp+15) << 10
	hMant := mant >> 13
	rem := mant & 0x1fff
	if rem > 0x1000 || (rem == 0x1000 && (hMant&1) != 0) {
		hMant++
		if hMant == 0x400 {
			hMant = 0
			hExp += 0x0400
			if hExp >= 0x7c00 {
				return sign | 0x7c00
			}
		}
	}
	return sign | uint16(hExp|hMant)
}

func f32ToU16(src []float32, dt DType) []uint16 {
	n := len(src)
	out := make([]uint16, n)
	if dt == DTypeBF16 {
		parallelFor(n, 4096, func(lo, hi int) {
			for i := lo; i < hi; i++ {
				out[i] = floatToBF16(src[i])
			}
		})
	} else {
		parallelFor(n, 4096, func(lo, hi int) {
			for i := lo; i < hi; i++ {
				out[i] = floatToHalf(src[i])
			}
		})
	}
	return out
}

func u16ToF32(src []uint16, dt DType) []float32 {
	n := len(src)
	out := make([]float32, n)
	if dt == DTypeBF16 {
		parallelFor(n, 4096, func(lo, hi int) {
			for i := lo; i < hi; i++ {
				out[i] = bf16ToFloat(src[i])
			}
		})
	} else {
		parallelFor(n, 4096, func(lo, hi int) {
			for i := lo; i < hi; i++ {
				out[i] = halfToFloat(src[i])
			}
		})
	}
	return out
}

// ===== 原生 FP16 / BF16 存储（CPU []uint16，GPU 按每 2 个 uint16 打包进 1 个 float32 槽位，显存减半） =====

func fromHost16(dev backend, shape []int, data []uint16, dt DType) *Tensor {
	if numel(shape) != len(data) {
		rt.Raise("ValueError", "数据有 %d 个元素，与形状 %s 不一致", len(data), shapeStr(shape))
	}
	st := uploadU16(dev, data, dt)
	return &Tensor{shape: append([]int(nil), shape...), n: len(data), st: st}
}

func uploadU16(dev backend, data []uint16, dt DType) *storage {
	if g, ok := dev.(*gpuBackend); ok {
		packed := make([]float32, (len(data)+1)/2)
		if len(data) > 0 {
			copy(unsafe.Slice((*uint16)(unsafe.Pointer(&packed[0])), len(packed)*2), data)
		}
		st := g.upload(packed)
		st.dtype = dt
		return st
	}
	buf := make([]uint16, len(data))
	copy(buf, data)
	return &storage{dev: cpuDev, dtype: dt, cpu16: buf}
}

func downloadU16(st *storage, n int) []uint16 {
	if st.dev == cpuDev {
		out := make([]uint16, n)
		copy(out, st.cpu16[:n])
		return out
	}
	packed := st.dev.download(st, (n+1)/2)
	if n == 0 {
		return nil
	}
	raw := unsafe.Slice((*uint16)(unsafe.Pointer(&packed[0])), len(packed)*2)
	out := make([]uint16, n)
	copy(out, raw[:n])
	return out
}

// host16 返回张量在目标 16 位精度下的原生 uint16 切片（若本身同精度直接下载，不经过 float32）。
func (t *Tensor) host16() []uint16 {
	return downloadU16(t.st, t.n)
}

// f32 返回 float32 视图（若已是 float32 则 O(1) 原样返回；若为 fp16/bf16 则在同设备上解码为 float32）。
func (t *Tensor) f32() *Tensor {
	if t.st.dtype == DTypeF32 {
		return t
	}
	return fromHost(t.dev(), t.shape, t.host())
}

// castRaw 在不记录计算图的情况下将张量转换到目标精度 dt。
func (t *Tensor) castRaw(dt DType) *Tensor {
	if t.st.dtype == dt {
		return &Tensor{shape: append([]int(nil), t.shape...), n: t.n, st: t.st}
	}
	if dt == DTypeF32 {
		return fromHost(t.dev(), t.shape, t.host())
	}
	return fromHost16(t.dev(), t.shape, f32ToU16(t.host(), dt), dt)
}

// DTypeName 返回张量的精度名称："float32"、"float16" 或 "bfloat16"。
func (t *Tensor) DTypeName() string { return t.st.dtype.String() }

// Nbytes 返回张量底层存储占用的字节数（float32 为 4×numel，fp16/bf16 为 2×numel）。
func (t *Tensor) Nbytes() int { return t.n * t.st.dtype.elemSize() }

// ToDType 将张量转换到指定精度（"float32"、"float16"、"bfloat16"），支持自动求导。
func (t *Tensor) ToDType(name string) *Tensor {
	dt := parseDType(name)
	return t.castTo(dt)
}

func (t *Tensor) castTo(dt DType) *Tensor {
	if t.st.dtype == dt {
		return t
	}
	srcDT := t.st.dtype
	out := t.castRaw(dt)
	return record(out, "cast_"+dt.String(), []*Tensor{t}, func(g *Tensor) []*Tensor {
		return []*Tensor{g.castRaw(srcDT)}
	})
}

func (t *Tensor) Half() *Tensor     { return t.castTo(DTypeF16) }
func (t *Tensor) BFloat16() *Tensor { return t.castTo(DTypeBF16) }
func (t *Tensor) Float() *Tensor    { return t.castTo(DTypeF32) }

// ModuleToDType 将模块中的所有参数与缓冲区原地转换到指定精度（"float32"、"float16"、"bfloat16"）。
func ModuleToDType(root any, name string) {
	dt := parseDType(name)
	for _, p := range NamedTensors(root).S {
		t := p.V1
		if t.st.dtype == dt {
			continue
		}
		converted := t.castRaw(dt)
		t.st = converted.st
		if t.grad != nil && t.grad.st.dtype != dt {
			t.grad = t.grad.castRaw(dt)
		}
	}
}

// ===== 自动混合精度（AMP / autocast）上下文管理器 =====

var (
	autocastActive atomic.Bool
	autocastMu     sync.Mutex
	autocastStack  []DType
)

func currentAutocast() (DType, bool) {
	if !autocastActive.Load() {
		return DTypeF32, false
	}
	autocastMu.Lock()
	defer autocastMu.Unlock()
	if len(autocastStack) == 0 {
		return DTypeF32, false
	}
	dt := autocastStack[len(autocastStack)-1]
	return dt, dt != DTypeF32
}

// AutocastCtx 用于 with tensor.autocast("bfloat16"): 块内自动混合精度计算。
// 矩阵乘法、线性层与卷积自动以半精度（fp16/bf16）输入并输出半精度激活（累加保持 fp32）；
// Softmax、LayerNorm、RMSNorm、BatchNorm 与损失函数保持 fp32 以防数值溢出。
type AutocastCtx struct {
	dtype   DType
	enabled bool
}

func Autocast(dtype string, enabled bool) *AutocastCtx {
	dt := DTypeF32
	if enabled {
		dt = parseDType(dtype)
	}
	return &AutocastCtx{dtype: dt, enabled: enabled}
}

func (a *AutocastCtx) Enter() {
	autocastMu.Lock()
	if a.enabled {
		autocastStack = append(autocastStack, a.dtype)
	} else {
		autocastStack = append(autocastStack, DTypeF32)
	}
	autocastActive.Store(true)
	autocastMu.Unlock()
}

func (a *AutocastCtx) Exit() {
	autocastMu.Lock()
	if len(autocastStack) > 0 {
		autocastStack = autocastStack[:len(autocastStack)-1]
	}
	autocastActive.Store(len(autocastStack) > 0)
	autocastMu.Unlock()
}

func (a *AutocastCtx) String() string {
	if !a.enabled {
		return "<autocast(disabled)>"
	}
	return fmt.Sprintf("<autocast(%s)>", a.dtype.String())
}

func IsAutocastEnabled() bool {
	_, ok := currentAutocast()
	return ok
}

func AutocastDType() string {
	dt, _ := currentAutocast()
	return dt.String()
}

// ===== GradScaler：FP16 混合精度训练动态损失缩放器 =====

type GradScaler struct {
	scale          float64
	growthFactor   float64
	backoffFactor  float64
	growthInterval int
	enabled        bool
	growthTracker  int
	foundInf       bool
}

func NewGradScaler(initScale, growthFactor, backoffFactor float64, growthInterval int, enabled bool) *GradScaler {
	if initScale <= 0 {
		initScale = 65536.0
	}
	if growthFactor <= 1.0 {
		growthFactor = 2.0
	}
	if backoffFactor <= 0.0 || backoffFactor >= 1.0 {
		backoffFactor = 0.5
	}
	if growthInterval < 1 {
		growthInterval = 2000
	}
	return &GradScaler{
		scale:          initScale,
		growthFactor:   growthFactor,
		backoffFactor:  backoffFactor,
		growthInterval: growthInterval,
		enabled:        enabled,
	}
}

func (s *GradScaler) GetScale() float64 { return s.scale }
func (s *GradScaler) IsEnabled() bool   { return s.enabled }

// Scale 将标量损失乘以当前缩放因子，防止 FP16 反向梯度下溢为 0。
func (s *GradScaler) Scale(loss *Tensor) *Tensor {
	if !s.enabled {
		return loss
	}
	return loss.MulScalar(s.scale)
}

// Step 对优化器中所有参数梯度除以缩放因子并检测 Inf/NaN；若梯度全部有限则执行 opt.Step() 并返回 true，
// 否则跳过本次参数更新并返回 false。
func (s *GradScaler) Step(optAny any) bool {
	opt, ok := optAny.(*Optimizer)
	if !ok || opt == nil {
		rt.Raise("TypeError", "GradScaler.step 需要传入 Optimizer 对象")
	}
	if !s.enabled {
		opt.Step()
		return true
	}
	s.foundInf = false
	invScale := 1.0 / s.scale
	withNoGrad(func() {
		for _, p := range opt.params {
			if p.grad == nil {
				continue
			}
			h := p.grad.host()
			for _, v := range h {
				if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
					s.foundInf = true
					return
				}
			}
		}
		if s.foundInf {
			return
		}
		for _, p := range opt.params {
			if p.grad != nil {
				dt := p.grad.st.dtype
				unscaled := p.grad.f32().MulScalar(invScale)
				if dt != DTypeF32 {
					unscaled = unscaled.castRaw(dt)
				}
				p.grad = unscaled
			}
		}
	})
	if s.foundInf {
		return false
	}
	opt.Step()
	return true
}

// Update 根据最近一次 Step 是否检测到梯度溢出动态调整缩放因子。
func (s *GradScaler) Update() {
	if !s.enabled {
		return
	}
	if s.foundInf {
		s.scale = max(1.0, s.scale*s.backoffFactor)
		s.growthTracker = 0
		s.foundInf = false
		return
	}
	s.growthTracker++
	if s.growthTracker >= s.growthInterval {
		s.scale *= s.growthFactor
		s.growthTracker = 0
	}
}

func (s *GradScaler) String() string {
	return fmt.Sprintf("GradScaler(scale=%g, enabled=%v)", s.scale, s.enabled)
}
