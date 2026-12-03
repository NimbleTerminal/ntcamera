//go:build darwin && !ios && ntcamera_macos && (!ntcamera_avfoundation || !cgo)

package ntcamera

// ServeWorker requires the worker build containing the AVFoundation backend.
func ServeWorker(string) error { return ErrUnsupported }

// ServeModeProbe requires the AVFoundation worker build.
func ServeModeProbe(string) error { return ErrUnsupported }

// ServePermissionProbe requires the AVFoundation worker build.
func ServePermissionProbe(bool) error { return ErrUnsupported }
