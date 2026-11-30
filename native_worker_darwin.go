//go:build darwin && !ios && ntcamera_macos && ntcamera_avfoundation && cgo

package ntcamera

/*
#cgo LDFLAGS: -lNTCameraCapture -L/usr/lib/swift -framework AVFoundation -framework CoreMedia -framework CoreVideo -framework Foundation
#include <stdint.h>
#include <stdlib.h>
char *ntcam_discover(const char *id);
void *ntcam_create(const char *id);
int32_t ntcam_start(void *cam, int32_t width, int32_t height);
void ntcam_stop(void *cam);
void ntcam_destroy(void *cam);
int32_t ntcam_running(void *cam);
void *ntcam_take(void *cam, int32_t width, int32_t height, const void **pixels, intptr_t *stride);
void ntcam_return(void *buffer);
*/
import "C"

import (
	"errors"
	"fmt"
	"io"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
	"nimbleterminal.dev/ntcamera/internal/avfoundation"
	"nimbleterminal.dev/ntmediabox"
)

type avCamera struct {
	ptr                unsafe.Pointer
	width, height      int
	permissionDeadline time.Time
}

// ServeWorker serves video from AVFoundation over the inherited media socket.
func ServeWorker(device string) error {
	if _, err := (Mode{device, "BGRA", 640, 480}).OpenRequest(true); err != nil {
		return err
	}
	if err := checkWorkerSocket(); err != nil {
		return err
	}
	id := C.CString(device)
	defer C.free(unsafe.Pointer(id))
	camera := &avCamera{ptr: C.ntcam_create(id)}
	defer C.ntcam_destroy(camera.ptr)
	conn := ntmediabox.WorkerConn()
	defer conn.Close()
	return serve(conn, device, camera)
}

func (c *avCamera) Start(format string, width, height int) error {
	if format != "BGRA" || width < 1 || height < 1 || width > ntmediabox.MaxFrameSide || height > ntmediabox.MaxFrameSide {
		return errors.New("ntcamera: invalid AVFoundation mode")
	}
	switch C.ntcam_start(c.ptr, C.int32_t(width), C.int32_t(height)) {
	case 0:
		c.permissionDeadline = time.Time{}
		c.width, c.height = width, height
		return nil
	case 1:
		if c.permissionDeadline.IsZero() {
			c.permissionDeadline = time.Now().Add(time.Minute)
		}
		if time.Now().After(c.permissionDeadline) {
			return ErrPermissionTimeout
		}
		return errPermissionPending
	case 2:
		return fmt.Errorf("%w or restricted by macOS", ErrPermissionDenied)
	case 3:
		return fmt.Errorf("%w to the confined worker", ErrDeviceUnavailable)
	case 4:
		return errors.New("camera does not support the requested dimensions")
	default:
		return errors.New("AVFoundation could not start the capture session")
	}
}

func (c *avCamera) Release() error {
	c.permissionDeadline = time.Time{}
	C.ntcam_stop(c.ptr)
	return nil
}

func (c *avCamera) Frame(boxW, boxH int) ([]byte, int, int, error) {
	var data unsafe.Pointer
	var stride C.intptr_t
	sample := C.ntcam_take(c.ptr, C.int32_t(c.width), C.int32_t(c.height), &data, &stride)
	if sample == nil {
		if stride < 0 {
			return nil, 0, 0, errors.New("AVFoundation returned an unexpected pixel layout")
		}
		if C.ntcam_running(c.ptr) == 0 {
			return nil, 0, 0, fmt.Errorf("%w: the capture session stopped", ErrDeviceUnavailable)
		}
		return nil, 0, 0, nil
	}
	defer C.ntcam_return(sample)
	if data == nil || stride < C.intptr_t(c.width*4) || stride > (256<<20)/C.intptr_t(c.height) {
		return nil, 0, 0, errors.New("invalid camera row stride")
	}
	src := unsafe.Slice((*byte)(data), int(stride)*c.height)
	return avfoundation.RGBA(src, c.width, c.height, int(stride), boxW, boxH)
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
	var id *C.char
	if device != "" {
		id = C.CString(device)
		defer C.free(unsafe.Pointer(id))
	}
	result := C.ntcam_discover(id)
	if result == nil {
		return errors.New("AVFoundation discovery failed")
	}
	defer C.free(unsafe.Pointer(result))
	conn := ntmediabox.WorkerConn()
	defer conn.Close()
	_, err := io.WriteString(conn, C.GoString(result))
	return err
}
