package ntcamera

import (
	"sync/atomic"

	"nimbleterminal.dev/ntmediabox"
)

// Interruption says why the system has taken the camera from a playing
// session for now. While interrupted, the session still reads Playing but
// delivers no frames. When the interruption ends, frames return by
// themselves, without Play.
type Interruption int

const (
	// NotInterrupted is a session the system has not interrupted, and
	// every session that is not playing.
	NotInterrupted Interruption = iota
	// InterruptedInBackground means the app is in the background, where
	// iOS does not allow the camera.
	InterruptedInBackground
	// InterruptedByAnotherApp means another app is using the camera.
	InterruptedByAnotherApp
	// InterruptedByMultitasking means other apps share the screen, as in
	// Split View, Slide Over or Stage Manager on an iPad.
	InterruptedByMultitasking
	// InterruptedBySystemPressure means the device is too hot or short of
	// power to run the camera.
	InterruptedBySystemPressure
	// InterruptedOther is an interruption for a reason not named above,
	// or one whose reason the system has not yet given.
	InterruptedOther
)

func (i Interruption) String() string {
	switch i {
	case NotInterrupted:
		return "not interrupted"
	case InterruptedInBackground:
		return "in the background"
	case InterruptedByAnotherApp:
		return "camera in use by another app"
	case InterruptedByMultitasking:
		return "other apps on screen"
	case InterruptedBySystemPressure:
		return "system pressure"
	}
	return "interrupted"
}

// avInterruption reads an AVCaptureSession.InterruptionReason raw value: 0
// for none, and -1 for a session that is interrupted before its reason has
// arrived. ntcamera captures no audio, so an audio interruption (2) is not
// named, and neither is a reason newer than this table.
func avInterruption(raw int) Interruption {
	switch raw {
	case 0:
		return NotInterrupted
	case 1:
		return InterruptedInBackground
	case 3:
		return InterruptedByAnotherApp
	case 4:
		return InterruptedByMultitasking
	case 5:
		return InterruptedBySystemPressure
	}
	return InterruptedOther
}

// interrupter is a camera that can say whether the system has interrupted
// it. Serve asks it from the goroutine that drives the camera.
type interrupter interface {
	interruption() Interruption
}

// backendSignals is what a backend in the host's process tells its session
// beside the media protocol. A worker in another process sets nothing.
type backendSignals struct {
	interruption atomic.Int32
	// restarts counts the Play calls that turned a paused session on
	// again, so a rate gate on the host can start afresh.
	restarts atomic.Uint64
	// capture is the numbers behind the latest frame, from a backend that
	// keeps them (Session.CaptureInfo), with the commands it had handled.
	capture atomic.Pointer[capturedInfo]
	// sent counts the commands the session has sent that the backend
	// counts as handled (decoder.commands): the first open, and each
	// Reconfigure, Play, Pause and Stop.
	sent atomic.Uint64
}

// capturedInfo is the numbers behind a frame and how many of the host's
// commands the backend had handled when it took the frame.
type capturedInfo struct {
	info     CaptureInfo
	commands uint64
}

// Interruption reports whether the system has interrupted this playing
// session, and why. It reads NotInterrupted whenever State is not Playing.
// Poll it with State, for example from the UI tick or the frame loop, to
// tell an interrupted camera from one that is slow to send frames. Like
// State, it never waits for Pause, Play, Stop or Reconfigure under way on
// another goroutine: it reads what the session last heard.
//
// Only iOS and iPadOS report interruptions, and the synthetic camera when
// the program interrupts it (SyntheticCamera.Interrupt). Elsewhere it is
// always NotInterrupted.
func (s *Session) Interruption() Interruption {
	if s.signals == nil || s.State() != ntmediabox.Playing {
		return NotInterrupted
	}
	return Interruption(s.signals.interruption.Load())
}
