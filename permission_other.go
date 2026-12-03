//go:build !(ios && cgo && ntcamera_avfoundation) && !(darwin && !ios && ntcamera_macos)

package ntcamera

import "context"

// CameraPermission reports whether the program may use the camera, without
// prompting and without starting capture. It answers on iOS and iPadOS with
// the AVFoundation backend, and on macOS through the signed worker. Here it
// returns ErrUnsupported: there is no permission step apart from capture.
// On Linux the host's access to the device node decides, when StartSession
// opens it.
func CameraPermission() (Permission, error) { return PermissionUnknown, ErrUnsupported }

// RequestPermission shows the system's camera prompt if the user has not
// been asked, and waits for the answer or for ctx, without starting
// capture. It works on iOS and iPadOS with the AVFoundation backend, and
// on macOS through the signed worker. Here it returns ErrUnsupported, as
// CameraPermission does.
func RequestPermission(context.Context) (Permission, error) { return PermissionUnknown, ErrUnsupported }
