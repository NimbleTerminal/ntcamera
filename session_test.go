package ntcamera

import (
	"errors"
	"image"
	"net"
	"testing"

	"nimbleterminal.dev/ntmediabox"
)

type scriptedCamera struct {
	testCapture
	pending  bool
	frameErr error
}

func (c *scriptedCamera) Start(format string, w, h int) error {
	if c.pending {
		return errPermissionPending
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
	host, worker := net.Pipe()
	done := make(chan struct{})
	go func() { defer close(done); defer worker.Close(); _ = serve(worker, mode.Device, cam) }()
	statuses := make(chan ntmediabox.Status, 64)
	session := newSession(mode)
	session.client = ntmediabox.NewClientWithGen(host, session.observe(func(s ntmediabox.Status) { statuses <- s }), func(ntmediabox.Frame) {})
	t.Cleanup(func() { session.Close(); <-done })
	req, err := mode.OpenRequest(true)
	if err != nil {
		t.Fatal(err)
	}
	if err := initializeClient(session.client, image.Pt(4, 3), req); err != nil {
		t.Fatal(err)
	}
	return session, statuses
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
