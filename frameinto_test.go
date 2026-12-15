package ntcamera

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

// stepCamera gives a frame only when the test lets one through: each value
// sent on steps is one frame, every byte of it that value. While armed,
// its next frame waits inside Frame until the test lets it go, as
// gatedCamera's does.
type stepCamera struct {
	testCapture
	steps  chan byte
	armed  atomic.Bool
	inside chan struct{}
	gate   chan struct{}
}

func newStepCamera() *stepCamera {
	return &stepCamera{steps: make(chan byte, 8), inside: make(chan struct{}, 1), gate: make(chan struct{})}
}

func (c *stepCamera) Frame(w, h int) ([]byte, int, int, error) {
	select {
	case v := <-c.steps:
		if c.armed.CompareAndSwap(true, false) {
			c.inside <- struct{}{}
			<-c.gate
		}
		pix := make([]byte, w*h*4)
		for i := range pix {
			pix[i] = v
		}
		return pix, w, h, nil
	default:
		return nil, 0, 0, nil
	}
}

// frameInto calls FrameInto until it copies a frame, and fails the test on
// an error or after three seconds.
func frameInto(t *testing.T, s *Session, dst *image.RGBA) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		ok, err := s.FrameInto(dst)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no frame from FrameInto")
		}
	}
}

// filled checks that every byte of a picture is v.
func filled(t *testing.T, img *image.RGBA, v byte) {
	t.Helper()
	for i, p := range img.Pix {
		if p != v {
			t.Fatalf("byte %d is %d, want %d", i, p, v)
		}
	}
}

// arrive waits for the frame filled with v to reach the frame callback.
func arrive(t *testing.T, arrived <-chan ntmediabox.Frame, v byte) {
	t.Helper()
	for f := receive(t, arrived); f.Image.Pix[0] != v; f = receive(t, arrived) {
	}
}

// noFrameInto checks that FrameInto has nothing, without error, and leaves
// the picture alone.
func noFrameInto(t *testing.T, s *Session, dst *image.RGBA, when string) {
	t.Helper()
	before := *dst
	if ok, err := s.FrameInto(dst); ok || err != nil {
		t.Fatalf("%s: %v, %v", when, ok, err)
	}
	if dst.Rect != before.Rect || dst.Stride != before.Stride || len(dst.Pix) != len(before.Pix) || (len(dst.Pix) > 0 && &dst.Pix[0] != &before.Pix[0]) {
		t.Fatalf("%s: the picture changed", when)
	}
}

// FrameInto copies the newest frame into the caller's picture, as the
// browser's does: true for a frame newer than the last it returned,
// reusing the picture's memory while the frame fits and following the
// frame's size, and false with the picture left alone otherwise.
func TestFrameIntoReusesTheCallersPicture(t *testing.T) {
	cam := newStepCamera()
	arrived := make(chan ntmediabox.Frame, 8)
	s, statuses := pipeSessionWith(t, cam, Mode{"video0", "YUYV", 640, 480}, SessionOptions{Output: image.Pt(4, 2)}, func(f ntmediabox.Frame) { arrived <- f })
	waitFor(t, statuses, ntmediabox.Playing)
	if ok, err := s.FrameInto(nil); ok || err == nil {
		t.Fatalf("a nil picture: %v, %v", ok, err)
	}
	// The session keeps frames for FrameInto from its first call on: a
	// frame that came before has not been kept.
	cam.steps <- 1
	arrive(t, arrived, 1)
	var dst image.RGBA
	noFrameInto(t, s, &dst, "a frame from before the first call")
	cam.steps <- 2
	frameInto(t, s, &dst)
	if dst.Rect != image.Rect(0, 0, 4, 2) || dst.Stride != 16 || len(dst.Pix) != 32 {
		t.Fatalf("first frame: %v stride %d, %d bytes", dst.Rect, dst.Stride, len(dst.Pix))
	}
	filled(t, &dst, 2)
	memory := &dst.Pix[0]
	arrive(t, arrived, 2)
	noFrameInto(t, s, &dst, "the same frame twice")
	cam.steps <- 3
	frameInto(t, s, &dst)
	if &dst.Pix[0] != memory {
		t.Fatal("a frame of the same size took new memory")
	}
	filled(t, &dst, 3)
	// The frame turns: 2×4 still fits the memory.
	if err := s.Resize(2, 4); err != nil {
		t.Fatal(err)
	}
	cam.steps <- 4
	frameInto(t, s, &dst)
	if dst.Rect != image.Rect(0, 0, 2, 4) || dst.Stride != 8 || len(dst.Pix) != 32 || &dst.Pix[0] != memory {
		t.Fatalf("a turned frame: %v stride %d, %d bytes, same memory %v", dst.Rect, dst.Stride, len(dst.Pix), &dst.Pix[0] == memory)
	}
	// A smaller frame shortens the picture; a larger one after it takes
	// new memory.
	if err := s.Resize(2, 2); err != nil {
		t.Fatal(err)
	}
	cam.steps <- 5
	frameInto(t, s, &dst)
	if dst.Rect != image.Rect(0, 0, 2, 2) || len(dst.Pix) != 16 || &dst.Pix[0] != memory {
		t.Fatalf("a smaller frame: %v, %d bytes", dst.Rect, len(dst.Pix))
	}
	if err := s.Resize(4, 2); err != nil {
		t.Fatal(err)
	}
	cam.steps <- 6
	frameInto(t, s, &dst)
	if dst.Rect != image.Rect(0, 0, 4, 2) || len(dst.Pix) != 32 || &dst.Pix[0] == memory {
		t.Fatalf("a larger frame after a smaller: %v, %d bytes, same memory %v", dst.Rect, len(dst.Pix), &dst.Pix[0] == memory)
	}
	filled(t, &dst, 6)
	// A nil picture leaves the frame for the next call.
	cam.steps <- 7
	arrive(t, arrived, 7)
	if ok, err := s.FrameInto(nil); ok || err == nil {
		t.Fatalf("a nil picture: %v, %v", ok, err)
	}
	frameInto(t, s, &dst)
	filled(t, &dst, 7)
	s.Close()
	if ok, err := s.FrameInto(&dst); ok || !errors.Is(err, io.EOF) {
		t.Fatalf("closed: %v, %v", ok, err)
	}
}

