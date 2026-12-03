//go:build ios && cgo && ntcamera_devicecheck

// Package ioscheck supplies the UIKit lifecycle for the opt-in hardware test host.
package ioscheck

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework UIKit -framework AVFoundation -framework Foundation
#include <stdlib.h>
void runCameraCheck(void);
void displayCameraCheck(const char *);
void showCameraFrame(const void *, int, int);
void clearCameraFrame(void);
int cameraCheckInterfaceOrientation(void);
int cameraCheckHorizonAngle(const char *);
int cameraCheckRunningSessions(void);
*/
import "C"

import (
	"image"
	"runtime"
	"time"
	"unsafe"
)

// UIKit must run on the initial OS thread.
func init() { runtime.LockOSThread() }

var active = make(chan struct{})
var background = make(chan struct{}, 1)
var foreground = make(chan struct{}, 1)
var events = make(chan Event, 256)

// Event is something the scene or AVFoundation reported, with when.
type Event struct {
	At   time.Time
	Text string
}

// Scene callbacks run serially on UIKit's main thread.
//
//export cameraCheckActive
func cameraCheckActive() {
	select {
	case <-active:
	default:
		close(active)
	}
}

//export cameraCheckBackground
func cameraCheckBackground() {
	select {
	case background <- struct{}{}:
	default:
	}
}

//export cameraCheckForeground
func cameraCheckForeground() {
	select {
	case foreground <- struct{}{}:
	default:
	}
}

// AVFoundation notifications arrive on its own threads, scene ones on the
// main thread. A full buffer drops the newest.
//
//export cameraCheckSessionEvent
func cameraCheckSessionEvent(text *C.char) {
	select {
	case events <- Event{time.Now(), C.GoString(text)}:
	default:
	}
}

func Ready() <-chan struct{}      { return active }
func Background() <-chan struct{} { return background }
func Foreground() <-chan struct{} { return foreground }

// Events reports scene activation and capture session start, stop and
// interruption, in order.
func Events() <-chan Event { return events }

func Run() { C.runCameraCheck() }

func Display(message string) {
	s := C.CString(message)
	defer C.free(unsafe.Pointer(s))
	C.displayCameraCheck(s)
}

// ShowFrame puts a frame on screen. It is not kept.
func ShowFrame(img *image.RGBA) {
	b := img.Bounds()
	if b.Empty() || img.Stride != 4*b.Dx() {
		return
	}
	C.showCameraFrame(unsafe.Pointer(&img.Pix[0]), C.int(b.Dx()), C.int(b.Dy()))
}

// ClearFrame takes the last frame off the screen.
func ClearFrame() { C.clearCameraFrame() }

// InterfaceOrientation is the check scene's UIInterfaceOrientation raw
// value: 1 portrait, 2 upside down, 3 landscape right, 4 landscape left, or
// 0 before the scene connects.
func InterfaceOrientation() int { return int(C.cameraCheckInterfaceOrientation()) }

// HorizonAngle is AVFoundation's clockwise rotation in degrees for
// horizon-level capture from the camera with this unique ID, which follows
// how the device is held. It reports false before iOS 17.
func HorizonAngle(uniqueID string) (int, bool) {
	s := C.CString(uniqueID)
	defer C.free(unsafe.Pointer(s))
	angle := int(C.cameraCheckHorizonAngle(s))
	return angle, angle >= 0
}

// RunningSessions counts capture sessions AVFoundation says are running.
func RunningSessions() int { return int(C.cameraCheckRunningSessions()) }
