package ntcamera

import (
	"image"
	"strings"
	"testing"
	"time"

	"nimbleterminal.dev/ntcamera/internal/pausecheck"
	"nimbleterminal.dev/ntmediabox"
)

// The device checks' held cycle, as Camera Check and Camera Lab's
// -check-pause run it, on the synthetic camera through a session. A frame
// is held in the frame callback, so the backend is left sending the next
// one, taken before the Pause; Pause and Play go out back to back; the
// held frame is let go once the cycle knows Play has returned. The session
// refuses the frame on its way, so the check passes with a frame missing
// between the held one and the first after Play. With the session's
// generation filter undone after Play (see unfiltered), that frame reaches
// the callback and the check fails, so the check can see what it is there
// to see.
func TestHeldPausePlayCheck(t *testing.T) {
	t.Run("with the generation filter", func(t *testing.T) { checkHeldPausePlay(t, true) })
	t.Run("with the filter undone after Play", func(t *testing.T) { checkHeldPausePlay(t, false) })
}

// unfiltered is a session whose Play is followed by setting its frame
// slot's generation back to the one before Play, under the slot's lock, so
// the filter in deliver and put lets a frame of that generation through,
// as if the filter were not there. It is the test's seam only.
type unfiltered struct{ *Session }

func (u unfiltered) Play() error {
	before := u.Gen()
	if err := u.Session.Play(); err != nil {
		return err
	}
	u.frames.mu.Lock()
	u.frames.current.Store(before)
	u.frames.mu.Unlock()
	return nil
}

func checkHeldPausePlay(t *testing.T, filter bool) {
	w := pausecheck.New()
	s, err := StartSyntheticSession(Mode{SyntheticDevice, "BGRA", 64, 48}, SessionOptions{}, nil, func(f ntmediabox.Frame) { w.Frame(f) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	var dst image.RGBA
	s.FrameInto(&dst) // keep frames for FrameInto from now
	select {
	case <-w.Started():
	case <-time.After(3 * time.Second):
		t.Fatal("no frame")
	}
	c := w.Cycle()
	time.Sleep(200 * time.Millisecond)
	var cmds pausecheck.Commands = s
	if !filter {
		cmds = unfiltered{s}
	}
	if err := c.HoldAcrossPausePlay(cmds, 150*time.Millisecond, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); !closedChan(c.AfterPlay()); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no frame after Play")
		}
		if got, err := s.FrameInto(&dst); err != nil {
			t.Fatal(err)
		} else if got {
			c.Given(&dst)
		}
	}
	for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if got, err := s.FrameInto(&dst); err != nil {
			t.Fatal(err)
		} else if got {
			c.Given(&dst)
		}
	}
	// FrameInto's copy is made before the frame callback hashes the same
	// frame, so give the callback time to finish the last one polled.
	time.Sleep(50 * time.Millisecond)
	r := c.Result()
	t.Logf("%v; %s; %s; %s", r, r.Race(), r.Pictures(), r.FrameInto())
	err = r.Err()
	if !filter {
		if err == nil || !strings.Contains(err.Error(), "another generation") {
			t.Fatalf("with the filter undone the check gave %v, want a failure for a frame of another generation", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if r.FirstSeq < r.HeldSeq+2 {
		t.Fatalf("%s: want a frame on its way across Pause and Play", r.Race())
	}
	if r.Given == 0 || r.Repeated || r.BeforePictures == 0 {
		t.Fatalf("got %+v: want pictures before the Pause, none repeated, and FrameInto's after Play", r)
	}
}

func closedChan(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