// FrameInto writes only into pixels the picture owns, as the browser's
// does: never into a SubImage's parent, nor past a slice's length.
func TestFrameIntoNeverWritesOutsideThePicture(t *testing.T) {
	cam := newStepCamera()
	s, statuses := pipeSessionWith(t, cam, Mode{"video0", "YUYV", 640, 480}, SessionOptions{Output: image.Pt(4, 2)}, nil)
	waitFor(t, statuses, ntmediabox.Playing)
	untouched := func(name string, pix []byte, want byte) {
		t.Helper()
		for i, p := range pix {
			if p != want {
				t.Fatalf("%s: byte %d changed to %d", name, i, p)
			}
		}
	}
	s.FrameInto(new(image.RGBA)) // from here the session keeps frames
	parent := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := range parent.Pix {
		parent.Pix[i] = 7
	}
	sub := parent.SubImage(image.Rect(2, 2, 6, 6)).(*image.RGBA)
	cam.steps <- 1
	frameInto(t, s, sub)
	if sub.Rect != image.Rect(0, 0, 4, 2) || len(sub.Pix) != 32 {
		t.Fatalf("into a SubImage: %v, %d bytes", sub.Rect, len(sub.Pix))
	}
	untouched("the SubImage's parent", parent.Pix, 7)
	band := parent.SubImage(image.Rect(0, 0, 8, 2)).(*image.RGBA)
	cam.steps <- 2
	frameInto(t, s, band)
	untouched("the band's parent", parent.Pix, 7)
	// A band of whole rows at the bottom of its parent: packed in stride,
	// with exactly its own rows in its length, but bounds that do not
	// start at the origin.
	bottom := parent.SubImage(image.Rect(0, 6, 8, 8)).(*image.RGBA)
	cam.steps <- 5
	frameInto(t, s, bottom)
	if bottom.Rect != image.Rect(0, 0, 4, 2) || len(bottom.Pix) != 32 {
		t.Fatalf("into a bottom band: %v, %d bytes", bottom.Rect, len(bottom.Pix))
	}
	untouched("the bottom band's parent", parent.Pix, 7)
	square := image.NewRGBA(image.Rect(0, 0, 4, 4))
	cam.steps <- 6
	frameInto(t, s, square.SubImage(image.Rect(0, 2, 4, 4)).(*image.RGBA))
	untouched("a 4×4 picture under its bottom half", square.Pix, 0)
	buf := make([]byte, 64)
	for i := range buf {
		buf[i] = 0xAB
	}
	short := &image.RGBA{Pix: buf[:4:64], Stride: 4, Rect: image.Rect(0, 0, 1, 1)}
	cam.steps <- 3
	frameInto(t, s, short)
	if len(short.Pix) != 32 {
		t.Fatalf("into a short slice: %d bytes", len(short.Pix))
	}
	untouched("the memory past a short slice", buf, 0xAB)
	big := image.NewRGBA(image.Rect(0, 0, 4, 4))
	memory := &big.Pix[0]
	cam.steps <- 4
	frameInto(t, s, big)
	if &big.Pix[0] != memory || len(big.Pix) != 32 || big.Rect != image.Rect(0, 0, 4, 2) {
		t.Fatalf("into a larger packed picture: same memory %v, %d bytes, %v", &big.Pix[0] == memory, len(big.Pix), big.Rect)
	}
	filled(t, big, 4)
}

