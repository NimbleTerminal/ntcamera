//go:build (darwin && !ios && ntcamera_macos && ntcamera_avfoundation && cgo) || (ios && ntcamera_avfoundation && cgo)

package ntcamera

/*
#cgo LDFLAGS: -lNTCameraCapture -L/usr/lib/swift -framework AVFoundation -framework CoreMedia -framework CoreVideo -framework Foundation
#cgo ios LDFLAGS: -framework UIKit
#include <stdint.h>
#include <stdlib.h>
char *ntcam_discover(const char *id);
void *ntcam_create(const char *id);
int32_t ntcam_start(void *cam, int32_t width, int32_t height);
void ntcam_stop(void *cam);
void ntcam_destroy(void *cam);
int32_t ntcam_running(void *cam);
void *ntcam_take_buffer(void *cam, const void **pixels, intptr_t *layout);
void ntcam_return(void *buffer);
int32_t ntcam_authorization(void);
void ntcam_request_access(void);
int32_t ntcam_position(void *cam);
int32_t ntcam_interface_orientation(void);
int32_t ntcam_interruption(void *cam);
*/
import "C"

import (
	"errors"
	"fmt"
	"time"
	"unsafe"

	"nimbleterminal.dev/ntcamera/internal/avfoundation"
	"nimbleterminal.dev/ntmediabox"
)

type avCamera struct {
	ptr                unsafe.Pointer
	permissionDeadline time.Time

	// frames checks and samples each buffer the bridge hands over.
	frames avFrames
}

func newAVCamera(device string) *avCamera {
	id := C.CString(device)
	defer C.free(unsafe.Pointer(id))
	return &avCamera{ptr: C.ntcam_create(id)}
}

func (c *avCamera) destroy() { C.ntcam_destroy(c.ptr) }

func (c *avCamera) Start(format string, width, height int) error {
	if format != "BGRA" || width < 1 || height < 1 || width > ntmediabox.MaxFrameSide || height > ntmediabox.MaxFrameSide {
		return errors.New("ntcamera: invalid AVFoundation mode")
	}
	switch code := C.ntcam_start(c.ptr, C.int32_t(width), C.int32_t(height)); code {
	case 0:
		c.permissionDeadline = time.Time{}
		c.frames.width, c.frames.height = width, height
		c.frames.position = Position(C.ntcam_position(c.ptr))
		return nil
	case 1:
		if c.permissionDeadline.IsZero() {
			c.permissionDeadline = time.Now().Add(time.Minute)
		}
		if time.Now().After(c.permissionDeadline) {
			return ErrPermissionTimeout
		}
		return errPermissionPending
	default:
		return avStartError(int(code))
	}
}

func (c *avCamera) Release() error {
	c.permissionDeadline = time.Time{}
	C.ntcam_stop(c.ptr)
	c.frames.sampler = avfoundation.Sampler{}
	return nil
}

// Frame samples the latest buffer at the size and stride it came with,
// which need not be the size asked for (see avFrames.frame).
func (c *avCamera) Frame(boxW, boxH int) ([]byte, int, int, error) {
	var data unsafe.Pointer
	var raw [8]C.intptr_t
	sample := C.ntcam_take_buffer(c.ptr, &data, &raw[0])
	if sample != nil {
		defer C.ntcam_return(sample)
	}
	if raw[0] == 0 {
		return nil, 0, 0, c.alive()
	}
	l := avLayout{
		format: uint32(raw[1]), width: int(raw[2]), height: int(raw[3]),
		stride: int(raw[4]), size: int(raw[5]), rotation: int(raw[6]), lock: int(raw[7]),
	}
	if sample == nil && l.lock == 0 {
		// The bridge kept the buffer without saying why.
		l.lock = -1
	}
	l.unmapped = sample != nil && data == nil
	return c.frames.frame(l, func(n int) []byte { return unsafe.Slice((*byte)(data), n) }, currentInterfaceOrientation, boxW, boxH)
}

// alive reports a capture session that has stopped by itself, as after a
// runtime error. An interrupted session counts as alive: its frames return
// when the interruption ends. The decoder also asks on ticks that the rate
// cap skips.
func (c *avCamera) alive() error {
	if C.ntcam_running(c.ptr) == 0 {
		return fmt.Errorf("%w: the capture session stopped", ErrDeviceUnavailable)
	}
	return nil
}

// interruption reads whether iOS has interrupted the capture session, and
// why. Serve calls it on the goroutine that starts and stops the camera.
func (c *avCamera) interruption() Interruption {
	return avInterruption(int(C.ntcam_interruption(c.ptr)))
}

func discoverAV(device string) (string, error) {
	var id *C.char
	if device != "" {
		id = C.CString(device)
		defer C.free(unsafe.Pointer(id))
	}
	result := C.ntcam_discover(id)
	if result == nil {
		return "", errors.New("AVFoundation discovery failed")
	}
	defer C.free(unsafe.Pointer(result))
	return C.GoString(result), nil
}

// avAuthorizer is AVFoundation's video authorization for this process.
type avAuthorizer struct{}

func (avAuthorizer) status() Permission { return avPermission(int(C.ntcam_authorization())) }
func (avAuthorizer) request()           { C.ntcam_request_access() }

// avAuthorizationRaw is AVAuthorizationStatus's raw value for video.
func avAuthorizationRaw() int { return int(C.ntcam_authorization()) }

// currentInterfaceOrientation is the app's interface orientation as last
// read on the main queue: interfacePending in an app until the main queue
// has answered since the session started, and interfaceUnknown outside an
// app or without a window scene.
func currentInterfaceOrientation() interfaceOrientation {
	return interfaceOrientation(C.ntcam_interface_orientation())
}
