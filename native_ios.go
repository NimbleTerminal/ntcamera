//go:build ios && cgo && ntcamera_avfoundation

package ntcamera

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	"golang.org/x/sys/unix"

	"nimbleterminal.dev/ntmediabox"
)

func startHelper(_ WorkerConfig, mode Mode, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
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
		defer camera.destroy()
		serve(backend, mode.Device, camera)
	}()
	return ntmediabox.NewClientWithKill(host, onStatus, onFrame, func() { <-done }), nil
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
	if reply.Error != "" {
		return reply, errors.New(reply.Error)
	}
	return reply, ctx.Err()
}

// iOS capture runs inside the application.
func ServeModeProbe(string) error { return ErrUnsupported }
func ServeWorker(string) error    { return ErrUnsupported }