// From Pause or Stop until Play, FrameInto has nothing, and a frame from
// before is not returned after: not one that came before the call, nor one
// that arrives after the call returned, which the backend took before it
// handled it; nor does that one reach the callback. A new mode's frames
// replace the old mode's.
func TestFrameIntoAcrossPauseStopAndReconfigure(t *testing.T) {
	cam := newStepCamera()
	arrived := make(chan ntmediabox.Frame, 8)
	s, statuses := pipeSessionWith(t, cam, Mode{"video0", "YUYV", 640, 480}, SessionOptions{Output: image.Pt(4, 2)}, func(f ntmediabox.Frame) { arrived <- f })
	waitFor(t, statuses, ntmediabox.Playing)
	var dst image.RGBA
	s.FrameInto(&dst)
	cam.steps <- 1
	frameInto(t, s, &dst)
	arrive(t, arrived, 1)
	// A frame that came before Pause, unread.
	cam.steps <- 2
	arrive(t, arrived, 2)
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	noFrameInto(t, s, &dst, "paused")
	waitFor(t, statuses, ntmediabox.Paused)
	noFrameInto(t, s, &dst, "Paused reported")
	if err := s.Play(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Playing)
	noFrameInto(t, s, &dst, "after Play, with only a frame from before Pause")
	// A frame the backend took before it handled the Pause, which arrives
	// after Pause returned, goes neither to FrameInto nor to the callback.
	// It comes before the Paused status that answers the Pause.
	cam.armed.Store(true)
	cam.steps <- 3
	receive(t, cam.inside)
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	close(cam.gate)
	waitFor(t, statuses, ntmediabox.Paused)
	noFrameInto(t, s, &dst, "a frame after Pause returned")
	select {
	case f := <-arrived:
		t.Fatalf("frame %d reached the callback after Pause returned", f.Image.Pix[0])
	default:
	}
	if err := s.Play(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Playing)
	noFrameInto(t, s, &dst, "after Play, with only a frame taken after Pause")
	cam.steps <- 4
	frameInto(t, s, &dst)
	filled(t, &dst, 4)
	// Stop, and a new mode.
	cam.steps <- 5
	arrive(t, arrived, 5)
	if err := s.Stop(); err != nil {
		t.Fatal(err)
	}
	noFrameInto(t, s, &dst, "stopped")
	if err := s.Reconfigure("YUYV", 320, 240); err != nil {
		t.Fatal(err)
	}
	if st := settled(t, s, statuses); st.State != ntmediabox.Paused {
		t.Fatalf("Reconfigure after Stop: %v", st.State)
	}
	noFrameInto(t, s, &dst, "a new mode, paused")
	if err := s.Play(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Playing)
	noFrameInto(t, s, &dst, "a new mode, before its first frame")
	cam.steps <- 6
	frameInto(t, s, &dst)
	filled(t, &dst, 6)
	// A frame of the old mode, unread, is not returned for the new one.
	cam.steps <- 7
	arrive(t, arrived, 7)
	for len(arrived) > 0 {
		<-arrived
	}
	if err := s.Reconfigure("YUYV", 640, 480); err != nil {
		t.Fatal(err)
	}
	noFrameInto(t, s, &dst, "after Reconfigure, with only the old mode's frame")
	settled(t, s, statuses)
	noFrameInto(t, s, &dst, "the new mode playing, with only the old mode's frame")
	cam.steps <- 8
	frameInto(t, s, &dst)
	filled(t, &dst, 8)
}

// A frame the backend took before it handled a Pause, and that reaches the
// session only after the Play that follows has returned, is not delivered:
// FrameInto never returns it and the frame callback is not called with it.
// The frame is late either because the backend was inside it when Pause
// and Play were sent, or because a slow frame callback held the session's
// reading back while the backend waited to send it. Both hold for a
// backend in this process, as on iOS, and for one set up as a worker in
// another process is, as on Linux and macOS; and with a frame-rate cap,
// which the backend in this process applies itself and the host applies
// to the worker's frames as they arrive. The host's pacing starts afresh
// after Play, so it passes the late frame on, and the session refuses it.
func TestAFrameFromBeforePauseIsNotDeliveredAfterPlay(t *testing.T) {
	for _, backend := range []struct {
		name   string
		helper func(capture) helperFunc
	}{
		{"in this process", pipeHelper},
		{"a worker in another process", workerProcessHelper},
	} {
		for _, rate := range []float64{0, 10} {
			for _, slow := range []bool{false, true} {
				name := backend.name + ", held inside the backend"
				if slow {
					name = backend.name + ", held back by a slow callback"
				}
				if rate > 0 {
					name += fmt.Sprintf(", capped at %v a second", rate)
				}
				t.Run(name, func(t *testing.T) { checkLateFrame(t, backend.helper, rate, slow) })
			}
		}
	}
}

