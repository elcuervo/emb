//go:build !linux

package onnx

import (
	"fmt"
	"runtime"
)

func queryCUDAComputeCapability(int) (int, int, error) {
	return 0, 0, fmt.Errorf("CUDA driver API not supported on %s", runtime.GOOS)
}
