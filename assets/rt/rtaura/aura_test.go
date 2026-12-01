package rtaura

import (
	"math"
	"testing"
)

func TestAuraNativeFFI(t *testing.T) {
	if !Available() {
		t.Skip("libaura.so not found; set AURA_LIB_PATH to run native FFI test")
	}
	arch, isaName, libPath, _, cores, threads, ok := Info()
	if !ok {
		t.Fatal("Info() returned ok=false")
	}
	t.Logf("Loaded AURA: arch=%s isa=%s cores=%d threads=%d path=%s", arch, isaName, cores, threads, libPath)

	// 1. Zero-copy FP32 GEMM parity
	m, n, k := 32, 48, 64
	a := make([]float32, m*k)
	b := make([]float32, k*n)
	c := make([]float32, m*n)
	for i := range a {
		a[i] = float32((i%13)-6) * 0.1
	}
	for i := range b {
		b[i] = float32((i%11)-5) * 0.1
	}
	if !GemmF32(a, b, c, m, n, k) {
		t.Fatal("GemmF32 returned false")
	}
	var maxDiff float64
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			var ref float64
			for p := 0; p < k; p++ {
				ref += float64(a[i*k+p]) * float64(b[j*k+p])
			}
			d := math.Abs(float64(c[i*n+j]) - ref)
			if d > maxDiff {
				maxDiff = d
			}
		}
	}
	if maxDiff > 1e-4 {
		t.Fatalf("GemmF32 maxDiff=%g > 1e-4", maxDiff)
	}

	// 2. Zero-copy Softmax parity
	rows, cols := 8, 64
	sx := make([]float32, rows*cols)
	sy := make([]float32, rows*cols)
	for i := range sx {
		sx[i] = float32((i%17)-8) * 0.25
	}
	if !SoftmaxF32(sx, sy, rows, cols) {
		t.Fatal("SoftmaxF32 returned false")
	}
	for r := 0; r < rows; r++ {
		var sum float64
		for j := 0; j < cols; j++ {
			sum += float64(sy[r*cols+j])
		}
		if math.Abs(sum-1.0) > 1e-4 {
			t.Fatalf("SoftmaxF32 row %d sum=%g", r, sum)
		}
	}

	// 3. Zero-copy SDPA GQA causal check
	ql, kvl, nh, nkvh, hd := 4, 16, 4, 2, 32
	q := make([]float32, ql*nh*hd)
	kvK := make([]float32, kvl*nkvh*hd)
	kvV := make([]float32, kvl*nkvh*hd)
	so := make([]float32, ql*nh*hd)
	for i := range q {
		q[i] = float32((i%7)-3) * 0.1
	}
	for i := range kvK {
		kvK[i] = float32((i%9)-4) * 0.1
		kvV[i] = float32((i%5)-2) * 0.1
	}
	if !SDPAF32(q, kvK, kvV, so, ql, kvl, nh, nkvh, hd, float32(1.0/math.Sqrt(float64(hd))), true) {
		t.Fatal("SDPAF32 returned false")
	}
	for i, v := range so {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			t.Fatalf("SDPAF32 output[%d]=%v", i, v)
		}
	}
}
