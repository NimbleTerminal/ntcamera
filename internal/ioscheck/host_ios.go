//go:build ios && cgo && ntcamera_devicecheck

// Package ioscheck supplies the UIKit lifecycle for the opt-in hardware test host.
package ioscheck

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework UIKit -framework Foundation
#include <stdlib.h>
void runCameraCheck(void);
void displayCameraCheck(const char *);
*/
import "C"

import (
	"runtime"
	"unsafe"
)

// UIKit must run on the initial OS thread.
func init() { runtime.LockOSThread() }

var active = make(chan struct{})
var background = make(chan struct{}, 1)
var foreground = make(chan struct{}, 1)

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

func Ready() <-chan struct{}      { return active }
func Background() <-chan struct{} { return background }
func Foreground() <-chan struct{} { return foreground }
func Run()                        { C.runCameraCheck() }
func Display(message string) {
	s := C.CString(message)
	defer C.free(unsafe.Pointer(s))
	C.displayCameraCheck(s)
}
