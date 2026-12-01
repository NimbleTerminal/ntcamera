//go:build (!linux || android || (!amd64 && !arm64)) && (!darwin || ios || !ntcamera_macos) && !(ios && cgo && ntcamera_avfoundation)

package ntcamera

import "context"

// ListDevices reports ErrUnsupported on platforms without discovery.
func ListDevices() ([]Device, error) { return nil, ErrUnsupported }

// ListModes reports ErrUnsupported on platforms without discovery.
func ListModes(context.Context, WorkerConfig, string) ([]ModeRange, error) {
	return nil, ErrUnsupported
}

// ServeModeProbe requires the Linux V4L2 worker.
func ServeModeProbe(string) error { return ErrUnsupported }
