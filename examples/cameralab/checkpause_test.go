//go:build !js

package main

import (
	"image"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nimbleterminal.dev/ntcamera"
	"nimbleterminal.dev/ntmediabox"
)

// syntheticPause is -check-pause's run on the synthetic camera, with
// short waits. wrap, if not nil, stands between the session and the
// check's callbacks.
func syntheticPause(out *strings.Builder, wrap func(s *atomic.Pointer[ntcamera.Session], onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (func(ntmediabox.Status), func(ntmediabox.Frame))) pauseCheck {
	return pauseCheck{
		start: func(onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntcamera.Session, error) {
			var session atomic.Pointer[ntcamera.Session]
			if wrap != nil {
				onStatus, onFrame = wrap(&session, onStatus, onFrame)
			}
			s, err := ntcamera.StartSyntheticSession(ntcamera.Mode{Device: ntcamera.SyntheticDevice, Format: "BGRA", Width: 64, Height: 48}, ntcamera.SessionOptions{}, onStatus, onFrame)
			session.Store(s)
			return s, err
		},
		first: 5 * time.Second, keep: 150 * time.Millisecond, paused: 100 * time.Millisecond, settle: 100 * time.Millisecond,
		limit: time.Second, after: 200 * time.Millisecond,
		out: out,
	}
}

func TestCheckPausePasses(t *testing.T) {
	var out strings.Builder
	if err := syntheticPause(&out, nil).run(); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	got := out.String()
	t.Log("\n" + got)
	for _, want := range []string{
		"First frame", "State read Paused", "State read Loading", "first frame after Play", "0 of another generation",
		"byte-identical to one of the", "Holding a frame across Pause and Play", "Held: held frame", "in flight across Pause and Play", "PASS",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the output does not say %q:\n%s", want, got)
		}
	}
	if lines := strings.Split(strings.TrimSpace(got), "\n"); !strings.HasPrefix(lines[len(lines)-1], "PASS") {
		t.Errorf("the last line is not the pass:\n%s", got)
	}
}

// A session that handed the callback frames of the old generation after
// Play fails the check. The session refuses them, so the wrapper hands the
// check a copy of each new frame labelled with the generation before.
func TestCheckPauseFailsAFrameOfTheOldGeneration(t *testing.T) {
	var out strings.Builder
	err := syntheticPause(&out, func(_ *atomic.Pointer[ntcamera.Session], onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (func(ntmediabox.Status), func(ntmediabox.Frame)) {
		var first atomic.Uint64
		return onStatus, func(f ntmediabox.Frame) {
			if g := first.Load(); g == 0 {
				first.Store(f.Gen)
			} else if f.Gen != g {
				old := f
				old.Gen = g
				onFrame(old)
			}
			onFrame(f)
		}
	}).run()
	t.Log(err)
	if err == nil || !strings.Contains(err.Error(), "another generation") {
		t.Fatalf("got %v, want a failure for a frame of another generation\n%s", err, out.String())
	}
	if strings.Contains(err.Error(), "\n") {
		t.Errorf("%q is more than one line", err)
	}
	if strings.Contains(out.String(), "PASS") {
		t.Errorf("a failed check says PASS:\n%s", out.String())
	}
}

// A camera that gives no frame after Play fails the check once the limit
// has passed. The synthetic camera, interrupted while paused, plays
// interrupted, with no frames.
func TestCheckPauseFailsNoFrameAfterPlay(t *testing.T) {
	var out strings.Builder
	err := syntheticPause(&out, func(s *atomic.Pointer[ntcamera.Session], onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (func(ntmediabox.Status), func(ntmediabox.Frame)) {
		return func(st ntmediabox.Status) {
			if session := s.Load(); session != nil && st.State == ntmediabox.Paused {
				session.Synthetic().Interrupt(ntcamera.InterruptedOther)
			}
			onStatus(st)
		}, onFrame
	}).run()
	t.Log(err)
	if err == nil || !strings.Contains(err.Error(), "no frame") {
		t.Fatalf("got %v, want a failure for no frame\n%s", err, out.String())
	}
}

// A frame after Play whose picture is one from before the Pause fails the
// check, whatever its generation. The session never delivers one, so the
// wrapper hands the check, at the first frame of each new generation, a
// frame of that generation with the last picture of the one before.
func TestCheckPauseFailsAPictureFromBeforeThePause(t *testing.T) {
	var out strings.Builder
	err := syntheticPause(&out, func(_ *atomic.Pointer[ntcamera.Session], onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (func(ntmediabox.Status), func(ntmediabox.Frame)) {
		var gen uint64
		var last *image.RGBA
		return onStatus, func(f ntmediabox.Frame) {
			if last != nil && f.Gen != gen {
				onFrame(ntmediabox.Frame{Gen: f.Gen, Seq: f.Seq, Image: last})
			}
			gen = f.Gen
			last = image.NewRGBA(f.Image.Rect)
			copy(last.Pix, f.Image.Pix)
			onFrame(f)
		}
	}).run()
	t.Log(err)
	if err == nil || !strings.Contains(err.Error(), "byte-identical") {
		t.Fatalf("got %v, want a failure for a picture from before the Pause\n%s", err, out.String())
	}
}
