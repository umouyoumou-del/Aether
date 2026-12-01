//go:build (linux || darwin) && cgo

package rtaura

/*
#cgo linux LDFLAGS: -ldl
#include <dlfcn.h>
#include <stdint.h>
#include <stdlib.h>

typedef struct {
    int         isa;
    const char* isa_name;
    const char* arch;
    uint32_t    isa_mask;
    int         logical_cores;
    int         active_threads;
} c_aura_info_t;

typedef void (*fn_aura_info)(c_aura_info_t*);
typedef int  (*fn_aura_set_threads)(int);
typedef int  (*fn_aura_select_isa)(int);
typedef void (*fn_aura_gemm_f32)(const float*, const float*, float*, int, int, int);
typedef void (*fn_aura_quantize_q8_0)(const float*, uint8_t*, int, int);
typedef void (*fn_aura_dequant_q8_0)(const uint8_t*, float*, int, int);
typedef void (*fn_aura_gemv_q8_0)(const uint8_t*, const float*, float*, int, int, int);
typedef void (*fn_aura_rmsnorm_f32)(const float*, const float*, float*, int, int, float);
typedef void (*fn_aura_silu_mul_f32)(const float*, const float*, float*, int);
typedef void (*fn_aura_softmax_f32)(const float*, float*, int, int);
typedef void (*fn_aura_sdpa_f32)(const float*, const float*, const float*, float*, int, int, int, int, int, float, int);

static void call_aura_info(void* f, c_aura_info_t* out) { ((fn_aura_info)f)(out); }
static int  call_aura_set_threads(void* f, int n) { return ((fn_aura_set_threads)f)(n); }
static int  call_aura_select_isa(void* f, int isa) { return ((fn_aura_select_isa)f)(isa); }
static void call_aura_gemm_f32(void* f, const float* a, const float* b, float* c, int m, int n, int k) {
    ((fn_aura_gemm_f32)f)(a, b, c, m, n, k);
}
static void call_aura_quantize_q8_0(void* f, const float* src, uint8_t* dst, int rows, int cols) {
    ((fn_aura_quantize_q8_0)f)(src, dst, rows, cols);
}
static void call_aura_dequant_q8_0(void* f, const uint8_t* src, float* dst, int rows, int cols) {
    ((fn_aura_dequant_q8_0)f)(src, dst, rows, cols);
}
static void call_aura_gemv_q8_0(void* f, const uint8_t* w, const float* x, float* out, int rows, int cols, int tokens) {
    ((fn_aura_gemv_q8_0)f)(w, x, out, rows, cols, tokens);
}
static void call_aura_rmsnorm_f32(void* f, const float* x, const float* w, float* out, int rows, int d, float eps) {
    ((fn_aura_rmsnorm_f32)f)(x, w, out, rows, d, eps);
}
static void call_aura_silu_mul_f32(void* f, const float* g, const float* u, float* out, int n) {
    ((fn_aura_silu_mul_f32)f)(g, u, out, n);
}
static void call_aura_softmax_f32(void* f, const float* x, float* out, int rows, int cols) {
    ((fn_aura_softmax_f32)f)(x, out, rows, cols);
}
static void call_aura_sdpa_f32(void* f, const float* q, const float* k, const float* v, float* out,
                               int ql, int kvl, int nh, int nkvh, int hd, float scale, int causal) {
    ((fn_aura_sdpa_f32)f)(q, k, v, out, ql, kvl, nh, nkvh, hd, scale, causal);
}
*/
import "C"

import (
	"os"
	"path/filepath"
	"sync"
	"unsafe"
)

type auraSyms struct {
	libPath      string
	info         unsafe.Pointer
	setThreads   unsafe.Pointer
	selectISA    unsafe.Pointer
	gemmF32      unsafe.Pointer
	quantQ8      unsafe.Pointer
	dequantQ8    unsafe.Pointer
	gemvQ8       unsafe.Pointer
	rmsnormF32   unsafe.Pointer
	siluMulF32   unsafe.Pointer
	softmaxF32   unsafe.Pointer
	sdpaF32      unsafe.Pointer
}

var (
	auraOnce sync.Once
	syms     *auraSyms
)

