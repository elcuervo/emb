//go:build linux

package onnx

import (
	"errors"
	"strings"
	"sync"
	"testing"
)

func resetCUDADriver(t *testing.T) {
	t.Helper()
	origOnce, origDriver := cudaDriverOnce, cudaDriver
	origDlopen, origDlsym, origDlclose, origRegister := cudaDlopen, cudaDlsym, cudaDlclose, cudaRegisterFunc
	t.Cleanup(func() {
		cudaDriverOnce, cudaDriver = origOnce, origDriver
		cudaDlopen, cudaDlsym, cudaDlclose, cudaRegisterFunc = origDlopen, origDlsym, origDlclose, origRegister
	})
	cudaDriverOnce = new(sync.Once)
	cudaDriver = cudaDriverAPI{}
}

func TestLoadCUDADriver(t *testing.T) {
	t.Run("all opens fail", func(t *testing.T) {
		resetCUDADriver(t)
		cudaDlopen = func(string, int) (uintptr, error) { return 0, errors.New("no libcuda") }
		api := loadCUDADriver()
		if api.err == nil || !strings.Contains(api.err.Error(), "loading CUDA driver") {
			t.Fatalf("load error = %v, want loading CUDA driver", api.err)
		}
	})

	t.Run("symbol failure closes and tries next then succeeds", func(t *testing.T) {
		resetCUDADriver(t)
		opens := 0
		var closed []uintptr
		cudaDlopen = func(string, int) (uintptr, error) {
			opens++
			return uintptr(opens), nil
		}
		cudaDlsym = func(handle uintptr, name string) (uintptr, error) {
			if handle == 1 {
				return 0, errors.New("missing sym")
			}
			return 42, nil
		}
		cudaDlclose = func(handle uintptr) error { closed = append(closed, handle); return nil }
		cudaRegisterFunc = func(fptr any, _ uintptr) {
			switch p := fptr.(type) {
			case *func(uint32) int32:
				*p = func(uint32) int32 { return 0 }
			case *func(*int32, int32) int32:
				*p = func(*int32, int32) int32 { return 0 }
			case *func(*int32, int32, int32) int32:
				*p = func(*int32, int32, int32) int32 { return 0 }
			}
		}
		api := loadCUDADriver()
		if api.err != nil || api.init == nil || api.getDevice == nil || api.getAttribute == nil {
			t.Fatalf("driver = %+v, want populated driver", api)
		}
		if opens != 2 || len(closed) != 1 || closed[0] != 1 {
			t.Fatalf("opens=%d closed=%v, want first handle closed after symbol failure", opens, closed)
		}
	})

	t.Run("registerCUDAFuncs propagates missing symbols", func(t *testing.T) {
		resetCUDADriver(t)
		cudaDlsym = func(uintptr, string) (uintptr, error) { return 0, errors.New("missing") }
		if err := registerCUDAFuncs(1, &cudaDriverAPI{}); err == nil || !strings.Contains(err.Error(), "resolving cuInit") {
			t.Fatalf("register err = %v, want resolving cuInit", err)
		}
	})
}

func TestQueryCUDAComputeCapability(t *testing.T) {
	t.Run("out of range", func(t *testing.T) {
		resetCUDADriver(t)
		if _, _, err := queryCUDAComputeCapability(-1); err == nil || !strings.Contains(err.Error(), "out of range") {
			t.Fatalf("err = %v, want out of range", err)
		}
	})

	t.Run("driver load error", func(t *testing.T) {
		resetCUDADriver(t)
		cudaDriverOnce.Do(func() { cudaDriver.err = errors.New("load failed") })
		if _, _, err := queryCUDAComputeCapability(0); err == nil || !strings.Contains(err.Error(), "load failed") {
			t.Fatalf("err = %v, want load failure", err)
		}
	})

	ready := func(t *testing.T) {
		t.Helper()
		cudaDriverOnce.Do(func() {})
		cudaDriver = cudaDriverAPI{}
	}
	t.Run("init failure", func(t *testing.T) {
		resetCUDADriver(t)
		ready(t)
		cudaDriver.init = func(uint32) int32 { return 1 }
		if _, _, err := queryCUDAComputeCapability(0); err == nil || !strings.Contains(err.Error(), "cuInit failed: 1") {
			t.Fatalf("err = %v, want cuInit failure", err)
		}
	})
	t.Run("device failure", func(t *testing.T) {
		resetCUDADriver(t)
		ready(t)
		cudaDriver.init = func(uint32) int32 { return 0 }
		cudaDriver.getDevice = func(*int32, int32) int32 { return 2 }
		if _, _, err := queryCUDAComputeCapability(1); err == nil || !strings.Contains(err.Error(), "cuDeviceGet(1) failed: 2") {
			t.Fatalf("err = %v, want device failure", err)
		}
	})
	t.Run("major failure", func(t *testing.T) {
		resetCUDADriver(t)
		ready(t)
		cudaDriver.init = func(uint32) int32 { return 0 }
		cudaDriver.getDevice = func(d *int32, _ int32) int32 { *d = 0; return 0 }
		cudaDriver.getAttribute = func(*int32, int32, int32) int32 { return 3 }
		if _, _, err := queryCUDAComputeCapability(0); err == nil || !strings.Contains(err.Error(), "major query failed: 3") {
			t.Fatalf("err = %v, want major failure", err)
		}
	})
	t.Run("minor failure", func(t *testing.T) {
		resetCUDADriver(t)
		ready(t)
		cudaDriver.init = func(uint32) int32 { return 0 }
		cudaDriver.getDevice = func(d *int32, _ int32) int32 { *d = 0; return 0 }
		cudaDriver.getAttribute = func(_ *int32, attr int32, _ int32) int32 {
			if attr == 75 {
				return 0
			}
			return 4
		}
		if _, _, err := queryCUDAComputeCapability(0); err == nil || !strings.Contains(err.Error(), "minor query failed: 4") {
			t.Fatalf("err = %v, want minor failure", err)
		}
	})
	t.Run("success", func(t *testing.T) {
		resetCUDADriver(t)
		ready(t)
		cudaDriver.init = func(uint32) int32 { return 0 }
		cudaDriver.getDevice = func(d *int32, _ int32) int32 { *d = 0; return 0 }
		cudaDriver.getAttribute = func(v *int32, attr int32, _ int32) int32 {
			if attr == 75 {
				*v = 8
			} else {
				*v = 6
			}
			return 0
		}
		major, minor, err := queryCUDAComputeCapability(0)
		if err != nil || major != 8 || minor != 6 {
			t.Fatalf("capability = %d.%d err=%v, want 8.6", major, minor, err)
		}
	})
}
