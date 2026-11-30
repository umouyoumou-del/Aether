package rttensor

import (
	"math"
	"path/filepath"
	"testing"

	"aether/assets/rt"
)

func TestFP16AndBF16RoundTrip(t *testing.T) {
	vals := []float32{0, -0, 1.0, -1.0, 0.5, 3.1415926, -42.25, 1e-3, 1024.0, 65504.0}
	for _, v := range vals {
		h := floatToHalf(v)
		back := halfToFloat(h)
		if v == 0 {
			if back != 0 {
				t.Errorf("fp16(0) -> %v", back)
			}
			continue
		}
		rel := math.Abs(float64(back-v)) / math.Abs(float64(v))
		if rel > 2e-3 {
			t.Errorf("fp16 roundtrip(%v) = %v (rel=%v)", v, back, rel)
		}
	}
	for _, v := range vals {
		b := floatToBF16(v)
		back := bf16ToFloat(b)
		if v == 0 {
			if back != 0 {
				t.Errorf("bf16(0) -> %v", back)
			}
			continue
		}
		rel := math.Abs(float64(back-v)) / math.Abs(float64(v))
		if rel > 1e-2 {
			t.Errorf("bf16 roundtrip(%v) = %v (rel=%v)", v, back, rel)
		}
	}
	// Overflow & Inf & NaN checks
	if !math.IsInf(float64(halfToFloat(floatToHalf(1e6))), 1) {
		t.Errorf("fp16 overflow should be +Inf")
	}
	if !math.IsNaN(float64(halfToFloat(floatToHalf(float32(math.NaN()))))) {
		t.Errorf("fp16 NaN should remain NaN")
	}
	if !math.IsNaN(float64(bf16ToFloat(floatToBF16(float32(math.NaN()))))) {
		t.Errorf("bf16 NaN should remain NaN")
	}
}

func TestNativeHalfStorageAndMemorySavings(t *testing.T) {
	x := fromHost(cpuDev, []int{4, 8}, make([]float32, 32))
	if x.Nbytes() != 128 || x.DTypeName() != "float32" {
		t.Fatalf("unexpected f32: dtype=%s nbytes=%d", x.DTypeName(), x.Nbytes())
	}
	h := x.Half()
	if h.Nbytes() != 64 || h.DTypeName() != "float16" {
		t.Fatalf("unexpected f16: dtype=%s nbytes=%d", h.DTypeName(), h.Nbytes())
	}
	if h.st.cpu != nil || len(h.st.cpu16) != 32 {
		t.Fatalf("f16 should store natively in cpu16 without cpu float32 slice")
	}
	bf := x.BFloat16()
	if bf.Nbytes() != 64 || bf.DTypeName() != "bfloat16" {
		t.Fatalf("unexpected bf16: dtype=%s nbytes=%d", bf.DTypeName(), bf.Nbytes())
	}
	if bf.st.cpu != nil || len(bf.st.cpu16) != 32 {
		t.Fatalf("bf16 should store natively in cpu16 without cpu float32 slice")
	}
}

func TestAutocastAndGradScalerTraining(t *testing.T) {
	ManualSeed(123)
	x := fromHost(cpuDev, []int{8, 4}, []float32{
		1, 0, -1, 0.5, 0.2, 1, 0.3, -0.4,
		-1, 0.5, 0.2, 1, 0.7, -0.3, 0.1, 0.8,
		0.4, 0.6, -0.2, 0.1, -0.5, -0.6, 0.9, 0.2,
		0.3, -0.8, 0.5, -0.1, 0.9, 0.2, -0.4, 0.7,
	})
	w := Randn(&rt.List[int]{S: []int{2, 4}}).SetRequiresGrad(true)
	target := Ones(&rt.List[int]{S: []int{8, 2}})

	opt := NewAdam(&rt.List[*Tensor]{S: []*Tensor{w}}, 0.05, 0.9, 0.999, 1e-8, 0.0, true)
	scaler := NewGradScaler(1024.0, 2.0, 0.5, 5, true)

	var firstLoss, lastLoss float64
	for step := 0; step < 30; step++ {
		ac := Autocast("bfloat16", true)
		ac.Enter()
		out := LinearFn(x, w, rt.Opt[*Tensor]{})
		if out.DTypeName() != "bfloat16" {
			ac.Exit()
			t.Fatalf("inside autocast(bfloat16), LinearFn output should be bfloat16, got %s", out.DTypeName())
		}
		loss := MSELoss(out, target, "mean")
		ac.Exit()
		if step == 0 {
			firstLoss = loss.Item()
		}
		lastLoss = loss.Item()
		opt.ZeroGrad()
		scaler.Scale(loss).Backward(rt.Opt[*Tensor]{})
		if !scaler.Step(opt) {
			t.Fatalf("unexpected inf/nan at step %d", step)
		}
		scaler.Update()
	}
	if !(lastLoss < firstLoss*0.3) {
		t.Fatalf("mixed precision training did not converge: first=%v last=%v", firstLoss, lastLoss)
	}
	if scaler.GetScale() <= 1024.0 {
		t.Fatalf("expected GradScaler scale to grow after clean steps, got %v", scaler.GetScale())
	}
}

func TestSaveLoadV2PreservesDType(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "weights_v2.bin")
	d := rt.NewDict[string, *Tensor](2)
	d.Set("w16", fromHost(cpuDev, []int{2, 3}, []float32{1, 2, 3, -1, 0.5, 4}).Half())
	d.Set("wbf", fromHost(cpuDev, []int{2, 2}, []float32{1.5, -2.5, 3.0, 0.25}).BFloat16())
	Save(d, path)

	loaded := Load(path)
	w16 := loaded.Get("w16")
	wbf := loaded.Get("wbf")
	if w16.DTypeName() != "float16" || w16.Nbytes() != 12 {
		t.Fatalf("loaded w16 mismatch: dtype=%s nbytes=%d", w16.DTypeName(), w16.Nbytes())
	}
	if wbf.DTypeName() != "bfloat16" || wbf.Nbytes() != 8 {
		t.Fatalf("loaded wbf mismatch: dtype=%s nbytes=%d", wbf.DTypeName(), wbf.Nbytes())
	}
	if !w16.Allclose(d.Get("w16"), 1e-3, 1e-3) || !wbf.Allclose(d.Get("wbf"), 1e-2, 1e-2) {
		t.Fatalf("loaded values differ from saved values")
	}
}