func candidatePaths() []string {
	var paths []string
	if p := os.Getenv("AURA_LIB_PATH"); p != "" {
		paths = append(paths, p)
	}
	if d := os.Getenv("AURA_DIR"); d != "" {
		paths = append(paths, filepath.Join(d, "libaura.so"), filepath.Join(d, "libaura.dylib"))
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		paths = append(paths, filepath.Join(dir, "libaura.so"), filepath.Join(dir, "..", "libaura.so"))
	}
	if wd, err := os.Getwd(); err == nil {
		paths = append(paths,
			filepath.Join(wd, "libaura.so"),
			filepath.Join(wd, "aura", "libaura.so"),
			filepath.Join(wd, "..", "aura_repo", "libaura.so"),
			filepath.Join(wd, "..", "AURA", "libaura.so"),
		)
	}
	paths = append(paths,
		"/root/aura_repo/libaura.so",
		"/usr/local/lib/libaura.so",
		"libaura.so",
		"libaura.dylib",
	)
	return paths
}

func loadAura() *auraSyms {
	auraOnce.Do(func() {
		var lib unsafe.Pointer
		var loaded string
		for _, p := range candidatePaths() {
			cp := C.CString(p)
			lib = C.dlopen(cp, C.RTLD_NOW|C.RTLD_LOCAL)
			C.free(unsafe.Pointer(cp))
			if lib != nil {
				loaded = p
				break
			}
		}
		if lib == nil {
			return
		}
		sym := func(name string) unsafe.Pointer {
			cn := C.CString(name)
			ptr := C.dlsym(lib, cn)
			C.free(unsafe.Pointer(cn))
			return ptr
		}
		s := &auraSyms{
			libPath:    loaded,
			info:       sym("aura_info"),
			setThreads: sym("aura_set_threads"),
			selectISA:  sym("aura_select_isa"),
			gemmF32:    sym("aura_gemm_f32"),
			quantQ8:    sym("aura_quantize_q8_0"),
			dequantQ8:  sym("aura_dequant_q8_0"),
			gemvQ8:     sym("aura_gemv_q8_0"),
			rmsnormF32: sym("aura_rmsnorm_f32"),
			siluMulF32: sym("aura_silu_mul_f32"),
			softmaxF32: sym("aura_softmax_f32"),
			sdpaF32:    sym("aura_sdpa_f32"),
		}
		if s.gemmF32 != nil && s.info != nil {
			syms = s
		}
	})
	return syms
}

// Available returns true when libaura.so is loaded and not disabled via AETHER_DISABLE_AURA=1.
func Available() bool {
	if os.Getenv("AETHER_DISABLE_AURA") == "1" {
		return false
	}
	return loadAura() != nil
}

// Info queries runtime hardware & active ISA information from libaura.
func Info() (arch, isaName, libPath string, isa, cores, threads int, ok bool) {
	if !Available() {
		return "", "", "", 0, 0, 0, false
	}
	s := loadAura()
	if s == nil || s.info == nil {
		return "", "", "", 0, 0, 0, false
	}
	var st C.c_aura_info_t
	C.call_aura_info(s.info, &st)
	if st.arch != nil {
		arch = C.GoString(st.arch)
	}
	if st.isa_name != nil {
		isaName = C.GoString(st.isa_name)
	}
	return arch, isaName, s.libPath, int(st.isa), int(st.logical_cores), int(st.active_threads), true
}

func SetThreads(n int) int {
	s := loadAura()
	if s == nil || s.setThreads == nil {
		return 0
	}
	return int(C.call_aura_set_threads(s.setThreads, C.int(n)))
}

func SelectISA(isa int) bool {
	s := loadAura()
	if s == nil || s.selectISA == nil {
		return false
	}
	return C.call_aura_select_isa(s.selectISA, C.int(isa)) == 0
}

func GemmF32(a, b, c []float32, m, n, k int) bool {
	s := loadAura()
	if s == nil || s.gemmF32 == nil || m <= 0 || n <= 0 || k <= 0 {
		return false
	}
	C.call_aura_gemm_f32(
		s.gemmF32,
		(*C.float)(unsafe.Pointer(&a[0])),
		(*C.float)(unsafe.Pointer(&b[0])),
		(*C.float)(unsafe.Pointer(&c[0])),
		C.int(m), C.int(n), C.int(k),
	)
	return true
}

