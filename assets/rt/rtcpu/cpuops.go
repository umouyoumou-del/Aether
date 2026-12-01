// Package rtcpu provides the Aether-CPU unified CPU operator runtime.
//
// It offers a zero-dependency, multi-core Go implementation of the unified
// Aether-CPU operator set (GEMM, RMSNorm, SiLU*Up, Softmax, RoPE, Q8_0
// quantize/dequantize/GEMV) that matches the C99 ABI in cpuops/aether_cpuops.h.
package rtcpu

import (
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
)

var activeThreads atomic.Int64

func init() {
	activeThreads.Store(int64(runtime.NumCPU()))
}

// SetThreads configures the worker concurrency used by Aether-CPU operators.
func SetThreads(n int64) int64 {
	if n < 1 {
		n = 1
	}
	activeThreads.Store(n)
	return n
}

// Threads returns the currently configured worker count.
func Threads() int64 {
	t := activeThreads.Load()
	if t < 1 {
		return int64(runtime.NumCPU())
	}
	return t
}

// Info returns a human-readable summary of host CPU compute capabilities.
func Info() string {
	return fmt.Sprintf("aether-cpu(%s/%s, cores=%d, threads=%d)",
		runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), Threads())
}

func parallelFor(n int, minWork int, fn func(lo, hi int)) {
	workers := int(Threads())
	if workers <= 1 || n < minWork {
		fn(0, n)
		return
	}
	if workers > n {
		workers = n
	}
	chunk := (n + workers - 1) / workers
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		lo := w * chunk
		if lo >= n {
			break
		}
		hi := lo + chunk
		if hi > n {
			hi = n
		}
		wg.Add(1)
		go func(a, b int) {
			defer wg.Done()
			fn(a, b)
		}(lo, hi)
	}
	wg.Wait()
}

func dot64(a, b []float64) float64 {
	var s0, s1, s2, s3 float64
	i := 0
	n := len(a)
	for ; i+4 <= n; i += 4 {
		s0 += a[i] * b[i]
		s1 += a[i+1] * b[i+1]
		s2 += a[i+2] * b[i+2]
		s3 += a[i+3] * b[i+3]
	}
	s := (s0 + s1) + (s2 + s3)
	for ; i < n; i++ {
		s += a[i] * b[i]
	}
	return s
}

// Gemm computes C[M, N] = A[M, K] @ B[N, K]^T in parallel across CPU cores.
func Gemm(a, b []float64, m, n, k int64) []float64 {
	M, N, K := int(m), int(n), int(k)
	out := make([]float64, M*N)
	total := M * N
	parallelFor(total, 64, func(lo, hi int) {
		for idx := lo; idx < hi; idx++ {
			r := idx / N
			c := idx % N
			out[idx] = dot64(a[r*K:(r+1)*K], b[c*K:(c+1)*K])
		}
	})
	return out
}

// RMSNorm applies RMS normalization row-wise to x[rows, dim] with weight[dim].
func RMSNorm(x, weight []float64, rows, dim int64, eps float64) []float64 {
	R, D := int(rows), int(dim)
	out := make([]float64, R*D)
	parallelFor(R, 4, func(lo, hi int) {
		for r := lo; r < hi; r++ {
			xr := x[r*D : (r+1)*D]
			yr := out[r*D : (r+1)*D]
			inv := 1.0 / math.Sqrt(dot64(xr, xr)/float64(D)+eps)
			for j := 0; j < D; j++ {
				yr[j] = xr[j] * inv * weight[j]
			}
		}
	})
	return out
}

// SiLUMul computes element-wise silu(gate) * up.
func SiLUMul(gate, up []float64) []float64 {
	n := len(gate)
	out := make([]float64, n)
	parallelFor(n, 2048, func(lo, hi int) {
		for i := lo; i < hi; i++ {
			g := gate[i]
			out[i] = (g / (1.0 + math.Exp(-g))) * up[i]
		}
	})
	return out
}

