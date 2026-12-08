package ntcamera

import (
	"image"
	"net"
	"sync"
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

// holdingConn is the host's end of a session's connection, whose writes a
// test can hold: a command such as Pause then waits inside the session for
// as long as the test likes, as it would for a backend slow to read.
type holdingConn struct {
	net.Conn
	mu      sync.Mutex
	gate    chan struct{} // while set, a write waits for it to close
	waiting chan struct{} // told when a held write starts to wait
}

// hold makes the next writes wait until release is called.
func (c *holdingConn) hold() (release func()) {
	gate := make(chan struct{})
	c.mu.Lock()
	c.gate = gate
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		c.gate = nil
		c.mu.Unlock()
		close(gate)
	}
}

func (c *holdingConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	gate := c.gate
	c.mu.Unlock()
	if gate != nil {
		c.waiting <- struct{}{}
		<-gate
	}
	return c.Conn.Write(p)
}

// holdingSession starts a session on cam, served in the test's process as
// pipeSession does, whose commands the test can hold on their way out.
func holdingSession(t *testing.T, cam capture, mode Mode) (*Session, *holdingConn, <-chan ntmediabox.Status) {
	t.Helper()
	s, host, _, statuses := holdingSessionWith(t, cam, mode, SessionOptions{Output: image.Pt(4, 3)}, nil)
	return s, host, statuses
}

// holdingSessionWith is holdingSession with options and a frame callback.
// The test can hold what the host sends, and what the backend sends.
func holdingSessionWith(t *testing.T, cam capture, mode Mode, opts SessionOptions, onFrame func(ntmediabox.Frame)) (s *Session, host, backend *holdingConn, statuses <-chan ntmediabox.Status) {
	t.Helper()
	host = &holdingConn{waiting: make(chan struct{}, 1)}
	backend = &holdingConn{waiting: make(chan struct{}, 1)}
	helper := func(_ WorkerConfig, mode Mode, opts captureOptions, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
		host.Conn, backend.Conn = net.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer backend.Close()
			_ = serveWith(backend, mode.Device, cam, opts)
		}()
		return ntmediabox.NewClientWithKill(host, onStatus, onFrame, func() { <-done }), nil
	}
	reports := make(chan ntmediabox.Status, 64)
	s, err := startSession(helper, WorkerConfig{}, mode, opts, func(st ntmediabox.Status) { reports <- st }, onFrame)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, host, backend, reports
}

// Interruption, State, Failure and CaptureInfo read the session without
// waiting for a command under way, so a program can call them from its
// frame loop while another goroutine pauses, plays, stops or
// reconfigures the camera, however long the backend takes to listen.
func TestReadingASessionDoesNotWaitForACommand(t *testing.T) {
	cam := new(interruptedCapture)
	session, conn, statuses := holdingSession(t, cam, Mode{"default", "BGRA", 640, 480})
	waitFor(t, statuses, ntmediabox.Playing)
	cam.now.Store(int32(InterruptedByAnotherApp))
	for deadline := time.Now().Add(2 * time.Second); session.Interruption() != InterruptedByAnotherApp; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("interruption %v", session.Interruption())
		}
	}
	for _, step := range []struct {
		name string
		call func() error
		want ntmediabox.State
	}{
		{"Pause", session.Pause, ntmediabox.Paused},
		{"Play", session.Play, ntmediabox.Playing},
		{"Reconfigure", func() error { return session.Reconfigure("BGRA", 320, 240) }, ntmediabox.Playing},
		{"Stop", session.Stop, ntmediabox.Idle},
	} {
		release := conn.hold()
		sent := make(chan error, 1)
		go func() { sent <- step.call() }()
		select {
		case <-conn.waiting:
		case <-time.After(3 * time.Second):
			t.Fatalf("%s did not start", step.name)
		}
		// The command now waits inside the session until release.
		read := make(chan Interruption, 1)
		go func() {
			session.State()
			session.Failure()
			session.CaptureInfo()
			read <- session.Interruption()
		}()
		select {
		case got := <-read:
			if step.name == "Pause" && got != InterruptedByAnotherApp {
				t.Errorf("while Pause waits, Interruption reads %v", got)
			}
		case <-time.After(time.Second):
			release()
			<-read
			t.Fatalf("reading the session waited for %s", step.name)
		}
		release()
		if err := <-sent; err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		for s := receive(t, statuses); s.Gen != session.Gen() || s.State != step.want; s = receive(t, statuses) {
		}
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
