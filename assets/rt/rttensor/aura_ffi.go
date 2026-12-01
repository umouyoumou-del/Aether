package rttensor

import (
	"fmt"
	"math"

	"aether/assets/rt/rtaura"
)

// AuraAvailable reports whether the native libaura.so FFI backend is loaded and active.
func AuraAvailable() bool {
	return rtaura.Available()
}

// AuraInfo returns a human-readable summary of the loaded AURA native CPU backend.
func AuraInfo() string {
	arch, isaName, libPath, _, cores, threads, ok := rtaura.Info()
	if !ok {
		return "AURA unavailable (libaura.so not loaded)"
	}
	return fmt.Sprintf("AURA native FFI: arch=%s isa=%s cores=%d threads=%d lib=%s", arch, isaName, cores, threads, libPath)
}

// AuraSetThreads configures AURA's OpenMP worker thread count at runtime.
func AuraSetThreads(n int) int {
	return rtaura.SetThreads(n)
}

// AuraSiLUMul computes SiLU(gate) * up via zero-copy libaura FFI on CPU (falling back to pure Tensor ops).
func AuraSiLUMul(gate, up *Tensor) *Tensor {
	if gate.n != up.n {
		raiseShape("aura_silu_mul 形状不匹配：%s 与 %s", shapeStr(gate.shape), shapeStr(up.shape))
	}
	if _, ok := gate.dev().(*cpuBackend); ok && rtaura.Available() && !gate.RequiresGrad() && !up.RequiresGrad() {
		if _, ok2 := up.dev().(*cpuBackend); ok2 {
			out := newTensor(gate.dev(), gate.shape)
			if rtaura.SiLUMulF32(gate.st.cpu, up.st.cpu, out.st.cpu, gate.n) {
				return out
			}
		}
	}
	return gate.Silu().Mul(up)
}

// AuraSDPA computes FlashAttention / GQA scaled dot-product attention via zero-copy libaura FFI.
// Expected shapes: q=[q_len, n_heads, head_dim], k/v=[kv_len, n_kv_heads, head_dim].
func AuraSDPA(q, k, v *Tensor, causal bool) *Tensor {
	if len(q.shape) != 3 || len(k.shape) != 3 || len(v.shape) != 3 {
		raiseShape("aura_sdpa 需要三维张量 [seq, heads, head_dim]，得到 q=%s k=%s v=%s",
			shapeStr(q.shape), shapeStr(k.shape), shapeStr(v.shape))
	}
	qLen, nHeads, headDim := q.shape[0], q.shape[1], q.shape[2]
	kvLen, nKVHeads, kDim := k.shape[0], k.shape[1], k.shape[2]
	if kDim != headDim || v.shape[0] != kvLen || v.shape[1] != nKVHeads || v.shape[2] != headDim {
		raiseShape("aura_sdpa Q/K/V 维度不匹配：q=%s k=%s v=%s",
			shapeStr(q.shape), shapeStr(k.shape), shapeStr(v.shape))
	}
	scale := float32(1.0 / math.Sqrt(float64(headDim)))
	if _, ok := q.dev().(*cpuBackend); ok && rtaura.Available() {
		out := newTensor(q.dev(), []int{qLen, nHeads, headDim})
		if rtaura.SDPAF32(q.st.cpu, k.st.cpu, v.st.cpu, out.st.cpu, qLen, kvLen, nHeads, nKVHeads, headDim, scale, causal) {
			return out
		}
	}
	// Pure Go reference fallback
	qh, kh, vh := q.host(), k.host(), v.host()
	out := make([]float32, qLen*nHeads*headDim)
	group := nHeads / nKVHeads
	offset := kvLen - qLen
	for qi := 0; qi < qLen; qi++ {
		limit := kvLen
		if causal && offset+qi+1 < limit {
			limit = offset + qi + 1
		}
		for h := 0; h < nHeads; h++ {
			kvh := h / group
			qRow := qh[(qi*nHeads+h)*headDim:]
			oRow := out[(qi*nHeads+h)*headDim:]
			mx := float32(-math.MaxFloat32)
			scores := make([]float32, limit)
			for kj := 0; kj < limit; kj++ {
				kRow := kh[(kj*nKVHeads+kvh)*headDim:]
				var dot float32
				for d := 0; d < headDim; d++ {
					dot += qRow[d] * kRow[d]
				}
				sc := dot * scale
				scores[kj] = sc
				if sc > mx {
					mx = sc
				}
			}
			var denom float64
			for kj := 0; kj < limit; kj++ {
				w := float32(math.Exp(float64(scores[kj] - mx)))
				scores[kj] = w
				denom += float64(w)
			}
			inv := float32(1.0 / denom)
			for kj := 0; kj < limit; kj++ {
				w := scores[kj] * inv
				vRow := vh[(kj*nKVHeads+kvh)*headDim:]
				for d := 0; d < headDim; d++ {
					oRow[d] += w * vRow[d]
				}
			}
		}
	}
	return fromHost(q.dev(), []int{qLen, nHeads, headDim}, out)
}