func QuantizeQ8_0(src []float32, dst []byte, rows, cols int) bool {
	s := loadAura()
	if s == nil || s.quantQ8 == nil || rows <= 0 || cols <= 0 {
		return false
	}
	C.call_aura_quantize_q8_0(
		s.quantQ8,
		(*C.float)(unsafe.Pointer(&src[0])),
		(*C.uint8_t)(unsafe.Pointer(&dst[0])),
		C.int(rows), C.int(cols),
	)
	return true
}

func DequantQ8_0(src []byte, dst []float32, rows, cols int) bool {
	s := loadAura()
	if s == nil || s.dequantQ8 == nil || rows <= 0 || cols <= 0 {
		return false
	}
	C.call_aura_dequant_q8_0(
		s.dequantQ8,
		(*C.uint8_t)(unsafe.Pointer(&src[0])),
		(*C.float)(unsafe.Pointer(&dst[0])),
		C.int(rows), C.int(cols),
	)
	return true
}

func GemvQ8_0(w []byte, x, out []float32, rows, cols, tokens int) bool {
	s := loadAura()
	if s == nil || s.gemvQ8 == nil || rows <= 0 || cols <= 0 || tokens <= 0 {
		return false
	}
	C.call_aura_gemv_q8_0(
		s.gemvQ8,
		(*C.uint8_t)(unsafe.Pointer(&w[0])),
		(*C.float)(unsafe.Pointer(&x[0])),
		(*C.float)(unsafe.Pointer(&out[0])),
		C.int(rows), C.int(cols), C.int(tokens),
	)
	return true
}

func RMSNormF32(x, w, out []float32, rows, d int, eps float32) bool {
	s := loadAura()
	if s == nil || s.rmsnormF32 == nil || rows <= 0 || d <= 0 {
		return false
	}
	C.call_aura_rmsnorm_f32(
		s.rmsnormF32,
		(*C.float)(unsafe.Pointer(&x[0])),
		(*C.float)(unsafe.Pointer(&w[0])),
		(*C.float)(unsafe.Pointer(&out[0])),
		C.int(rows), C.int(d), C.float(eps),
	)
	return true
}

func SiLUMulF32(gate, up, out []float32, n int) bool {
	s := loadAura()
	if s == nil || s.siluMulF32 == nil || n <= 0 {
		return false
	}
	C.call_aura_silu_mul_f32(
		s.siluMulF32,
		(*C.float)(unsafe.Pointer(&gate[0])),
		(*C.float)(unsafe.Pointer(&up[0])),
		(*C.float)(unsafe.Pointer(&out[0])),
		C.int(n),
	)
	return true
}

func SoftmaxF32(x, out []float32, rows, cols int) bool {
	s := loadAura()
	if s == nil || s.softmaxF32 == nil || rows <= 0 || cols <= 0 {
		return false
	}
	C.call_aura_softmax_f32(
		s.softmaxF32,
		(*C.float)(unsafe.Pointer(&x[0])),
		(*C.float)(unsafe.Pointer(&out[0])),
		C.int(rows), C.int(cols),
	)
	return true
}

func SDPAF32(q, k, v, out []float32, qLen, kvLen, nHeads, nKVHeads, headDim int, scale float32, causal bool) bool {
	s := loadAura()
	if s == nil || s.sdpaF32 == nil || qLen <= 0 || kvLen <= 0 || nHeads <= 0 || nKVHeads <= 0 || headDim <= 0 {
		return false
	}
	cFlag := C.int(0)
	if causal {
		cFlag = 1
	}
	C.call_aura_sdpa_f32(
		s.sdpaF32,
		(*C.float)(unsafe.Pointer(&q[0])),
		(*C.float)(unsafe.Pointer(&k[0])),
		(*C.float)(unsafe.Pointer(&v[0])),
		(*C.float)(unsafe.Pointer(&out[0])),
		C.int(qLen), C.int(kvLen), C.int(nHeads), C.int(nKVHeads), C.int(headDim),
		C.float(scale), cFlag,
	)
	return true
}
