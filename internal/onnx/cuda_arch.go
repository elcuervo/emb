package onnx

import (
	"fmt"
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
)

// CUDAComputeCapability reports the compute capability (major, minor) of
// deviceID through the CUDA driver API. It is a package variable so tests can
// inject a capability without a GPU. CUDA_MINOR is 1 for sm_120 style GPUs:
// callers format it as sm_<major><minor>.
var CUDAComputeCapability = queryCUDAComputeCapability

// CUDAArch formats a compute capability as sm_75, sm_86, sm_120, etc.
func CUDAArch(major, minor int) string {
	return fmt.Sprintf("sm_%d%d", major, minor)
}

type cudaDriverAPI struct {
	init         func(flags uint32) int32
	getDevice    func(device *int32, ordinal int) int32
	getAttribute func(value *int32, attribute int, device int32) int32
	err          error
}

var (
	cudaDriverOnce sync.Once
	cudaDriver     cudaDriverAPI
)

func loadCUDADriver() cudaDriverAPI {
	cudaDriverOnce.Do(func() {
		var names []string
		switch runtime.GOOS {
		case "linux":
			names = []string{"libcuda.so.1", "libcuda.so"}
		case "windows":
			names = []string{"nvcuda.dll"}
		default:
			cudaDriver.err = fmt.Errorf("CUDA driver API not supported on %s", runtime.GOOS)
			return
		}
		var lastErr error
		for _, name := range names {
			lib, err := purego.Dlopen(name, purego.RTLD_NOW|purego.RTLD_GLOBAL)
			if err != nil {
				lastErr = err
				continue
			}
			var api cudaDriverAPI
			purego.RegisterLibFunc(&api.init, lib, "cuInit")
			purego.RegisterLibFunc(&api.getDevice, lib, "cuDeviceGet")
			purego.RegisterLibFunc(&api.getAttribute, lib, "cuDeviceGetAttribute")
			cudaDriver = api
			return
		}
		cudaDriver.err = fmt.Errorf("loading CUDA driver: %w", lastErr)
	})
	return cudaDriver
}

func queryCUDAComputeCapability(deviceID int) (int, int, error) {
	api := loadCUDADriver()
	if api.err != nil {
		return 0, 0, api.err
	}
	if rc := api.init(0); rc != 0 {
		return 0, 0, fmt.Errorf("cuInit failed: %d", rc)
	}
	var device int32
	if rc := api.getDevice(&device, deviceID); rc != 0 {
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
