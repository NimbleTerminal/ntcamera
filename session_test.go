package ntcamera

import (
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"testing"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

type scriptedCamera struct {
	testCapture
	pending  bool
	startErr error
	frameErr error
}

func (c *scriptedCamera) Start(format string, w, h int) error {
	if c.pending {
		return errPermissionPending
	}
	if c.startErr != nil {
		return c.startErr
	}
	if w == 800 {
		return errors.New("driver rejected size")
	}
	return c.testCapture.Start(format, w, h)
}
func (c *scriptedCamera) Frame(w, h int) ([]byte, int, int, error) {
	if c.frameErr != nil {
		return nil, 0, 0, c.frameErr
	}
	return c.testCapture.Frame(w, h)
}

func TestSessionReconfigureAndFirstFrame(t *testing.T) {
	host, worker := net.Pipe()
	done := make(chan struct{})
	go func() { defer close(done); defer worker.Close(); _ = serve(worker, "video0", new(scriptedCamera)) }()
	status := make(chan ntmediabox.Status, 16)
	frames := make(chan ntmediabox.Frame, 4)
	c := ntmediabox.NewClientWithGen(host, func(s ntmediabox.Status) { status <- s }, func(f ntmediabox.Frame) {
		select {
		case frames <- f:
		default:
		}
	})
	session := Session{client: c, device: "video0"}
	defer func() { session.Close(); <-done }()
	req, _ := (Mode{"video0", "YUYV", 640, 480}).OpenRequest(true)
	if err := initializeClient(c, image.Pt(4, 3), req); err != nil {
		t.Fatal(err)
	}
	checkFrame := func() {
		t.Helper()
		for {
			f := receive(t, frames)
			if f.Gen != session.Gen() {
				continue
			}
			if f.Image.Bounds().Size() != image.Pt(4, 3) {
				t.Fatal("unexpected preview size", f.Image.Bounds())
			}
			return
		}
	}
	checkFrame()
	gen := session.Gen()
	for _, f := range []string{"BGRA", "RGB", ""} {
		if err := session.Reconfigure(f, 640, 480); err == nil {
			t.Fatal("accepted", f)
		}
	}
	if err := session.Reconfigure("YUYV", 3, 3); err == nil || session.Gen() != gen {
		t.Fatal("invalid request changed generation")
	}
	checkFrame()
	if err := session.Reconfigure("UYVY", 800, 600); err != nil {
		t.Fatal(err)
	}
	for {
		s := receive(t, status)
		if s.Gen == session.Gen() {
			if s.State != ntmediabox.Failed || s.Err == "" {
				t.Fatal(s)
			}
			break
		}
	}
	if err := session.Reconfigure("UYVY", 320, 240); err != nil {
		t.Fatal(err)
	}
	checkFrame()
}
func TestPendingConsent(t *testing.T) {
	for _, action := range []string{"pause", "stop", "close"} {
		t.Run(action, func(t *testing.T) {
			c := &scriptedCamera{pending: true}
			d := &decoder{device: "default", camera: c}
			req, _ := (Mode{"default", "BGRA", 640, 480}).OpenRequest(true)
			if err := d.Load(req); err != nil {
				t.Fatal(err)
			}
			if s, e := d.Status(); e != nil || s.State != ntmediabox.Loading {
				t.Fatal(s, e)
			}
			switch action {
			case "pause":
				_ = d.Pause()
			case "stop":
				_ = d.Unload()
			case "close":
				_ = d.Close()
			}
			c.pending = false
			s, e := d.Status()
			if e != nil || s.State == ntmediabox.Playing || c.running {
				t.Fatal("late permission started capture", s, e)
			}
			if err := d.Load(req); err != nil || !c.running {
				t.Fatal("could not reopen", err)
			}
		})
	}
	c := &scriptedCamera{pending: true}
	d := &decoder{camera: c, state: ntmediabox.Paused}
	if err := d.Play(); err != nil {
		t.Fatal(err)
	}
	c.pending = false
	if s, e := d.Status(); e != nil || s.State != ntmediabox.Playing || !c.running {
		t.Fatal(s, e)
	}
	c.frameErr = errors.New("device removed")
	if _, _, _, err := d.Frame(4, 3); !errors.Is(err, c.frameErr) || c.running || d.state != ntmediabox.Failed {
		t.Fatal("dequeue failure did not release camera", err)
	}
}

func TestInvalidPreviewBounds(t *testing.T) {
	for _, box := range []image.Point{{0, 1}, {-1, 12}, {1, 4097}} {
		_, err := StartSession(WorkerConfig{}, Mode{"video0", "YUYV", 640, 480}, box, nil, nil)
		if err == nil || err.Error() != "ntcamera: invalid output dimensions" {
			t.Fatal(box, err)
		}
	}
}

// pipeSession runs a worker for cam on an in-memory connection and opens
// mode on it, as StartSession does after launching the helper.
func pipeSession(t *testing.T, cam capture, mode Mode) (*Session, <-chan ntmediabox.Status) {
	t.Helper()
	return pipeSessionWith(t, cam, mode, SessionOptions{}, func(ntmediabox.Frame) {})
}

// pipeSessionWith is pipeSession with options and a frame callback, started
// as StartSessionWithOptions starts a session. The output box is 4×3 unless
// opts says otherwise.
func pipeSessionWith(t *testing.T, cam capture, mode Mode, opts SessionOptions, onFrame func(ntmediabox.Frame)) (*Session, <-chan ntmediabox.Status) {
	t.Helper()
	if opts.Output == (image.Point{}) {
		opts.Output = image.Pt(4, 3)
	}
	statuses := make(chan ntmediabox.Status, 64)
	session, err := startSession(pipeHelper(cam), WorkerConfig{}, mode, opts, func(s ntmediabox.Status) { statuses <- s }, onFrame)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session, statuses
}

// pipeHelper serves cam in the test's process on an in-memory connection,
// as the iOS backend serves AVFoundation on a socket pair. Close returns
// once the backend has finished.
func pipeHelper(cam capture) helperFunc {
	return func(_ WorkerConfig, mode Mode, opts captureOptions, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
		return startInProcess(mode.Device, cam, opts, onStatus, onFrame), nil
	}
}

// settled returns the first state the worker reports for the session's
// latest request.
func settled(t *testing.T, session *Session, statuses <-chan ntmediabox.Status) ntmediabox.Status {
	t.Helper()
	for {
		if s := receive(t, statuses); s.Gen == session.Gen() {
			return s
		}
	}
}

func waitFor(t *testing.T, statuses <-chan ntmediabox.Status, want ntmediabox.State) {
	t.Helper()
	for receive(t, statuses).State != want {
	}
}

func TestReconfigureKeepsAPausedOrStoppedSessionOff(t *testing.T) {
	session, statuses := pipeSession(t, new(testCapture), Mode{"video0", "YUYV", 640, 480})
	if s := settled(t, session, statuses); s.State != ntmediabox.Playing {
		t.Fatal("session did not start", s)
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(session.Reconfigure("UYVY", 320, 240))
	if s := settled(t, session, statuses); s.State != ntmediabox.Playing {
		t.Fatal("a live session stopped on reconfigure", s)
	}
	for _, turnOff := range []func() error{session.Pause, session.Stop} {
		check(turnOff())
		check(session.Reconfigure("YUYV", 640, 480))
		if s := settled(t, session, statuses); s.State != ntmediabox.Paused {
			t.Fatal("reconfigure turned the camera on", s)
		}
		check(session.Play())
		waitFor(t, statuses, ntmediabox.Playing)
	}
}

// Play on a session that failed while playing, with no Pause, sends a
// play, which the backend leaves alone: the session stays Failed with the
// failure that stopped it, so Failure still says why and still matches
// ErrDeviceUnavailable, rather than the backend's refusal to play.
func TestPlayKeepsAFailure(t *testing.T) {
	d := &decoder{camera: new(testCapture), state: ntmediabox.Failed}
	if err := d.Play(); err != nil || d.state != ntmediabox.Failed {
		t.Fatalf("Play on a failed decoder: %v, state %v", err, d.state)
	}
	s, _, statuses := syntheticFrames(t, SessionOptions{})
	waitFor(t, statuses, ntmediabox.Playing)
	s.Synthetic().Fail(fmt.Errorf("%w: unplugged", ErrDeviceUnavailable))
	waitFor(t, statuses, ntmediabox.Failed)
	const want = "ntcamera: camera unavailable: unplugged"
	if err := s.Play(); err != nil {
		t.Fatal(err)
	}
	// A refusal would replace the failure within a tick or two.
	time.Sleep(200 * time.Millisecond)
	if err := s.Failure(); err == nil || err.Error() != want || !errors.Is(err, ErrDeviceUnavailable) || s.State() != ntmediabox.Failed {
		t.Fatalf("after Play: state %v, failure %v; want Failed with %q", s.State(), err, want)
	}
}

// Play starts a new generation when it turns the camera on again: after
// Pause, and after Stop and a Reconfigure. It keeps the generation on a
// playing session, and after Stop with no Reconfigure, where the backend
// has no mode to start and reports Failed as before. Starting afresh after
// Pause also starts a camera that failed before the Pause.
func TestPlayStartsAGenerationWhenItTurnsTheCameraOn(t *testing.T) {
	s, frames, statuses := syntheticFrames(t, SessionOptions{})
	waitFor(t, statuses, ntmediabox.Playing)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	gen := s.Gen()
	check(s.Play())
	if s.Gen() != gen {
		t.Fatal("Play on a playing session started a generation")
	}
	check(s.Pause())
	if s.Gen() != gen {
		t.Fatal("Pause started a generation")
	}
	waitFor(t, statuses, ntmediabox.Paused)
	check(s.Play())
	if s.Gen() != gen+1 {
		t.Fatalf("Play after Pause: generation %d, want %d", s.Gen(), gen+1)
	}
	if got := s.State(); got != ntmediabox.Loading && got != ntmediabox.Playing {
		t.Fatalf("right after Play the session reads %v", got)
	}
	if st := settled(t, s, statuses); st.State != ntmediabox.Playing {
		t.Fatalf("Play after Pause: %+v", st)
	}
	for f := receive(t, frames); f.Gen != s.Gen(); f = receive(t, frames) {
	}
	// After Stop and Reconfigure, Play starts the mode afresh.
	check(s.Stop())
	settled(t, s, statuses)
	check(s.Reconfigure("BGRA", 64, 48))
	if st := settled(t, s, statuses); st.State != ntmediabox.Paused {
		t.Fatalf("Reconfigure after Stop: %+v", st)
	}
	gen = s.Gen()
	check(s.Play())
	if s.Gen() != gen+1 {
		t.Fatalf("Play after Stop and Reconfigure: generation %d, want %d", s.Gen(), gen+1)
	}
	if st := settled(t, s, statuses); st.State != ntmediabox.Playing {
		t.Fatalf("Play after Stop and Reconfigure: %+v", st)
	}
	// After Stop with no mode loaded, Play is a play, as before, and the
	// backend has nothing to start.
	check(s.Stop())
	gen = s.Gen()
	settled(t, s, statuses)
	check(s.Play())
	if s.Gen() != gen {
		t.Fatal("Play after Stop with no Reconfigure started a generation")
	}
	waitFor(t, statuses, ntmediabox.Failed)
	check(s.Reconfigure("BGRA", 64, 48)) // the program last asked to play
	if st := settled(t, s, statuses); st.State != ntmediabox.Playing {
		t.Fatalf("Reconfigure after Stop and Play: %+v", st)
	}
	// A camera that failed, then was paused, starts again on Play.
	s.Synthetic().Fail(nil)
	waitFor(t, statuses, ntmediabox.Failed)
	check(s.Pause())
	check(s.Play())
	if st := settled(t, s, statuses); st.State != ntmediabox.Playing {
		t.Fatalf("Play after a failure and Pause: %+v", st)
	}
}

func TestSessionStateIsLoadingUntilTheWorkerReports(t *testing.T) {
	host, worker := net.Pipe()
	go io.Copy(io.Discard, worker)
	defer worker.Close()
	session := newSession(Mode{"video0", "YUYV", 640, 480})
	session.client = ntmediabox.NewClientWithGen(host, session.observe(nil), func(ntmediabox.Frame) {})
	defer session.Close()
	req, _ := (Mode{"video0", "YUYV", 640, 480}).OpenRequest(true)
	if err := initializeClient(session.client, image.Pt(4, 3), req); err != nil {
		t.Fatal(err)
	}
	if got := session.State(); got != ntmediabox.Loading || session.Failure() != nil {
		t.Fatalf("state %v, failure %v before any report", got, session.Failure())
	}
}

func TestSessionStateFollowsTheWorker(t *testing.T) {
	session, statuses := pipeSession(t, new(scriptedCamera), Mode{"video0", "YUYV", 640, 480})
	expect := func(want ntmediabox.State) {
		t.Helper()
		if s := settled(t, session, statuses); s.State != want || session.State() != want {
			t.Fatalf("worker reported %v, session says %v, want %v", s.State, session.State(), want)
		}
	}
	expect(ntmediabox.Playing)
	if err := session.Pause(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Paused)
	if got := session.State(); got != ntmediabox.Paused {
		t.Fatalf("state %v after pause", got)
	}
	if err := session.Play(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Playing)
	if err := session.Reconfigure("UYVY", 800, 600); err != nil { // the scripted driver rejects 800 wide
		t.Fatal(err)
	}
	// Until the worker answers the new request the camera may still be live.
	if got := session.State(); got != ntmediabox.Loading && got != ntmediabox.Failed {
		t.Fatalf("state %v right after a new request", got)
	}
	expect(ntmediabox.Failed)
	if err := session.Failure(); err == nil || err.Error() != "driver rejected size" {
		t.Fatalf("failure %v", err)
	}
	session.Close()
	if got := session.State(); got != ntmediabox.Idle || session.Failure() != nil {
		t.Fatalf("state %v, failure %v after Close", got, session.Failure())
	}
}

func TestSessionFailsWhenTheWorkerDies(t *testing.T) {
	host, worker := net.Pipe()
	session := newSession(Mode{"video0", "YUYV", 640, 480})
	session.client = ntmediabox.NewClientWithGen(host, session.observe(nil), func(ntmediabox.Frame) {})
	worker.Close()
	<-session.Dead()
	if got := session.State(); got != ntmediabox.Failed || session.Failure() == nil {
		t.Fatalf("state %v, failure %v after the worker died", got, session.Failure())
	}
}

func TestWorkerFailuresReachTheHostAsTypedErrors(t *testing.T) {
	for _, reason := range []error{ErrPermissionDenied, ErrPermissionTimeout, ErrDeviceUnavailable} {
		cam := &scriptedCamera{startErr: fmt.Errorf("%w: detail from the worker", reason)}
		session, statuses := pipeSession(t, cam, Mode{"default", "BGRA", 640, 480})
		s := settled(t, session, statuses)
		if err := StatusError(s); s.State != ntmediabox.Failed || !errors.Is(err, reason) || err.Error() != s.Err {
			t.Fatalf("%v: status %+v gave %v", reason, s, err)
		}
		if err := session.Failure(); !errors.Is(err, reason) {
			t.Fatalf("%v: session failure %v", reason, err)
		}
		for _, other := range []error{ErrPermissionDenied, ErrPermissionTimeout, ErrDeviceUnavailable} {
			if other != reason && errors.Is(StatusError(s), other) {
				t.Fatalf("%v also matched %v", reason, other)
			}
		}
	}
}

func TestStatusErrorOnlyReportsFailures(t *testing.T) {
	if err := StatusError(ntmediabox.Status{State: ntmediabox.Playing, Err: "ignored"}); err != nil {
		t.Fatal(err)
	}
	err := StatusError(ntmediabox.Status{State: ntmediabox.Failed, Err: "driver rejected size"})
	if err == nil || err.Error() != "driver rejected size" || errors.Is(err, ErrPermissionDenied) || errors.Is(err, ErrDeviceUnavailable) {
		t.Fatal(err)
	}
	if err := StatusError(ntmediabox.Status{State: ntmediabox.Failed}); err == nil || err.Error() == "" {
		t.Fatal("a failure with no message needs an error")
	}
}
