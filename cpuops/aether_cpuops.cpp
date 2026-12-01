/*
 * Aether-CPU: Unified Multi-ISA CPU Operator Library Implementation
 *
 * Uses per-function target attributes on x86_64 (SSE4.2 / AVX2+FMA / AVX-512F)
 * with runtime __builtin_cpu_supports() dispatch, ARM NEON on aarch64, and
 * portable OpenMP scalar fallback everywhere else.
 */
#include "aether_cpuops.h"

#include <algorithm>
#include <cmath>
#include <cstring>
#include <vector>

#ifdef _OPENMP
#include <omp.h>
#endif

#if defined(__x86_64__) || defined(_M_X64)
#include <immintrin.h>
#define ACPU_X86_64 1
#elif defined(__aarch64__) || defined(_M_ARM64)
#include <arm_neon.h>
#define ACPU_ARM64 1
#endif

namespace {

using dot_f32_fn = float (*)(const float*, const float*, int);

/* ------------------------------------------------------------------ FP16 helper */
static inline uint16_t load_u16(const uint8_t* p) {
    uint16_t v;
    std::memcpy(&v, p, sizeof(v));
    return v;
}

static inline float fp16_to_fp32(uint16_t h) {
    const uint32_t sign = (uint32_t)(h >> 15) << 31;
    const uint32_t exp = (h >> 10) & 0x1fu;
    const uint32_t mant = h & 0x3ffu;
    uint32_t bits;
    if (exp == 0) {
        if (mant == 0) {
            bits = sign;
        } else {
            uint32_t e = 127 - 14;
            uint32_t m = mant;
            while ((m & 0x400u) == 0) {
                m <<= 1;
                --e;
            }
            m &= 0x3ffu;
            bits = sign | (e << 23) | (m << 13);
        }
    } else if (exp == 31) {
        bits = sign | 0x7f800000u | (mant << 13);
    } else {
        bits = sign | ((exp + (127 - 15)) << 23) | (mant << 13);
    }
    float f;
    std::memcpy(&f, &bits, sizeof(f));
    return f;
}

static inline uint16_t fp32_to_fp16(float f) {
    uint32_t bits;
    std::memcpy(&bits, &f, sizeof(bits));
    uint32_t sign = (bits >> 16) & 0x8000u;
    int32_t exp = (int32_t)((bits >> 23) & 0xffu) - 127 + 15;
    uint32_t mant = bits & 0x7fffffu;
    if (exp <= 0) {
        return (uint16_t)sign;
    }
    if (exp >= 31) {
        return (uint16_t)(sign | 0x7c00u);
    }
    return (uint16_t)(sign | ((uint32_t)exp << 10) | (mant >> 13));
}

/* ------------------------------------------------------------------ Multi-ISA dot_f32 */
static float dot_f32_scalar(const float* a, const float* b, int n) {
    float s0 = 0.0f, s1 = 0.0f, s2 = 0.0f, s3 = 0.0f;
    int i = 0;
    for (; i + 4 <= n; i += 4) {
        s0 += a[i] * b[i];
        s1 += a[i + 1] * b[i + 1];
        s2 += a[i + 2] * b[i + 2];
        s3 += a[i + 3] * b[i + 3];
    }
    float s = (s0 + s1) + (s2 + s3);
    for (; i < n; ++i) s += a[i] * b[i];
    return s;
}

#if defined(ACPU_X86_64) && (defined(__GNUC__) || defined(__clang__))
__attribute__((target("sse4.2")))
static float dot_f32_sse42(const float* a, const float* b, int n) {
    __m128 acc = _mm_setzero_ps();
    int i = 0;
    for (; i + 4 <= n; i += 4) {
        acc = _mm_add_ps(acc, _mm_mul_ps(_mm_loadu_ps(a + i), _mm_loadu_ps(b + i)));
    }
    float tmp[4];
    _mm_storeu_ps(tmp, acc);
    float s = (tmp[0] + tmp[1]) + (tmp[2] + tmp[3]);
    for (; i < n; ++i) s += a[i] * b[i];
    return s;
}

__attribute__((target("avx2,fma")))
static float dot_f32_avx2(const float* a, const float* b, int n) {
    __m256 acc0 = _mm256_setzero_ps();
    __m256 acc1 = _mm256_setzero_ps();
    int i = 0;
    for (; i + 16 <= n; i += 16) {
        acc0 = _mm256_fmadd_ps(_mm256_loadu_ps(a + i), _mm256_loadu_ps(b + i), acc0);
        acc1 = _mm256_fmadd_ps(_mm256_loadu_ps(a + i + 8), _mm256_loadu_ps(b + i + 8), acc1);
    }
    for (; i + 8 <= n; i += 8) {
        acc0 = _mm256_fmadd_ps(_mm256_loadu_ps(a + i), _mm256_loadu_ps(b + i), acc0);
    }
    acc0 = _mm256_add_ps(acc0, acc1);
    float tmp[8];
    _mm256_storeu_ps(tmp, acc0);
    float s = (tmp[0] + tmp[1]) + (tmp[2] + tmp[3]) + (tmp[4] + tmp[5]) + (tmp[6] + tmp[7]);
    for (; i < n; ++i) s += a[i] * b[i];
    return s;
}

__attribute__((target("avx512f")))
static float dot_f32_avx512(const float* a, const float* b, int n) {
    __m512 acc = _mm512_setzero_ps();
    int i = 0;
    for (; i + 16 <= n; i += 16) {
        acc = _mm512_fmadd_ps(_mm512_loadu_ps(a + i), _mm512_loadu_ps(b + i), acc);
    }
    float s = _mm512_reduce_add_ps(acc);
    for (; i < n; ++i) s += a[i] * b[i];
    return s;
}
#endif

#if defined(ACPU_ARM64)
static float dot_f32_neon(const float* a, const float* b, int n) {
    float32x4_t acc = vdupq_n_f32(0.0f);
    int i = 0;
    for (; i + 4 <= n; i += 4) {
        acc = vfmaq_f32(acc, vld1q_f32(a + i), vld1q_f32(b + i));
    }
    float s = vaddvq_f32(acc);
    for (; i < n; ++i) s += a[i] * b[i];
    return s;
}
#endif

struct DispatchTable {
    acpu_isa_t isa = ACPU_ISA_SCALAR;
    const char* isa_name = "scalar_omp";
    dot_f32_fn dot_f32 = dot_f32_scalar;
    int threads = 1;