func checkLateFrame(t *testing.T, helper func(capture) helperFunc, rate float64, slowCallback bool) {
	t.Helper()
	cam := newStepCamera()
	arrived := make(chan ntmediabox.Frame, 8)
	var slow atomic.Bool
	entered, proceed := make(chan struct{}, 1), make(chan struct{})
	statuses := make(chan ntmediabox.Status, 64)
	s, err := startSession(helper(cam), WorkerConfig{}, Mode{"video0", "YUYV", 640, 480}, SessionOptions{Output: image.Pt(4, 2), MaxFrameRate: rate},
		func(st ntmediabox.Status) { statuses <- st },
		func(f ntmediabox.Frame) {
			arrived <- f
			if slow.CompareAndSwap(true, false) {
				entered <- struct{}{}
				<-proceed
			}
		})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	waitFor(t, statuses, ntmediabox.Playing)
	var dst image.RGBA
	s.FrameInto(&dst)
	cam.steps <- 1
	frameInto(t, s, &dst)
	filled(t, &dst, 1)
	if v := receive(t, arrived).Image.Pix[0]; v != 1 {
		t.Fatalf("the callback got frame %d first", v)
	}
	before := s.Gen()
	// The stale frame is taken before Pause is called, and reaches the
	// session only once Play has returned.
	var stale byte
	if slowCallback {
		// Frame 2's callback takes its time; meanwhile the backend takes
		// frame 3 and waits to send it. Under a cap, frame 2 comes a whole
		// interval after frame 1, so that the host's pacing lets it through.
		if rate > 0 {
			time.Sleep(time.Duration(float64(time.Second)/rate) + 20*time.Millisecond)
		}
		slow.Store(true)
		cam.steps <- 2
		receive(t, entered)
		receive(t, arrived)
		stale = 3
		cam.steps <- stale
		for deadline := time.Now().Add(3 * time.Second); len(cam.steps) > 0; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("the backend did not take frame 3")
			}
		}
	} else {
		stale = 2
		cam.armed.Store(true)
		cam.steps <- stale
		receive(t, cam.inside) // the backend is inside frame 2
	}
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	if err := s.Play(); err != nil {
		t.Fatal(err)
	}
	if slowCallback {
		close(proceed)
	} else {
		close(cam.gate)
	}
	// The stale frame comes before any status the backend sends once it
	// has handled Pause and Play, so by the first status of the session's
	// latest generation it has been delivered or dropped.
	for answered := false; !answered; {
		select {
		case f := <-arrived:
			t.Fatalf("after Play returned the callback got frame %d of generation %d; frame %d was taken before Pause, in generation %d, and the session's is now %d",
				f.Image.Pix[0], f.Gen, stale, before, s.Gen())
		case st := <-statuses:
			answered = st.Gen == s.Gen() && st.State == ntmediabox.Playing
		case <-time.After(3 * time.Second):
			t.Fatal("no status for Play")
		}
	}
	select {
	case f := <-arrived:
		t.Fatalf("after Play returned the callback got frame %d of generation %d", f.Image.Pix[0], f.Gen)
	default:
	}
	noFrameInto(t, s, &dst, "after Play, with only a frame taken before Pause")
	// A frame taken after Play is delivered at once, in the generation
	// Play started.
	cam.steps <- 4
	frameInto(t, s, &dst)
	filled(t, &dst, 4)
	if f := receive(t, arrived); f.Image.Pix[0] != 4 || f.Gen != s.Gen() || f.Gen == before {
		t.Fatalf("after Play the callback got frame %d of generation %d; want frame 4 of generation %d, not %d", f.Image.Pix[0], f.Gen, s.Gen(), before)
	}
}

// A frame from before the Pause that arrives while Play is under way, after
// Play's request has gone out and before Play has turned the session on,
// is refused too: Play starts the generation in force at the slot's drop
// before it clears stopped, so the frame meets one check or the other. The
// test holds the slot's lock so that Play stops at its drop, and hands the
// session the late frame there, as the client's reader would.
func TestAFrameFromBeforePauseIsRefusedWhilePlayIsUnderWay(t *testing.T) {
	cam := newStepCamera()
	arrived := make(chan ntmediabox.Frame, 8)
	s, statuses := pipeSessionWith(t, cam, Mode{"video0", "YUYV", 640, 480}, SessionOptions{Output: image.Pt(4, 2)}, func(f ntmediabox.Frame) { arrived <- f })
	waitFor(t, statuses, ntmediabox.Playing)
	cam.steps <- 1
	arrive(t, arrived, 1)
	before := s.Gen()
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Paused)
	stale := func() ntmediabox.Frame {
		f := ntmediabox.Frame{Gen: before, Image: image.NewRGBA(image.Rect(0, 0, 4, 2))}
		f.Image.Pix[0] = 9
		return f
	}
	s.frames.mu.Lock()
	played := make(chan error, 1)
	go func() { played <- s.Play() }()
	// Play's request has gone out once the session's generation moves on.
	// Then Play stops at the slot's lock, having cleared stopped already
	// only if it clears it before it drops.
	for deadline := time.Now().Add(3 * time.Second); s.Gen() == before; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			s.frames.mu.Unlock()
			t.Fatal("Play sent no request")
		}
	}
	for deadline := time.Now().Add(50 * time.Millisecond); s.stopped.Load() && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
	}
	s.deliver(stale()) // the session has not called FrameInto, so this takes no lock
	s.frames.mu.Unlock()
	if err := <-played; err != nil {
		t.Fatal(err)
	}
	select {
	case f := <-arrived:
		t.Fatalf("while Play was under way the callback got frame %d of generation %d, from before the Pause", f.Image.Pix[0], f.Gen)
	default:
	}
	s.deliver(stale())
	select {
	case f := <-arrived:
		t.Fatalf("after Play the callback got frame %d of generation %d, from before the Pause", f.Image.Pix[0], f.Gen)
	default:
	}
	waitFor(t, statuses, ntmediabox.Playing)
	cam.steps <- 2
	if f := receive(t, arrived); f.Image.Pix[0] != 2 || f.Gen != s.Gen() {
		t.Fatalf("after Play the callback got frame %d of generation %d, want frame 2 of generation %d", f.Image.Pix[0], f.Gen, s.Gen())
	}
}

