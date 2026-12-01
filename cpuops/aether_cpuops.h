/*
 * Aether-CPU: Unified Multi-ISA CPU Operator Library (C99 ABI)
 *
 * Runtime CPUID/auxval dispatch selects the fastest supported micro-kernel
 * (AVX-512F > AVX2+FMA > SSE4.2 > ARM NEON > Portable OpenMP Scalar) in one
 * single shared binary with zero Illegal Instruction crashes.
 *
 * Callable from Aether, C/C++, Python (ctypes / DeepInfer-ECS), and Rust.
 */
#ifndef AETHER_CPUOPS_H
#define AETHER_CPUOPS_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

#ifdef _WIN32
#define ACPU_API __declspec(dllexport)
#else
#define ACPU_API __attribute__((visibility("default")))
#endif

typedef enum {
    ACPU_ISA_SCALAR  = 0,
    ACPU_ISA_SSE42   = 1,
    ACPU_ISA_AVX2    = 2,
    ACPU_ISA_AVX512  = 3,
    ACPU_ISA_NEON    = 4
} acpu_isa_t;

typedef struct {
    int isa;              /* acpu_isa_t */
    const char* isa_name; /* e.g. "avx512f", "avx2_fma", "sse42", "neon", "scalar_omp" */
    int logical_cores;
    int active_threads;
} acpu_info_t;

/* Hardware info & thread control */
ACPU_API void aether_cpu_info(acpu_info_t* out);
ACPU_API int  aether_cpu_set_threads(int num_threads);

/* Core dense & LLM operators (FP32) */
/* C[M, N] = A[M, K] @ B[N, K]^T */
ACPU_API void aether_cpu_gemm_f32(
    const float* A, const float* B, float* C,
    int M, int N, int K);

ACPU_API void aether_cpu_rmsnorm_f32(
    const float* x, const float* weight, float* out,
    int rows, int dim, float eps);

ACPU_API void aether_cpu_silu_mul_f32(
    const float* gate, const float* up, float* out,
    int n);

ACPU_API void aether_cpu_softmax_f32(
    const float* x, float* out,
    int rows, int cols);

/* In-place rotary positional embedding on [tokens, heads, head_dim] */
ACPU_API void aether_cpu_rope_f32(
    float* x, const float* cos_tab, const float* sin_tab,
    int tokens, int heads, int head_dim);

/* Quantized LLM operators (GGUF Q8_0 & Q4_K) */
/* Q8_0 block: 2 bytes fp16 scale + 32 int8 = 34 bytes per 32 elements */
ACPU_API void aether_cpu_quantize_q8_0(
    const float* src, uint8_t* dst,
    int rows, int cols);

ACPU_API void aether_cpu_dequant_q8_0(
    const uint8_t* packed, float* out,
    int rows, int cols);

/* out[tokens, rows] = x[tokens, cols] @ W_q8_0[rows, cols]^T */
ACPU_API void aether_cpu_gemv_q8_0(
    const uint8_t* packed_w, const float* x, float* out,
    int rows, int cols, int tokens);

/* Q4_K block: 144 bytes per 256 elements (GGUF Q4_K layout) */
ACPU_API void aether_cpu_dequant_q4_k(
    const uint8_t* packed, float* out,
    int rows, int cols);

ACPU_API void aether_cpu_gemv_q4_k(
    const uint8_t* packed_w, const float* x, float* out,
    int rows, int cols, int tokens);

/* Fused SwiGLU MoE expert: out = (silu(x @ W_gate^T) * (x @ W_up^T)) @ W_down^T */
ACPU_API void aether_cpu_moe_swiglu_q4_k(
    const uint8_t* gate_q4k,
    const uint8_t* up_q4k,
    const uint8_t* down_q8_0,
    const float* x,
    float* out,
    int inter_dim,
    int hidden_dim,
    int tokens);

#ifdef __cplusplus
}
#endif

#endif /* AETHER_CPUOPS_H */