    DispatchTable() {
#ifdef _OPENMP
        threads = omp_get_max_threads();
#else
        threads = 1;
#endif
#if defined(ACPU_X86_64) && (defined(__GNUC__) || defined(__clang__))
        __builtin_cpu_init();
        if (__builtin_cpu_supports("avx512f")) {
            isa = ACPU_ISA_AVX512;
            isa_name = "avx512f";
            dot_f32 = dot_f32_avx512;
        } else if (__builtin_cpu_supports("avx2") && __builtin_cpu_supports("fma")) {
            isa = ACPU_ISA_AVX2;
            isa_name = "avx2_fma";
            dot_f32 = dot_f32_avx2;
        } else if (__builtin_cpu_supports("sse4.2")) {
            isa = ACPU_ISA_SSE42;
            isa_name = "sse42";
            dot_f32 = dot_f32_sse42;
        }
#elif defined(ACPU_ARM64)
        isa = ACPU_ISA_NEON;
        isa_name = "neon";
        dot_f32 = dot_f32_neon;
#endif
    }
};

static DispatchTable& dispatch() {
    static DispatchTable table;
    return table;
}

static inline void decode_q4_k_block(const uint8_t* block, float* out) {
    const float d = fp16_to_fp32(load_u16(block));
    const float dmin = fp16_to_fp32(load_u16(block + 2));
    const uint8_t* scales = block + 4;
    const uint8_t* qs = block + 16;
    for (int sub = 0; sub < 8; ++sub) {
        uint32_t sc, mn;
        if (sub < 4) {
            sc = scales[sub] & 0x3fu;
            mn = scales[sub + 4] & 0x3fu;
        } else {
            sc = (scales[sub + 4] & 0x0fu) | ((scales[sub - 4] >> 2) & 0x30u);
            mn = (scales[sub + 4] >> 4) | ((scales[sub] >> 2) & 0x30u);
        }
        const float sf = d * (float)sc;
        const float mf = dmin * (float)mn;
        const uint8_t* qrow = qs + (sub >> 1) * 32;
        float* dst = out + sub * 32;
        if ((sub & 1) == 0) {
            for (int j = 0; j < 32; ++j) dst[j] = sf * (float)(qrow[j] & 0x0fu) - mf;
        } else {
            for (int j = 0; j < 32; ++j) dst[j] = sf * (float)(qrow[j] >> 4) - mf;
        }
    }
}

static inline void decode_q8_0_block(const uint8_t* block, float* out) {
    const float d = fp16_to_fp32(load_u16(block));
    const int8_t* qs = (const int8_t*)(block + 2);
    for (int j = 0; j < 32; ++j) out[j] = (float)qs[j] * d;
}

static inline float silu_f32(float x) {
    return x / (1.0f + std::exp(-x));
}

}  // namespace