// shapeCamera gives a frame only when the test sends it a size, as
// stepCamera does, at that size within the box: the size changes from one
// frame to the next with no command, as a camera's buffers can. Its k-th
// frame's pixel at (x, y) is red k, green x and blue y, opaque.
type shapeCamera struct {
	testCapture
	steps chan image.Point
	n     byte
}

func (c *shapeCamera) Frame(int, int) ([]byte, int, int, error) {
	select {
	case size := <-c.steps:
		c.n++
		pix := make([]byte, 4*size.X*size.Y)
		for y := range size.Y {
			for x := range size.X {
				i := 4 * (y*size.X + x)
				pix[i], pix[i+1], pix[i+2], pix[i+3] = c.n, byte(x), byte(y), 255
			}
		}
		return pix, size.X, size.Y, nil
	default:
		return nil, 0, 0, nil
	}
}

// shapedLike checks that img is frame k of shapeCamera at size, mirrored
// or not, in every pixel inside its bounds.
func shapedLike(t *testing.T, what string, img *image.RGBA, k byte, size image.Point, mirrored bool) {
	t.Helper()
	if img.Rect != (image.Rectangle{Max: size}) || img.Stride != 4*size.X || len(img.Pix) != 4*size.X*size.Y {
		t.Fatalf("%s: %v with stride %d and %d bytes, want %v packed", what, img.Rect, img.Stride, len(img.Pix), size)
	}
	for y := range size.Y {
		for x := range size.X {
			sx := x
			if mirrored {
				sx = size.X - 1 - x
			}
			if got, want := img.RGBAAt(x, y), (color.RGBA{k, byte(sx), byte(y), 255}); got != want {
				t.Fatalf("%s: pixel (%d, %d) is %v, want %v", what, x, y, got, want)
			}
		}
	}
}

// A backend can deliver frames whose size changes from one to the next
// within the box, with no command, as a camera's buffers can when their
// shape changes. The frame callback gets each at its own size, and
// FrameInto follows it into a picture sized for the frame before: every
// pixel inside the picture's new bounds is the new frame's, nothing is
// written past the new length (neither the old frame's rows there nor
// past the picture's length), and a frame larger than the picture's length
// takes new memory and leaves the old as it was. With and without a
// callback, and mirrored or not.
func TestFramesThatChangeShapeMidSession(t *testing.T) {
	sizes := []image.Point{{6, 4}, {6, 2}, {3, 4}, {2, 2}, {4, 4}, {6, 4}, {1, 1}, {4, 1}, {1, 4}}
	for _, callback := range []bool{false, true} {
		for _, mirror := range []bool{false, true} {
			t.Run(fmt.Sprintf("callback %v, mirror %v", callback, mirror), func(t *testing.T) {
				cam := &shapeCamera{steps: make(chan image.Point, 1)}
				arrived := make(chan ntmediabox.Frame, 8)
				var onFrame func(ntmediabox.Frame)
				if callback {
					onFrame = func(f ntmediabox.Frame) { arrived <- f }
				}
				s, statuses := pipeSessionWith(t, cam, Mode{"video0", "YUYV", 640, 480}, SessionOptions{Output: image.Pt(6, 4), Mirror: mirror}, onFrame)
				waitFor(t, statuses, ntmediabox.Playing)
				// A picture sized for the first shape, whose memory runs
				// past its length into bytes it does not own.
				buf := make([]byte, 4*6*4+64)
				for i := range buf {
					buf[i] = 0xEE
				}
				dst := &image.RGBA{Pix: buf[: 4*6*4 : len(buf)], Stride: 4 * 6, Rect: image.Rect(0, 0, 6, 4)}
				s.FrameInto(dst) // from here the session keeps frames
				for i, size := range sizes {
					k := byte(i + 1)
					memory := dst.Pix[:cap(dst.Pix)]
					before := append([]byte(nil), memory...)
					length, n := len(dst.Pix), 4*size.X*size.Y
					cam.steps <- size
					frameInto(t, s, dst)
					what := fmt.Sprintf("frame %d, %v, into a picture of %d bytes", k, size, length)
					shapedLike(t, what, dst, k, size, mirror)
					if n <= length {
						if &dst.Pix[0] != &memory[0] {
							t.Fatalf("%s: new memory for a frame that fits", what)
						}
						if !bytes.Equal(memory[n:], before[n:]) {
							t.Fatalf("%s: bytes past the frame's %d changed", what, n)
						}
					} else {
						if &dst.Pix[0] == &memory[0] {
							t.Fatalf("%s: a frame larger than the picture's length reused its memory", what)
						}
						if !bytes.Equal(memory, before) {
							t.Fatalf("%s: the old memory changed", what)
						}
					}
					for j, b := range buf[4*6*4:] {
						if b != 0xEE {
							t.Fatalf("%s: byte %d past the first picture's length changed", what, j)
						}
					}
					if callback {
						shapedLike(t, what+", at the callback", receive(t, arrived).Image, k, size, mirror)
					}
				}
			})
		}
	}
}

