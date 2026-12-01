//go:build !((linux || darwin) && cgo)

package rtaura

func Available() bool { return false }
func Info() (arch, isaName, libPath string, isa, cores, threads int, ok bool) {
	return "", "", "", 0, 0, 0, false
}
func SetThreads(int) int                                                         { return 0 }
func SelectISA(int) bool                                                         { return false }
func GemmF32([]float32, []float32, []float32, int, int, int) bool                { return false }
func QuantizeQ8_0([]float32, []byte, int, int) bool                              { return false }
func DequantQ8_0([]byte, []float32, int, int) bool                               { return false }
func GemvQ8_0([]byte, []float32, []float32, int, int, int) bool                  { return false }
func RMSNormF32([]float32, []float32, []float32, int, int, float32) bool         { return false }
func SiLUMulF32([]float32, []float32, []float32, int) bool                       { return false }
func SoftmaxF32([]float32, []float32, int, int) bool                             { return false }
func SDPAF32([]float32, []float32, []float32, []float32, int, int, int, int, int, float32, bool) bool {
	return false
}
