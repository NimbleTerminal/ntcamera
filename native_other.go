//go:build (!linux || android || (!amd64 && !arm64)) && (!darwin || ios || !ntcamera_macos) && !(ios && cgo && ntcamera_avfoundation)

package ntcamera

import "nimbleterminal.dev/ntmediabox"

func startHelper(WorkerConfig, Mode, captureOptions, func(ntmediabox.Status), func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
	return nil, ErrUnsupported
}

// ServeWorker reports ErrUnsupported on platforms without a native backend.
func ServeWorker(string) error { return ErrUnsupported }

// ServePermissionProbe reports ErrUnsupported: only the macOS worker has a
// permission probe.
func ServePermissionProbe(bool) error { return ErrUnsupported }
