package rtcpu

import (
	"math"
	"strings"
	"testing"
)

func TestInfoAndThreads(t *testing.T) {
	prev := Threads()
	defer SetThreads(prev)
	if got := SetThreads(4); got != 4 {
		t.Fatalf("expected 4 threads, got %d", got)
	}
	if !strings.Contains(Info(), "aether-cpu(") {
		t.Fatalf("unexpected info string: %s", Info())
	}
}

func TestGemmAndQ8Parity(t *testing.T) {
	M, N, K := int64(3), int64(32), int64(64)
	a := make([]float64, M*K)
	b := make([]float64, N*K)
	for i := range a {
		a[i] = math.Sin(float64(i) * 0.17)
	}
	for i := range b {
		b[i] = math.Cos(float64(i) * 0.11)
	}
	ref := Gemm(a, b, M, N, K)
	q := QuantizeQ8(b, N, K)
	got := GemvQ8(q, a, M)
	maxErr := 0.0
	for i := range ref {
		if d := math.Abs(ref[i] - got[i]); d > maxErr {
			maxErr = d
		}
	}
	if maxErr > 0.15 {
		t.Fatalf("Q8_0 GEMV max error too large: %f", maxErr)
	}
}

func TestRMSNormSoftmaxSiLUMulRoPE(t *testing.T) {
	x := []float64{1, 2, 3, 4, -1, -2, -3, -4}
	w := []float64{1, 1, 1, 1}
	rn := RMSNorm(x, w, 2, 4, 1e-6)
	if math.Abs(rn[0]+rn[4]) > 1e-6 {
		t.Fatalf("RMSNorm antisymmetry failed: %v", rn)
	}
	sm := Softmax(x, 2, 4)
	sum0 := sm[0] + sm[1] + sm[2] + sm[3]
	if math.Abs(sum0-1.0) > 1e-6 {
		t.Fatalf("Softmax row sum != 1: %f", sum0)
	}
	su := SiLUMul([]float64{0.0, 2.0}, []float64{3.0, 4.0})
	if math.Abs(su[0]) > 1e-9 || su[1] <= 0 {
		t.Fatalf("SiLUMul unexpected: %v", su)
	}
	// RoPE with cos=1, sin=0 must be identity
	ro := RoPE([]float64{1, 2, 3, 4}, []float64{1, 1}, []float64{0, 0}, 1, 1, 4)
	for i, v := range []float64{1, 2, 3, 4} {
		if math.Abs(ro[i]-v) > 1e-9 {
			t.Fatalf("RoPE identity failed at %d: %f != %f", i, ro[i], v)
		}
	}
}
