package ntcamera

import (
	"image"
	"image/color"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

func TestSyntheticSession(t *testing.T) { checkSyntheticSession(t) }

// checkSyntheticSession runs a program's session path on the synthetic
// camera: start, status, frames, pause, play, a new mode, stop and close.
// It runs on any host and, as TestIOSSyntheticSession, in the Simulator.
func checkSyntheticSession(t *testing.T) {
	t.Helper()
	statuses := make(chan ntmediabox.Status, 64)
	frames := make(chan ntmediabox.Frame, 4)
	s, err := StartSyntheticSession(Mode{SyntheticDevice, "BGRA", 640, 480}, SessionOptions{}, func(st ntmediabox.Status) {
		select {
		case statuses <- st:
		default:
		}
	}, func(f ntmediabox.Frame) {
		select {
		case frames <- f:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitFor(t, statuses, ntmediabox.Playing)
	if s.State() != ntmediabox.Playing || s.Failure() != nil {
		t.Fatalf("state %v, failure %v", s.State(), s.Failure())
	}
	next := func(size image.Point) *image.RGBA {
		t.Helper()
		for {
			f := receive(t, frames)
			if f.Gen != s.Gen() {
				continue
			}
			if f.Image.Bounds().Size() != size {
				t.Fatalf("frame %v, want %v", f.Image.Bounds().Size(), size)
			}
			return f.Image
		}
	}
	first, second := next(image.Pt(640, 480)), next(image.Pt(640, 480))
	checkTestPattern(t, first, false)
	if a, b := syntheticCount(first), syntheticCount(second); b <= a {
		t.Fatalf("frame counter %d then %d", a, b)
	}
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Paused)
	for len(frames) > 0 {
		<-frames
	}
	select {
	case <-frames:
		t.Fatal("a frame after Paused")
	case <-time.After(200 * time.Millisecond):
	}
	if s.State() != ntmediabox.Paused {
		t.Fatalf("state %v after Pause", s.State())
	}
	if err := s.Play(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Playing)
	next(image.Pt(640, 480))
	if err := s.Reconfigure("BGRA", 320, 240); err != nil {
		t.Fatal(err)
	}
	checkTestPattern(t, next(image.Pt(320, 240)), false)
	if err := s.Reconfigure("YUYV", 320, 240); err == nil {
		t.Fatal("a YUYV mode on the synthetic camera")
	}
	if err := s.Stop(); err != nil {
		t.Fatal(err)
	}
	for st := receive(t, statuses); st.Gen != s.Gen() || st.State != ntmediabox.Idle; st = receive(t, statuses) {
	}
	if s.State() != ntmediabox.Idle {
		t.Fatalf("state %v after Stop", s.State())
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s.State() != ntmediabox.Idle || s.Failure() != nil {
		t.Fatalf("state %v, failure %v after Close", s.State(), s.Failure())
	}
}

// Only a program that names the synthetic camera gets it.
func TestSyntheticSessionIsOptIn(t *testing.T) {
	for _, mode := range []Mode{
		{"default", "BGRA", 640, 480},
		{"video0", "YUYV", 640, 480},
		{SyntheticDevice, "YUYV", 640, 480},
		{SyntheticDevice, "BGRA", 0, 480},
		{SyntheticDevice, "BGRA", 640, ntmediabox.MaxFrameSide + 1},
	} {
		if s, err := StartSyntheticSession(mode, SessionOptions{}, nil, nil); err == nil {
			s.Close()
			t.Errorf("StartSyntheticSession accepted %+v", mode)
		}
	}
	if _, err := StartSyntheticSession(Mode{SyntheticDevice, "BGRA", 64, 48}, SessionOptions{MaxFrameRate: -1}, nil, nil); err == nil {
		t.Error("accepted a negative frame rate")
	}
	// StartSession must treat the name exactly as it treats a camera ID that
	// is not there, and never start the synthetic camera. What that answer
	// is depends on the platform. On a host without a native backend, such
	// as macOS built without its worker tag, every StartSession is
	// ErrUnsupported, so here this shows only that the name gets that same
	// answer. On Linux a BGRA mode is refused, and with the macOS worker tag
	// the missing worker is reported, the same for both IDs. On iOS both
	// start sessions that fail with ErrDeviceUnavailable, which
	// TestIOSSyntheticSession checks inside Camera Check.
	if runtime.GOOS != "ios" {
		var frames atomic.Int32
		named := Mode{SyntheticDevice, "BGRA", 64, 48}
		unknown := Mode{"ntcamera-no-such-camera", "BGRA", 64, 48}
		count := func(ntmediabox.Frame) { frames.Add(1) }
		s, err := StartSession(WorkerConfig{}, named, image.Point{}, nil, count)
		if s != nil {
			time.Sleep(100 * time.Millisecond)
			s.Close()
		}
		_, want := StartSession(WorkerConfig{}, unknown, image.Point{}, nil, count)
		if err == nil || want == nil || err.Error() != want.Error() || frames.Load() != 0 {
			t.Errorf("StartSession on the synthetic camera's name: %v, %d frames; on an unknown ID: %v", err, frames.Load(), want)
		}
	}
	// ListDevices lists no synthetic camera. Where it is unsupported, as on
	// a host without a native backend, the list is empty and this shows
	// nothing; Camera Check lists the cameras on iOS.
	devices, _ := ListDevices()
	for _, d := range devices {
		if d.ID == SyntheticDevice {
			t.Error("ListDevices listed the synthetic camera")
		}
	}
}

func TestSyntheticSessionMirrors(t *testing.T) {
	frames := make(chan ntmediabox.Frame, 4)
	s, err := StartSyntheticSession(Mode{SyntheticDevice, "BGRA", 160, 120}, SessionOptions{Mirror: true}, nil, func(f ntmediabox.Frame) {
		select {
		case frames <- f:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	checkTestPattern(t, receive(t, frames).Image, true)
}

// The pattern is drawn whole at every size, however small.
func TestTestPatternAtEverySize(t *testing.T) {
	for w := 1; w <= 24; w++ {
		for h := 1; h <= 24; h++ {
			cam := new(syntheticCamera)
			if err := cam.Start("BGRA", w, h); err != nil {
				t.Fatal(err)
			}
			for _, box := range []image.Point{{w, h}, {1, 1}, {2 * w, h}} {
				pix, fw, fh, err := cam.Frame(box.X, box.Y)
				if err != nil || fw < 1 || fh < 1 || fw > box.X || fh > box.Y || len(pix) != fw*fh*4 {
					t.Fatalf("%dx%d into %v: %dx%d (%d bytes), %v", w, h, box, fw, fh, len(pix), err)
				}
			}
			cam.Release()
		}
	}
	if err := new(syntheticCamera).Start("YUYV", 4, 4); err == nil {
		t.Fatal("a YUYV synthetic mode")
	}
}

// checkTestPattern checks a synthetic frame shows its test pattern: white
// at the left of the color bars and blue at the right, or the other way
// round when mirrored, and the word drawn in white below them. It looks for
// the word only in the rows the word takes, the upper three fifths of the
// band under the bars, where the frame counter's white cells never are, and
// needs both white letters and the dark band between them.
func checkTestPattern(t *testing.T, img *image.RGBA, mirrored bool) {
	t.Helper()
	b := img.Bounds()
	y := b.Dy() / 4
	left, right := img.RGBAAt(b.Dx()/28, y), img.RGBAAt(b.Dx()-1-b.Dx()/28, y)
	white, blue := color.RGBA{191, 191, 191, 255}, color.RGBA{0, 0, 191, 255}
	if mirrored {
		white, blue = blue, white
	}
	if left != white || right != blue {
		t.Fatalf("color bars: left %v, right %v; want %v and %v", left, right, white, blue)
	}
	bars := max(1, b.Dy()*3/4)
	ink, band := 0, 0
	for y := bars; y < bars+(b.Dy()-bars)*3/5; y++ {
		for x := range b.Dx() {
			switch img.RGBAAt(x, y) {
			case color.RGBA{255, 255, 255, 255}:
				ink++
			case color.RGBA{16, 16, 16, 255}:
				band++
			}
		}
	}
	if ink == 0 || band == 0 {
		t.Fatalf("no lettering under the color bars: %d white and %d dark pixels where the word goes", ink, band)
	}
}

// syntheticCount reads the frame counter from the bottom strip of an
// unmirrored synthetic frame at least 16 pixels wide.
func syntheticCount(img *image.RGBA) uint64 {
	b := img.Bounds()
	var n uint64
	for i := range counterBits {
		n <<= 1
		if img.RGBAAt((2*i+1)*b.Dx()/(2*counterBits), b.Dy()-1).R == 255 {
			n |= 1
		}
	}
	return n
}