extern "C" {

ACPU_API void aether_cpu_info(acpu_info_t* out) {
    if (!out) return;
    auto& d = dispatch();
    out->isa = (int)d.isa;
    out->isa_name = d.isa_name;
#ifdef _OPENMP
    out->logical_cores = omp_get_num_procs();
    out->active_threads = d.threads;
#else
    out->logical_cores = 1;
    out->active_threads = 1;
#endif
}

ACPU_API int aether_cpu_set_threads(int num_threads) {
    int n = num_threads < 1 ? 1 : num_threads;
    dispatch().threads = n;
#ifdef _OPENMP
    omp_set_num_threads(n);
#endif
    return n;
}

ACPU_API void aether_cpu_gemm_f32(
    const float* A, const float* B, float* C,
    int M, int N, int K) {
    const auto dot = dispatch().dot_f32;
    const int total = M * N;
#ifdef _OPENMP
    #pragma omp parallel for schedule(static) if (total >= 256)
#endif
    for (int idx = 0; idx < total; ++idx) {
        const int m = idx / N;
        const int n = idx % N;
        C[idx] = dot(A + (size_t)m * K, B + (size_t)n * K, K);
    }
}

ACPU_API void aether_cpu_rmsnorm_f32(
    const float* x, const float* weight, float* out,
    int rows, int dim, float eps) {
    const auto dot = dispatch().dot_f32;
#ifdef _OPENMP
    #pragma omp parallel for schedule(static) if (rows >= 8)
#endif
    for (int r = 0; r < rows; ++r) {
        const float* xr = x + (size_t)r * dim;
        float* yr = out + (size_t)r * dim;
        const float mean_sq = dot(xr, xr, dim) / (float)dim;
        const float inv = 1.0f / std::sqrt(mean_sq + eps);
        for (int j = 0; j < dim; ++j) {
            yr[j] = xr[j] * inv * weight[j];
        }
    }
}

ACPU_API void aether_cpu_silu_mul_f32(
    const float* gate, const float* up, float* out,
    int n) {
#ifdef _OPENMP
    #pragma omp parallel for schedule(static) if (n >= 4096)
#endif
    for (int i = 0; i < n; ++i) {
        out[i] = silu_f32(gate[i]) * up[i];
    }
}

ACPU_API void aether_cpu_softmax_f32(
    const float* x, float* out,
    int rows, int cols) {
#ifdef _OPENMP
    #pragma omp parallel for schedule(static) if (rows >= 8)
#endif
    for (int r = 0; r < rows; ++r) {
        const float* xr = x + (size_t)r * cols;
        float* yr = out + (size_t)r * cols;
        float mx = xr[0];
        for (int j = 1; j < cols; ++j) {
            if (xr[j] > mx) mx = xr[j];
        }
        float sum = 0.0f;
        for (int j = 0; j < cols; ++j) {
            const float e = std::exp(xr[j] - mx);
            yr[j] = e;
            sum += e;
        }
        const float inv = 1.0f / sum;
        for (int j = 0; j < cols; ++j) yr[j] *= inv;
    }
}

ACPU_API void aether_cpu_rope_f32(
    float* x, const float* cos_tab, const float* sin_tab,
    int tokens, int heads, int head_dim) {
    const int half = head_dim / 2;
#ifdef _OPENMP
    #pragma omp parallel for schedule(static) if (tokens * heads >= 16)
#endif
    for (int th = 0; th < tokens * heads; ++th) {
        const int t = th / heads;
        float* v = x + (size_t)th * head_dim;
        const float* c = cos_tab + (size_t)t * half;
        const float* s = sin_tab + (size_t)t * half;
        for (int j = 0; j < half; ++j) {
            const float x0 = v[j];
            const float x1 = v[j + half];
            v[j]        = x0 * c[j] - x1 * s[j];
            v[j + half] = x0 * s[j] + x1 * c[j];
        }
    }
}

ACPU_API void aether_cpu_quantize_q8_0(
    const float* src, uint8_t* dst,
    int rows, int cols) {
    const int blocks = cols / 32;
#ifdef _OPENMP
    #pragma omp parallel for schedule(static) if (rows >= 8)
#endif
    for (int r = 0; r < rows; ++r) {
        for (int b = 0; b < blocks; ++b) {
            const float* xr = src + ((size_t)r * blocks + b) * 32;
            uint8_t* blk = dst + ((size_t)r * blocks + b) * 34;
            float amax = 0.0f;
            for (int j = 0; j < 32; ++j) {
                const float a = std::fabs(xr[j]);
                if (a > amax) amax = a;
            }
            const float d = amax / 127.0f;
            const float id = d > 0.0f ? (1.0f / d) : 0.0f;
            const uint16_t dh = fp32_to_fp16(d);
            std::memcpy(blk, &dh, 2);
            int8_t* qs = (int8_t*)(blk + 2);
            for (int j = 0; j < 32; ++j) {
                int q = (int)std::lrintf(xr[j] * id);
                if (q > 127) q = 127;
                if (q < -127) q = -127;
                qs[j] = (int8_t)q;
            }
        }
    }
}

ACPU_API void aether_cpu_dequant_q8_0(
    const uint8_t* packed, float* out,
    int rows, int cols) {
    const int blocks = cols / 32;
#ifdef _OPENMP
    #pragma omp parallel for schedule(static) if (rows >= 8)
#endif
    for (int r = 0; r < rows; ++r) {
        for (int b = 0; b < blocks; ++b) {
            decode_q8_0_block(
                packed + ((size_t)r * blocks + b) * 34,
                out + ((size_t)r * blocks + b) * 32);
        }
    }
}

ACPU_API void aether_cpu_gemv_q8_0(
    const uint8_t* packed_w, const float* x, float* out,
    int rows, int cols, int tokens) {
    const int blocks = cols / 32;
    const auto dot = dispatch().dot_f32;
#ifdef _OPENMP
    #pragma omp parallel for schedule(static) if (rows >= 16)
#endif
    for (int r = 0; r < rows; ++r) {
        float buf[32];
        const uint8_t* row_ptr = packed_w + (size_t)r * blocks * 34;
        for (int t = 0; t < tokens; ++t) {
            const float* xt = x + (size_t)t * cols;
            float acc = 0.0f;
            for (int b = 0; b < blocks; ++b) {
                decode_q8_0_block(row_ptr + (size_t)b * 34, buf);
                acc += dot(buf, xt + b * 32, 32);
            }
            out[(size_t)t * rows + r] = acc;
        }
    }
}

ACPU_API void aether_cpu_dequant_q4_k(
    const uint8_t* packed, float* out,
    int rows, int cols) {
    const int blocks = cols / 256;
#ifdef _OPENMP
    #pragma omp parallel for schedule(static) if (rows >= 8)
#endif
    for (int r = 0; r < rows; ++r) {
        for (int b = 0; b < blocks; ++b) {
            decode_q4_k_block(
                packed + ((size_t)r * blocks + b) * 144,
                out + ((size_t)r * blocks + b) * 256);
        }
    }
}

ACPU_API void aether_cpu_gemv_q4_k(
    const uint8_t* packed_w, const float* x, float* out,
    int rows, int cols, int tokens) {
    const int blocks = cols / 256;
    const auto dot = dispatch().dot_f32;
#ifdef _OPENMP
    #pragma omp parallel for schedule(static) if (rows >= 16)
#endif
    for (int r = 0; r < rows; ++r) {
        float buf[256];
        const uint8_t* row_ptr = packed_w + (size_t)r * blocks * 144;
        for (int t = 0; t < tokens; ++t) {
            const float* xt = x + (size_t)t * cols;
            float acc = 0.0f;
            for (int b = 0; b < blocks; ++b) {
                decode_q4_k_block(row_ptr + (size_t)b * 144, buf);
                acc += dot(buf, xt + b * 256, 256);
            }
            out[(size_t)t * rows + r] = acc;
        }
    }
}

ACPU_API void aether_cpu_moe_swiglu_q4_k(
    const uint8_t* gate_q4k,
    const uint8_t* up_q4k,
    const uint8_t* down_q8_0,
    const float* x,
    float* out,
    int inter_dim,
    int hidden_dim,
    int tokens) {
    std::vector<float> h((size_t)tokens * inter_dim);
    const int blocks = hidden_dim / 256;
    const auto dot = dispatch().dot_f32;
#ifdef _OPENMP
    #pragma omp parallel for schedule(static) if (inter_dim >= 16)
#endif
    for (int r = 0; r < inter_dim; ++r) {
        float gb[256], ub[256];
        const uint8_t* gp = gate_q4k + (size_t)r * blocks * 144;
        const uint8_t* up = up_q4k + (size_t)r * blocks * 144;
        for (int t = 0; t < tokens; ++t) {
            const float* xt = x + (size_t)t * hidden_dim;
            float ga = 0.0f, ua = 0.0f;
            for (int b = 0; b < blocks; ++b) {
                decode_q4_k_block(gp + (size_t)b * 144, gb);
                decode_q4_k_block(up + (size_t)b * 144, ub);
                ga += dot(gb, xt + b * 256, 256);
                ua += dot(ub, xt + b * 256, 256);
            }
            h[(size_t)t * inter_dim + r] = silu_f32(ga) * ua;
        }
    }
    aether_cpu_gemv_q8_0(down_q8_0, h.data(), out, hidden_dim, inter_dim, tokens);
}

}  // extern "C"
