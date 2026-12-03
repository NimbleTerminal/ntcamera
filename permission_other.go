//go:build !(ios && cgo && ntcamera_avfoundation) && !(darwin && !ios && ntcamera_macos)

package ntcamera

import "context"

// CameraPermission reports ErrUnsupported where native capture has no
// permission step apart from capture. On Linux the host's access to the
// device node decides, when StartSession opens it.
func CameraPermission() (Permission, error) { return PermissionUnknown, ErrUnsupported }

// RequestPermission reports ErrUnsupported where native capture has no
// permission step apart from capture. See CameraPermission.
func RequestPermission(context.Context) (Permission, error) { return PermissionUnknown, ErrUnsupported }
