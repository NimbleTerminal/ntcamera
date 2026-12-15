//go:build ios && cgo && ntcamera_avfoundation

package ntcamera

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"

	"nimbleterminal.dev/ntmediabox"
)

func startHelper(_ WorkerConfig, mode Mode, opts captureOptions, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
	if mode.Format != "BGRA" {
		return nil, errors.New("ntcamera: iOS capture requires BGRA")
	}
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, err
	}
	// Nonblocking descriptors let Go interrupt a pending read/write on close.
	for _, fd := range fds {
		err = unix.SetNonblock(fd, true)
		if err == nil {
			// A peer close during a write should report EPIPE without signaling the app.
			err = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_NOSIGPIPE, 1)
		}
		if err != nil {
			unix.Close(fds[0])
			unix.Close(fds[1])
			return nil, err
		}
	}
	host := os.NewFile(uintptr(fds[0]), "camera-client")
	backend := os.NewFile(uintptr(fds[1]), "camera-capture")
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer backend.Close()
		camera := newAVCamera(mode.Device)
		camera.frames.upright = opts.upright
		defer camera.destroy()
		serveWith(backend, mode.Device, camera, opts)
	}()
	return ntmediabox.NewClientWithOptions(host, opts.clientOptions(onStatus, onFrame, func() { <-done })), nil
}

func probeAVFoundation(ctx context.Context, _ WorkerConfig, device string) (avDiscovery, error) {
	var reply avDiscovery
	if err := ctx.Err(); err != nil {
		return reply, err
	}
	data, err := discoverAV(device)
	if err != nil {
		return reply, err
	}
	if err = json.Unmarshal([]byte(data), &reply); err != nil {
		return reply, err
	}
	if err := reply.err(); err != nil {
		return reply, err
	}
	return reply, ctx.Err()
}

// iOS capture runs inside the application.
func ServeModeProbe(string) error { return ErrUnsupported }
func ServeWorker(string) error    { return ErrUnsupported }

// ServePermissionProbe is for the macOS worker. On iOS, call
// CameraPermission or RequestPermission.
func ServePermissionProbe(bool) error { return ErrUnsupported }

// CameraPermission reports whether the app may use the camera. It never
// prompts and never starts capture.
func CameraPermission() (Permission, error) {
	if p := (avAuthorizer{}).status(); p != PermissionUnknown {
		return p, nil
	}
	return PermissionUnknown, errors.New("ntcamera: AVFoundation reported an unknown authorization status")
}

// RequestPermission shows the system's camera prompt if the user has not
// been asked, and waits for the answer or for ctx. It returns at once when
// the user has already answered. It never starts capture, so call it while
// the program loads and start a session later without a prompt appearing
// then. When ctx is done, before or while waiting, it returns the
// permission as it stands, read without asking, with ctx's error: while the
// prompt is unanswered that is PermissionNotAsked. The prompt stays up and
// the user's answer still counts. The app's
// Info.plist must carry NSCameraUsageDescription, or iOS ends the app.
func RequestPermission(ctx context.Context) (Permission, error) {
	return requestPermission(ctx, avAuthorizer{}, 50*time.Millisecond)
}
