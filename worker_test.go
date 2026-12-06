package ntcamera

import (
	"net"
	"testing"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

type testCapture struct{ running bool }

func (c *testCapture) Start(string, int, int) error { c.running = true; return nil }
func (c *testCapture) Release() error               { c.running = false; return nil }
func (c *testCapture) Frame(w, h int) ([]byte, int, int, error) {
	if !c.running {
		panic("Frame called while stopped")
	}
	return make([]byte, w*h*4), w, h, nil
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for worker")
		var zero T
		return zero
	}
}

func TestMediaSession(t *testing.T) {
	host, worker := net.Pipe()
	statuses := make(chan ntmediabox.Status, 16)
	frames := make(chan ntmediabox.Frame, 16)
	done := make(chan error, 1)
	cam := new(testCapture)
	go func() {
		defer worker.Close()
		done <- serve(worker, "video1", cam)
	}()
	client := ntmediabox.NewClientWithGen(host, func(s ntmediabox.Status) { statuses <- s }, func(f ntmediabox.Frame) {
		select {
		case frames <- f:
		default:
		}
	})
	defer client.Close()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	waitState := func(want ntmediabox.State) ntmediabox.Status {
		t.Helper()
		for {
			s := receive(t, statuses)
			if s.Gen != client.Gen() {
				continue
			}
			if s.State != want {
				t.Fatalf("state %v, want %v (%s)", s.State, want, s.Err)
			}
			return s
		}
	}
	check(client.Handshake(cameraKind))
	req, err := (Mode{"video1", "YUYV", 640, 480}).OpenRequest(false)
	check(err)
	check(client.OpenMedia(req))
	waitState(ntmediabox.Paused)
	check(client.Resize(4, 3))
	check(client.Play())
	waitState(ntmediabox.Playing)
	first, next := receive(t, frames), receive(t, frames)
	if first.Gen != client.Gen() || next.Seq <= first.Seq || first.Image.Rect.Dx() != 4 || first.Image.Rect.Dy() != 3 {
		t.Fatalf("unexpected frames %+v %+v", first, next)
	}
	check(client.Pause())
	waitState(ntmediabox.Paused)
	check(client.Stop())
	waitState(ntmediabox.Idle)
	wrong := req
	wrong.Name = "video0.YUYV.640x480"
	check(client.OpenMedia(wrong))
	if waitState(ntmediabox.Failed).Err == "" {
		t.Fatal("missing authorization failure")
	}
	req.Autoplay = true
	check(client.OpenMedia(req))
	waitState(ntmediabox.Playing)
	check(client.Close())
	if receive(t, done) == nil || cam.running {
		t.Fatal("worker did not release camera at EOF")
	}
}

// reusingCapture returns the same memory for every frame, filled with the
// frame's number, as the AVFoundation backend's Sampler does.
type reusingCapture struct {
	testCapture
	pix []byte
	n   byte
}

func (c *reusingCapture) Frame(w, h int) ([]byte, int, int, error) {
	if len(c.pix) != w*h*4 {
		c.pix = make([]byte, w*h*4)
	}
	c.n++
	for i := range c.pix {
		c.pix[i] = c.n
	}
	return c.pix, w, h, nil
}

// A backend may reuse a frame's memory for the next frame because Serve has
// sent a frame by the time it asks for the next one.
func TestServeSendsEachFrameBeforeAskingForTheNext(t *testing.T) {
	frames := make(chan ntmediabox.Frame, 64)
	_, statuses := pipeSessionWith(t, new(reusingCapture), Mode{"video0", "YUYV", 640, 480}, SessionOptions{}, func(f ntmediabox.Frame) {
		select {
		case frames <- f:
		default:
		}
	})
	waitFor(t, statuses, ntmediabox.Playing)
	var last byte
	for range 5 {
		f := receive(t, frames)
		v := f.Image.Pix[0]
		for _, p := range f.Image.Pix {
			if p != v {
				t.Fatalf("frame %d holds pixels of two frames: %d and %d", f.Seq, v, p)
			}
		}
		if v <= last {
			t.Fatalf("frame %d holds frame %d's pixels after frame %d's", f.Seq, v, last)
		}
		last = v
	}
}

func TestWorkerValidatesMode(t *testing.T) {
	if _, err := (Mode{Device: "video01", Format: "YUYV", Width: 640, Height: 480}).OpenRequest(false); err == nil {
		t.Error("accepted leading zero in device index")
	}
	for _, name := range []string{"../video1", "video01.YUYV.640x480", "video2.YUYV.640x480", "video1.BAD.640x480",
		"video1.YUYV.640x0", "video1.YUYV.3x2", "video1.YUYV.4098x1", "video1.YUYV.0640x480", "video1.YUYV.2x1.bad"} {
		if _, err := parseMode(ntmediabox.OpenRequest{Name: name}, "video1"); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
}

func TestAVFoundationSelector(t *testing.T) {
	mode := Mode{"camera.1/usb device", "BGRA", 640, 480}
	req, err := mode.OpenRequest(false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseMode(req, mode.Device)
	if err != nil || got != mode {
		t.Fatalf("round trip: %v, %v", got, err)
	}
	if _, err := parseMode(req, "other camera"); err == nil {
		t.Fatal("accepted a different camera")
	}
}