// With a frame callback too, each frame goes to both. The callback owns
// its picture: what it does to it does not reach FrameInto's copy.
func TestFrameIntoBesideAFrameCallback(t *testing.T) {
	cam := newStepCamera()
	arrived := make(chan ntmediabox.Frame, 8)
	s, statuses := pipeSessionWith(t, cam, Mode{"video0", "YUYV", 640, 480}, SessionOptions{Output: image.Pt(4, 2)}, func(f ntmediabox.Frame) {
		for i := range f.Image.Pix {
			f.Image.Pix[i] = 0xFF
		}
		arrived <- f
	})
	waitFor(t, statuses, ntmediabox.Playing)
	var dst image.RGBA
	s.FrameInto(&dst)
	cam.steps <- 9
	got := receive(t, arrived)
	frameInto(t, s, &dst)
	filled(t, &dst, 9)
	filled(t, got.Image, 0xFF)
}

// A failed session has no frame and says why; so does one whose worker
// died.
func TestFrameIntoReportsAFailure(t *testing.T) {
	cam := &scriptedCamera{frameErr: errors.New("device removed")}
	s, statuses := pipeSession(t, cam, Mode{"video0", "YUYV", 640, 480})
	for st := receive(t, statuses); st.State != ntmediabox.Failed; st = receive(t, statuses) {
	}
	var dst image.RGBA
	if ok, err := s.FrameInto(&dst); ok || err == nil || err.Error() != "device removed" {
		t.Fatalf("failed: %v, %v", ok, err)
	}
}

func TestFrameIntoSyntheticSession(t *testing.T) { checkFrameInto(t) }

