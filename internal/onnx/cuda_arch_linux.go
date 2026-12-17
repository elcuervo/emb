//go:build linux

package onnx

import (
	"fmt"
	"math"
	"sync"

	"github.com/ebitengine/purego"
)

type cudaDriverAPI struct {
	init         func(flags uint32) int32
	getDevice    func(device *int32, ordinal int32) int32
	getAttribute func(value *int32, attribute int32, device int32) int32
	err          error
}

var (
	cudaDriverOnce = new(sync.Once)
	cudaDriver     cudaDriverAPI
)

var (
	cudaDlopen       = purego.Dlopen
	cudaDlsym        = purego.Dlsym
	cudaDlclose      = purego.Dlclose
	cudaRegisterFunc = purego.RegisterFunc
)

func loadCUDADriver() cudaDriverAPI {
	cudaDriverOnce.Do(func() {
		var lastErr error
		for _, name := range []string{"libcuda.so.1", "libcuda.so"} {
			lib, err := cudaDlopen(name, purego.RTLD_NOW|purego.RTLD_GLOBAL)
			if err != nil {
				lastErr = err
				continue
			}
			var api cudaDriverAPI
			if err := registerCUDAFuncs(lib, &api); err != nil {
				_ = cudaDlclose(lib)
				lastErr = err
				continue
			}
			cudaDriver = api
			return
		}
		cudaDriver.err = fmt.Errorf("loading CUDA driver: %w", lastErr)
	})
	return cudaDriver
}

func registerCUDAFuncs(lib uintptr, api *cudaDriverAPI) error {
	for _, sym := range []struct {
		name string
		dst  any
	}{
		{"cuInit", &api.init},
		{"cuDeviceGet", &api.getDevice},
		{"cuDeviceGetAttribute", &api.getAttribute},
	} {
		addr, err := cudaDlsym(lib, sym.name)
		if err != nil {
			return fmt.Errorf("resolving %s: %w", sym.name, err)
		}
		cudaRegisterFunc(sym.dst, addr)
	}
	return nil
}

func queryCUDAComputeCapability(deviceID int) (int, int, error) {
	if deviceID < 0 || deviceID > math.MaxInt32 {
		return 0, 0, fmt.Errorf("cuda_device_id %d out of range", deviceID)
	}
	api := loadCUDADriver()
	if api.err != nil {
		return 0, 0, api.err
	}
	if rc := api.init(0); rc != 0 {
		return 0, 0, fmt.Errorf("cuInit failed: %d", rc)
	}
	var device int32
	if rc := api.getDevice(&device, int32(deviceID)); rc != 0 {
		return 0, 0, fmt.Errorf("cuDeviceGet(%d) failed: %d", deviceID, rc)
	}
	// CUDA driver enum values: CU_DEVICE_ATTRIBUTE_COMPUTE_CAPABILITY_MAJOR=75,
	// CU_DEVICE_ATTRIBUTE_COMPUTE_CAPABILITY_MINOR=76.
	var major, minor int32
	if rc := api.getAttribute(&major, 75, device); rc != 0 {
		return 0, 0, fmt.Errorf("CUDA compute capability major query failed: %d", rc)
	}
	if rc := api.getAttribute(&minor, 76, device); rc != 0 {
		return 0, 0, fmt.Errorf("CUDA compute capability minor query failed: %d", rc)
	}
	return int(major), int(minor), nil
}
