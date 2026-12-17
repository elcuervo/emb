package onnx

import "fmt"

// CUDAComputeCapability reports the compute capability (major, minor) of
// deviceID through the CUDA driver API. It is a package variable so tests can
// inject a capability without a GPU. Callers format it with CUDAArch.
var CUDAComputeCapability = queryCUDAComputeCapability

// CUDAArch formats a compute capability as sm_75, sm_86, sm_120, etc.
func CUDAArch(major, minor int) string {
	return fmt.Sprintf("sm_%d%d", major, minor)
}
