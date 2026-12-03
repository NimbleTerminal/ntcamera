//go:build darwin && !ios && ntcamera_macos && ntcamera_avfoundation && cgo

package ntcamera

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"golang.org/x/sys/unix"
	"nimbleterminal.dev/ntmediabox"
)

// ServeWorker serves video from AVFoundation over the inherited media socket.
func ServeWorker(device string) error {
	if _, err := (Mode{device, "BGRA", 640, 480}).OpenRequest(true); err != nil {
		return err
	}
	if err := checkWorkerSocket(); err != nil {
		return err
	}
	camera := newAVCamera(device)
	defer camera.destroy()
	conn := ntmediabox.WorkerConn()
	defer conn.Close()
	return serve(conn, device, camera)
}

func checkWorkerSocket() error {
	kind, err := unix.GetsockoptInt(3, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || kind != unix.SOCK_STREAM {
		return errors.New("ntcamera: missing worker socket")
	}
	return nil
}

// ServeModeProbe writes device names (empty selector) or sizes to the host.
func ServeModeProbe(device string) error {
	if err := checkWorkerSocket(); err != nil {
		return err
	}
	result, err := discoverAV(device)
	if err != nil {
		return err
	}
	conn := ntmediabox.WorkerConn()
	defer conn.Close()
	_, err = io.WriteString(conn, result)
	return err
}

// ServePermissionProbe writes the camera permission to the host. With
// request, it first shows the prompt if the user has not been asked and
// waits for the answer; the host ends the worker to give up. It never
// starts capture.
func ServePermissionProbe(request bool) error {
	if err := checkWorkerSocket(); err != nil {
		return err
	}
	if request {
		if _, err := requestPermission(context.Background(), avAuthorizer{}, 50*time.Millisecond); err != nil {
			return err
		}
	}
	status := avAuthorizationRaw()
	conn := ntmediabox.WorkerConn()
	defer conn.Close()
	return json.NewEncoder(conn).Encode(permissionReply{Status: &status})
}
