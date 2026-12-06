package ntcamera

import (
	"sync/atomic"
	"testing"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

func TestInterruptionString(t *testing.T) {
	for i, want := range map[Interruption]string{
		NotInterrupted:              "not interrupted",
		InterruptedInBackground:     "in the background",
		InterruptedByAnotherApp:     "camera in use by another app",
		InterruptedByMultitasking:   "other apps on screen",
		InterruptedBySystemPressure: "system pressure",
		InterruptedOther:            "interrupted",
		Interruption(99):            "interrupted",
	} {
		if got := i.String(); got != want {
			t.Errorf("%d: %q, want %q", int(i), got, want)
		}
	}
}

// AVCaptureSession.InterruptionReason's raw values, from the iOS 27.2 SDK,
// and -1 for an interrupted session whose reason has not arrived.
func TestAVInterruption(t *testing.T) {
	for raw, want := range map[int]Interruption{
		0:  NotInterrupted,
		1:  InterruptedInBackground,     // videoDeviceNotAvailableInBackground
		2:  InterruptedOther,            // audioDeviceInUseByAnotherClient: no audio is captured
		3:  InterruptedByAnotherApp,     // videoDeviceInUseByAnotherClient
		4:  InterruptedByMultitasking,   // videoDeviceNotAvailableWithMultipleForegroundApps
		5:  InterruptedBySystemPressure, // videoDeviceNotAvailableDueToSystemPressure
		6:  InterruptedOther,            // sensitiveContentMitigationActivated
		7:  InterruptedOther,
		-1: InterruptedOther,
	} {
		if got := avInterruption(raw); got != want {
			t.Errorf("reason %d: %v, want %v", raw, got, want)
		}
	}
}

// interruptedCapture is a camera whose interruption the test sets.
type interruptedCapture struct {
	testCapture
	now atomic.Int32
}

func (c *interruptedCapture) interruption() Interruption { return Interruption(c.now.Load()) }

// A playing session reports what its backend says about interruption; a
// session that is not playing is not interrupted, whatever the backend
// last said.
func TestSessionReportsInterruptionWhilePlaying(t *testing.T) {
	cam := new(interruptedCapture)
	session, statuses := pipeSession(t, cam, Mode{"default", "BGRA", 640, 480})
	waitFor(t, statuses, ntmediabox.Playing)
	if got := session.Interruption(); got != NotInterrupted {
		t.Fatalf("a live session reads %v", got)
	}
	becomes := func(want Interruption) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for session.Interruption() != want {
			if time.Now().After(deadline) {
				t.Fatalf("interruption %v, want %v", session.Interruption(), want)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	cam.now.Store(int32(InterruptedByMultitasking))
	becomes(InterruptedByMultitasking)
	if session.State() != ntmediabox.Playing {
		t.Fatalf("an interrupted session reads %v", session.State())
	}
	cam.now.Store(int32(NotInterrupted))
	becomes(NotInterrupted)
	cam.now.Store(int32(InterruptedInBackground))
	becomes(InterruptedInBackground)
	if err := session.Pause(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Paused)
	if got := session.Interruption(); got != NotInterrupted {
		t.Fatalf("a paused session reads %v", got)
	}
	if err := session.Play(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Playing)
	becomes(InterruptedInBackground)
	session.Close()
	if got := session.Interruption(); got != NotInterrupted {
		t.Fatalf("a closed session reads %v", got)
	}
}

// A backend that cannot say, such as a worker in another process, never
// reports an interruption.
func TestSessionWithoutInterruptionsReadsNotInterrupted(t *testing.T) {
	session, statuses := pipeSession(t, new(testCapture), Mode{"video0", "YUYV", 640, 480})
	waitFor(t, statuses, ntmediabox.Playing)
	time.Sleep(100 * time.Millisecond)
	if got := session.Interruption(); got != NotInterrupted {
		t.Fatalf("interruption %v", got)
	}
	if got := (&Session{}).Interruption(); got != NotInterrupted {
		t.Fatalf("a zero session reads %v", got)
	}
}
