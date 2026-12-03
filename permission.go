package ntcamera

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Permission is the operating system's answer to whether the program may use
// the camera.
type Permission int

const (
	// PermissionUnknown comes with an error: there is no answer to report.
	PermissionUnknown Permission = iota
	// PermissionNotAsked means the user has not been asked yet.
	// RequestPermission asks, and so does the first capture.
	PermissionNotAsked
	// PermissionGranted means capture can start without a prompt.
	PermissionGranted
	// PermissionDenied means the user refused. Only the user can change it,
	// in Settings. Capture fails with ErrPermissionDenied.
	PermissionDenied
	// PermissionRestricted means the user cannot grant the camera, for
	// example under device management or Screen Time. Capture fails with
	// ErrPermissionDenied.
	PermissionRestricted
)

func (p Permission) String() string {
	switch p {
	case PermissionNotAsked:
		return "not asked"
	case PermissionGranted:
		return "granted"
	case PermissionDenied:
		return "denied"
	case PermissionRestricted:
		return "restricted"
	}
	return "unknown"
}

// avPermission reads an AVAuthorizationStatus raw value.
func avPermission(raw int) Permission {
	switch raw {
	case 0:
		return PermissionNotAsked
	case 1:
		return PermissionRestricted
	case 2:
		return PermissionDenied
	case 3:
		return PermissionGranted
	}
	return PermissionUnknown
}

// authorizer is the system's camera permission: status never prompts and
// request asks the user once and returns at once.
type authorizer interface {
	status() Permission
	request()
}

// requestPermission asks only when the user has not been asked, then checks
// every poll until the user answers or ctx is done. A done ctx returns the
// permission as it stands, read without asking, with ctx's error. It never
// starts capture, so an answer that comes after ctx is done turns nothing on.
func requestPermission(ctx context.Context, a authorizer, poll time.Duration) (Permission, error) {
	p := a.status()
	if err := ctx.Err(); err != nil {
		return p, err
	}
	if p != PermissionNotAsked {
		return p, nil
	}
	a.request()
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return a.status(), ctx.Err()
		case <-tick.C:
			if p := a.status(); p != PermissionNotAsked {
				return p, nil
			}
		}
	}
}

// avStartError names a failed start of the Swift capture session. Codes 0
// (started) and 1 (waiting for permission) are not failures.
func avStartError(code int) error {
	switch code {
	case 2:
		return ErrPermissionDenied
	case 3:
		return ErrDeviceUnavailable
	case 4:
		return errors.New("camera does not support the requested dimensions")
	case 6:
		return fmt.Errorf("%w: camera access is restricted on this device", ErrPermissionDenied)
	}
	return errors.New("AVFoundation could not start the capture session")
}

// permissionReply is the macOS worker's answer to a permission probe:
// AVAuthorizationStatus's raw value, or why there is none.
type permissionReply struct {
	Status *int
	Error  string
}

func (r permissionReply) permission() (Permission, error) {
	if r.Error != "" {
		return PermissionUnknown, errors.New(r.Error)
	}
	if r.Status != nil {
		if p := avPermission(*r.Status); p != PermissionUnknown {
			return p, nil
		}
	}
	return PermissionUnknown, errors.New("ntcamera: invalid permission reply from worker")
}