// checkFrameInto takes a synthetic session's frames with FrameInto alone,
// mirrored, through an interruption and a failure. It runs on any host
// and in the Simulator.
func checkFrameInto(t *testing.T) {
	t.Helper()
	statuses := make(chan ntmediabox.Status, 64)
	s, err := StartSyntheticSession(Mode{SyntheticDevice, "BGRA", 160, 120}, SessionOptions{Mirror: true}, func(st ntmediabox.Status) {
		select {
		case statuses <- st:
		default:
		}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitFor(t, statuses, ntmediabox.Playing)
	var dst image.RGBA
	frameInto(t, s, &dst)
	if dst.Rect != image.Rect(0, 0, 160, 120) {
		t.Fatalf("frame %v", dst.Rect)
	}
	checkTestPattern(t, &dst, true)
	// Interrupted, there is no new frame, and no error.
	s.Synthetic().Interrupt(InterruptedByMultitasking)
	readsInterruption(t, s, InterruptedByMultitasking)
	time.Sleep(50 * time.Millisecond) // a frame on its way when it began
	s.FrameInto(&dst)
	for deadline := time.Now().Add(200 * time.Millisecond); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ok, err := s.FrameInto(&dst); ok || err != nil {
			t.Fatalf("interrupted: %v, %v", ok, err)
		}
	}
	s.Synthetic().EndInterruption()
	frameInto(t, s, &dst)
	// A failure is the session's failure.
	s.Synthetic().Fail(nil)
	for st := receive(t, statuses); st.State != ntmediabox.Failed; st = receive(t, statuses) {
	}
	if ok, err := s.FrameInto(&dst); ok || !errors.Is(err, ErrDeviceUnavailable) {
		t.Fatalf("failed: %v, %v", ok, err)
	}
	if err := s.Reconfigure("BGRA", 64, 48); err != nil {
		t.Fatal(err)
	}
	frameInto(t, s, &dst)
	if dst.Rect != image.Rect(0, 0, 64, 48) {
		t.Fatalf("frame %v after Reconfigure", dst.Rect)
	}
	s.Close()
	if ok, err := s.FrameInto(&dst); ok || !errors.Is(err, io.EOF) {
		t.Fatalf("closed: %v, %v", ok, err)
	}
}

// A frame loop that calls FrameInto faster than frames come, on a live
// synthetic session, allocates nothing on the calls that find no new
// frame, which are most of them. TestFrameIntoCopyingAllocatesNothing
// measures the calls that copy one.
func TestFrameIntoPollingAllocatesNothing(t *testing.T) {
	statuses := make(chan ntmediabox.Status, 64)
	s, err := StartSyntheticSession(Mode{SyntheticDevice, "BGRA", 64, 48}, SessionOptions{}, func(st ntmediabox.Status) {
		select {
		case statuses <- st:
		default:
		}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitFor(t, statuses, ntmediabox.Playing)
	var dst image.RGBA
	frameInto(t, s, &dst)
	if allocs := testing.AllocsPerRun(2000, func() { s.FrameInto(&dst) }); allocs != 0 {
		t.Fatalf("%v allocations a call", allocs)
	}
}

// Each frame FrameInto copies, in steady state, allocates nothing, with or
// without a frame callback beside it. The session's own delivery function,
// which ntmediabox calls for each frame, hands it the frames here, on a
// synthetic session capped so it delivers none of its own meanwhile.
func TestFrameIntoCopyingAllocatesNothing(t *testing.T) {
	for _, callback := range []bool{false, true} {
		var onFrame func(ntmediabox.Frame)
		if callback {
			onFrame = func(ntmediabox.Frame) {}
		}
		statuses := make(chan ntmediabox.Status, 64)
		s, err := StartSyntheticSession(Mode{SyntheticDevice, "BGRA", 64, 48}, SessionOptions{MaxFrameRate: minFrameRate, Mirror: true}, func(st ntmediabox.Status) {
			select {
			case statuses <- st:
			default:
			}
		}, onFrame)
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, statuses, ntmediabox.Playing)
		var dst image.RGBA
		s.FrameInto(&dst)
		frames := [2]ntmediabox.Frame{
			{Gen: s.Gen(), Image: image.NewRGBA(image.Rect(0, 0, 64, 48))},
			{Gen: s.Gen(), Image: image.NewRGBA(image.Rect(0, 0, 64, 48))},
		}
		n := 0
		step := func() {
			n++
			s.deliver(frames[n%2])
			if ok, err := s.FrameInto(&dst); !ok || err != nil {
				t.Fatalf("frame %d: %v, %v", n, ok, err)
			}
		}
		step()
		if allocs := testing.AllocsPerRun(100, step); allocs != 0 {
			t.Errorf("with a callback %v: %v allocations a frame", callback, allocs)
		}
		s.Close()
	}
}

// A session without a frame callback borrows each frame from ntmediabox,
// one picture for them all, copies what FrameInto needs, and clears the
// borrowed picture once done with it, so no frame stays there while the
// camera is paused. A session with a callback does not borrow: the
// callback owns each picture.
func TestASessionWithoutACallbackBorrowsFrames(t *testing.T) {
	cam := newStepCamera()
	var mu sync.Mutex
	var borrowed []*image.RGBA
	helper := func(_ WorkerConfig, mode Mode, opts captureOptions, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
		if !opts.lend {
			t.Error("a session without a callback does not borrow frames")
		}
		return startInProcess(mode.Device, cam, opts, onStatus, func(f ntmediabox.Frame) {
			mu.Lock()
			borrowed = append(borrowed, f.Image)
			mu.Unlock()
			onFrame(f)
		}), nil
	}
	statuses := make(chan ntmediabox.Status, 64)
	s, err := startSession(helper, WorkerConfig{}, Mode{"video0", "YUYV", 640, 480}, SessionOptions{Output: image.Pt(4, 2)}, func(st ntmediabox.Status) { statuses <- st }, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitFor(t, statuses, ntmediabox.Playing)
	var dst image.RGBA
	s.FrameInto(&dst)
	for v := byte(1); v <= 3; v++ {
		cam.steps <- v
		frameInto(t, s, &dst)
		filled(t, &dst, v)
	}
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	// The report comes on the goroutine that delivered the frames, after
	// them.
	waitFor(t, statuses, ntmediabox.Paused)
	mu.Lock()
	defer mu.Unlock()
	if len(borrowed) < 3 {
		t.Fatalf("%d frames delivered, want 3", len(borrowed))
	}
	for i, img := range borrowed {
		if img != borrowed[0] {
			t.Fatalf("frame %d came in a picture of its own", i)
		}
	}
	for i, b := range borrowed[0].Pix {
		if b != 0 {
			t.Fatalf("while paused byte %d of the borrowed picture is still %d", i, b)
		}
	}

	callback := func(_ WorkerConfig, mode Mode, opts captureOptions, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
		if opts.lend {
			t.Error("a session with a callback borrows frames")
		}
		return startInProcess(mode.Device, cam, opts, onStatus, onFrame), nil
	}
	withCallback, err := startSession(callback, WorkerConfig{}, Mode{"video0", "YUYV", 640, 480}, SessionOptions{Output: image.Pt(4, 2)}, nil, func(ntmediabox.Frame) {})
	if err != nil {
		t.Fatal(err)
	}
	withCallback.Close()
}

// A session without a frame callback takes no new memory the size of a
// frame for each frame it receives: ntmediabox lends the picture, and
// FrameInto's copies reuse the session's memory and the program's. The
// bound is far above what other goroutines in the process allocate
// meanwhile, which TotalAlloc counts too, and far below one frame.
func TestASessionWithoutACallbackAllocatesNoFramePerFrame(t *testing.T) {
	const width, height, frames = 640, 480, 20
	statuses := make(chan ntmediabox.Status, 64)
	s, err := StartSyntheticSession(Mode{SyntheticDevice, "BGRA", width, height}, SessionOptions{}, func(st ntmediabox.Status) {
		select {
		case statuses <- st:
		default:
		}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitFor(t, statuses, ntmediabox.Playing)
	var dst image.RGBA
	take := func(n int) {
		for range n {
			frameInto(t, s, &dst)
		}
	}
	take(3)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	take(frames)
	runtime.ReadMemStats(&after)
	perFrame := (after.TotalAlloc - before.TotalAlloc) / frames
	t.Logf("%d bytes allocated a frame of %d", perFrame, width*height*4)
	if perFrame > width*height*4/16 {
		t.Fatalf("%d bytes allocated a frame of %d", perFrame, width*height*4)
	}
}

// FrameInto from several goroutines, while frames arrive and the session
// pauses and plays, is safe under the race detector.
func TestFrameIntoConcurrently(t *testing.T) {
	statuses := make(chan ntmediabox.Status, 64)
	s, err := StartSyntheticSession(Mode{SyntheticDevice, "BGRA", 64, 48}, SessionOptions{}, func(st ntmediabox.Status) {
		select {
		case statuses <- st:
		default:
		}
	}, func(ntmediabox.Frame) {})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitFor(t, statuses, ntmediabox.Playing)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var dst image.RGBA
			for {
				select {
				case <-stop:
					return
				default:
				}
				s.FrameInto(&dst)
				runtime.Gosched()
			}
		}()
	}
	for range 3 {
		time.Sleep(50 * time.Millisecond)
		s.Pause()
		time.Sleep(20 * time.Millisecond)
		s.Play()
	}
	close(stop)
	wg.Wait()
}

// After Pause, Stop, Reconfigure and Close, no byte of an earlier frame
// stays reachable from the session's frame slot, with a frame callback or
// without: the slot's copy is zeroed and let go, and after Close a frame
// that arrives is not kept.
func TestFrameIntoKeepsNoFrameAfterTheCameraStops(t *testing.T) {
	t.Run("callback", func(t *testing.T) { checkKeepsNoFrame(t, func(ntmediabox.Frame) {}) })
	t.Run("no callback", func(t *testing.T) { checkKeepsNoFrame(t, nil) })
}

func checkKeepsNoFrame(t *testing.T, onFrame func(ntmediabox.Frame)) {
	cam := newStepCamera()
	s, statuses := pipeSessionWith(t, cam, Mode{"video0", "YUYV", 640, 480}, SessionOptions{Output: image.Pt(4, 2)}, onFrame)
	waitFor(t, statuses, ntmediabox.Playing)
	var dst image.RGBA
	s.FrameInto(&dst)
	var v byte = 10
	// kept takes a frame, so the slot holds its copy, and returns that
	// copy's memory.
	kept := func() []byte {
		t.Helper()
		v++
		cam.steps <- v
		frameInto(t, s, &dst)
		s.frames.mu.Lock()
		defer s.frames.mu.Unlock()
		return s.frames.own.Pix
	}
	empty := func(after string, old []byte) {
		t.Helper()
		s.frames.mu.Lock()
		img, own := s.frames.img, s.frames.own.Pix
		s.frames.mu.Unlock()
		if img != nil || own != nil {
			t.Fatalf("after %s the slot still holds a frame (%v) or its copy (%d bytes)", after, img != nil, len(own))
		}
		for i, b := range old {
			if b != 0 {
				t.Fatalf("after %s byte %d of the copy is still %d", after, i, b)
			}
		}
	}
	old := kept()
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	empty("Pause", old)
	waitFor(t, statuses, ntmediabox.Paused)
	if err := s.Play(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Playing)
	old = kept()
	if err := s.Reconfigure("YUYV", 320, 240); err != nil {
		t.Fatal(err)
	}
	empty("Reconfigure", old)
	settled(t, s, statuses)
	old = kept()
	if err := s.Stop(); err != nil {
		t.Fatal(err)
	}
	empty("Stop", old)
	if err := s.Reconfigure("YUYV", 640, 480); err != nil {
		t.Fatal(err)
	}
	settled(t, s, statuses)
	if err := s.Play(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Playing)
	old = kept()
	s.Close()
	empty("Close", old)
	late := ntmediabox.Frame{Gen: s.Gen(), Image: image.NewRGBA(image.Rect(0, 0, 4, 2))}
	late.Image.Pix[0] = 1
	s.deliver(late)
	empty("a frame delivered after Close", nil)
}

// A frame of a generation older than the one in force, still on its way
// when Reconfigure or Stop returns, is not kept when it arrives: not after
// Reconfigure, nor after a Stop, a Reconfigure and the Play that follows.
func TestFrameIntoRefusesAnOlderGeneration(t *testing.T) {
	cam := newStepCamera()
	s, statuses := pipeSessionWith(t, cam, Mode{"video0", "YUYV", 640, 480}, SessionOptions{Output: image.Pt(4, 2)}, func(ntmediabox.Frame) {})
	waitFor(t, statuses, ntmediabox.Playing)
	var dst image.RGBA
	s.FrameInto(&dst)
	late := func(gen uint64) ntmediabox.Frame {
		f := ntmediabox.Frame{Gen: gen, Image: image.NewRGBA(image.Rect(0, 0, 4, 2))}
		for i := range f.Image.Pix {
			f.Image.Pix[i] = 0x5A
		}
		return f
	}
	empty := func(after string) {
		t.Helper()
		s.frames.mu.Lock()
		img, own := s.frames.img, s.frames.own.Pix
		s.frames.mu.Unlock()
		if img != nil || own != nil {
			t.Fatalf("after %s and a frame of an older generation, the slot holds a frame (%v) or its copy (%d bytes)", after, img != nil, len(own))
		}
	}
	old := s.Gen()
	if err := s.Reconfigure("YUYV", 320, 240); err != nil {
		t.Fatal(err)
	}
	s.deliver(late(old))
	empty("Reconfigure")
	settled(t, s, statuses)
	old = s.Gen()
	if err := s.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := s.Reconfigure("YUYV", 640, 480); err != nil {
		t.Fatal(err)
	}
	settled(t, s, statuses)
	if err := s.Play(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Playing)
	s.deliver(late(old))
	empty("Stop, Reconfigure and Play")
	cam.steps <- 7
	frameInto(t, s, &dst)
	filled(t, &dst, 7)
}