// Softmax applies numerically stable row-wise softmax to x[rows, cols].
func Softmax(x []float64, rows, cols int64) []float64 {
	R, C := int(rows), int(cols)
	out := make([]float64, R*C)
	parallelFor(R, 4, func(lo, hi int) {
		for r := lo; r < hi; r++ {
			xr := x[r*C : (r+1)*C]
			yr := out[r*C : (r+1)*C]
			mx := xr[0]
			for j := 1; j < C; j++ {
				if xr[j] > mx {
					mx = xr[j]
				}
			}
			sum := 0.0
			for j := 0; j < C; j++ {
				e := math.Exp(xr[j] - mx)
				yr[j] = e
				sum += e
			}
			inv := 1.0 / sum
			for j := 0; j < C; j++ {
				yr[j] *= inv
			}
		}
	})
	return out
}

// RoPE applies rotary positional embeddings to x[tokens, heads, headDim] and returns a new slice.
func RoPE(x, cosTab, sinTab []float64, tokens, heads, headDim int64) []float64 {
	T, H, D := int(tokens), int(heads), int(headDim)
	half := D / 2
	out := make([]float64, len(x))
	copy(out, x)
	parallelFor(T*H, 8, func(lo, hi int) {
		for th := lo; th < hi; th++ {
			t := th / H
			v := out[th*D : (th+1)*D]
			c := cosTab[t*half : (t+1)*half]
			s := sinTab[t*half : (t+1)*half]
			for j := 0; j < half; j++ {
				x0, x1 := v[j], v[j+half]
				v[j] = x0*c[j] - x1*s[j]
				v[j+half] = x0*s[j] + x1*c[j]
			}
		}
	})
	return out
}

// Q8Matrix holds a row-major block-32 symmetric INT8 quantized matrix (GGUF Q8_0 layout).
type Q8Matrix struct {
	Rows   int
	Cols   int
	Scales []float64
	Quants []int8
}

// QuantizeQ8 quantizes a [rows, cols] matrix (cols % 32 == 0) into Q8_0 blocks.
func QuantizeQ8(src []float64, rows, cols int64) *Q8Matrix {
	R, C := int(rows), int(cols)
	blocks := C / 32
	m := &Q8Matrix{
		Rows:   R,
		Cols:   C,
		Scales: make([]float64, R*blocks),
		Quants: make([]int8, R*C),
	}
	parallelFor(R, 4, func(lo, hi int) {
		for r := lo; r < hi; r++ {
			for b := 0; b < blocks; b++ {
				base := (r*blocks + b) * 32
				amax := 0.0
				for j := 0; j < 32; j++ {
					a := math.Abs(src[base+j])
					if a > amax {
						amax = a
					}
				}
				d := amax / 127.0
				m.Scales[r*blocks+b] = d
				inv := 0.0
				if d > 0 {
					inv = 1.0 / d
				}
				for j := 0; j < 32; j++ {
					q := int(math.Round(src[base+j] * inv))
					if q > 127 {
						q = 127
					} else if q < -127 {
						q = -127
					}
					m.Quants[base+j] = int8(q)
				}
			}
		}
	})
	return m
}

// GemvQ8 computes out[tokens, rows] = x[tokens, cols] @ W_q8[rows, cols]^T.
func GemvQ8(w *Q8Matrix, x []float64, tokens int64) []float64 {
	T := int(tokens)
	R, C := w.Rows, w.Cols
	blocks := C / 32
	out := make([]float64, T*R)
	parallelFor(R, 8, func(lo, hi int) {
		for r := lo; r < hi; r++ {
			for t := 0; t < T; t++ {
				xt := x[t*C : (t+1)*C]
				acc := 0.0
				for b := 0; b < blocks; b++ {
					d := w.Scales[r*blocks+b]
					qbase := (r*blocks + b) * 32
					xbase := b * 32
					sum := 0.0
					for j := 0; j < 32; j++ {
						sum += float64(w.Quants[qbase+j]) * xt[xbase+j]
					}
					acc += sum * d
				}
				out[t*R+r] = acc
			}
		}
	})
	return out
}
