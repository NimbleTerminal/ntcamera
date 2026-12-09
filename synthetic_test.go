package ntcamera

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"runtime"
	"strings"
	"sync"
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

func TestSyntheticSessionInterruption(t *testing.T) { checkSyntheticInterruption(t) }

func TestSyntheticSessionFailure(t *testing.T) { checkSyntheticFailure(t) }

// syntheticFrames starts a synthetic session whose frames and statuses
// the test can wait for.
func syntheticFrames(t *testing.T, opts SessionOptions) (*Session, <-chan ntmediabox.Frame, <-chan ntmediabox.Status) {
	t.Helper()
	frames := make(chan ntmediabox.Frame, 8)
	statuses := make(chan ntmediabox.Status, 64)
	s, err := StartSyntheticSession(Mode{SyntheticDevice, "BGRA", 64, 48}, opts, func(st ntmediabox.Status) {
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
	t.Cleanup(func() { s.Close() })
	return s, frames, statuses
}

// noFrames checks that no frame arrives for a fifth of a second, after
// dropping those already received or on their way.
func noFrames(t *testing.T, frames <-chan ntmediabox.Frame, why string) {
	t.Helper()
	time.Sleep(50 * time.Millisecond)
	for len(frames) > 0 {
		<-frames
	}
	select {
	case <-frames:
		t.Fatalf("a frame %s", why)
	case <-time.After(200 * time.Millisecond):
	}
}

// readsInterruption waits for the session to read want.
func readsInterruption(t *testing.T, s *Session, want Interruption) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); s.Interruption() != want; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("interruption %v, want %v", s.Interruption(), want)
		}
	}
}

// checkSyntheticInterruption interrupts the synthetic camera and ends the
// interruption, as the system does a camera's, and checks that the
// session reports both as a camera's session does: Playing throughout,
// no frames and the reason from Interruption while interrupted,
// NotInterrupted whenever it is not playing, and frames back by themselves
// when the interruption ends. It runs on any host and in the Simulator.
func checkSyntheticInterruption(t *testing.T) {
	t.Helper()
	s, frames, statuses := syntheticFrames(t, SessionOptions{})
	cam := s.Synthetic()
	if cam == nil {
		t.Fatal("a synthetic session has no synthetic camera")
	}
	waitFor(t, statuses, ntmediabox.Playing)
	receive(t, frames)
	cam.Interrupt(InterruptedByAnotherApp)
	readsInterruption(t, s, InterruptedByAnotherApp)
	noFrames(t, frames, "while interrupted")
	if s.State() != ntmediabox.Playing || s.Failure() != nil {
		t.Fatalf("interrupted: state %v, failure %v", s.State(), s.Failure())
	}
	before := syntheticCount(receiveAfter(t, frames, cam.EndInterruption).Image)
	readsInterruption(t, s, NotInterrupted)
	if after := syntheticCount(receive(t, frames).Image); after <= before {
		t.Fatalf("frame counter %d then %d after the interruption", before, after)
	}
	// An interruption lasts until it ends, whatever the session does
	// meanwhile; a session that is not playing reads NotInterrupted.
	cam.Interrupt(InterruptedBySystemPressure)
	readsInterruption(t, s, InterruptedBySystemPressure)
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Paused)
	if got := s.Interruption(); got != NotInterrupted {
		t.Fatalf("paused: %v", got)
	}
	if err := s.Play(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Playing)
	readsInterruption(t, s, InterruptedBySystemPressure)
	noFrames(t, frames, "while interrupted after Play")
	// A reason with no name reads InterruptedOther, as on a device, and
	// Interrupt(NotInterrupted) ends it.
	cam.Interrupt(Interruption(99))
	readsInterruption(t, s, InterruptedOther)
	receiveAfter(t, frames, func() { cam.Interrupt(NotInterrupted) })
	readsInterruption(t, s, NotInterrupted)
	if s.State() != ntmediabox.Playing || s.Failure() != nil {
		t.Fatalf("after the interruption: state %v, failure %v", s.State(), s.Failure())
	}
}

// receiveAfter drops the frames already received, calls do, and returns
// the next frame.
func receiveAfter(t *testing.T, frames <-chan ntmediabox.Frame, do func()) ntmediabox.Frame {
	t.Helper()
	for len(frames) > 0 {
		<-frames
	}
	do()
	return receive(t, frames)
}

// checkSyntheticFailure fails the synthetic camera, as a camera that stops
// by itself fails, and checks that the session reports it as a camera's
// session does: Failed with the error as its status and Failure, matched
// by errors.Is for the reasons ntcamera names, no frames, until
// Reconfigure starts it again. It runs on any host and in the Simulator.
func checkSyntheticFailure(t *testing.T) {
	t.Helper()
	s, frames, statuses := syntheticFrames(t, SessionOptions{})
	cam := s.Synthetic()
	waitFor(t, statuses, ntmediabox.Playing)
	receive(t, frames)
	failed := func(want string) {
		t.Helper()
		var st ntmediabox.Status
		for st = receive(t, statuses); st.State != ntmediabox.Failed; st = receive(t, statuses) {
		}
		if st.Err != want || StatusError(st).Error() != want {
			t.Fatalf("status %+v, want the error %q", st, want)
		}
		if s.State() != ntmediabox.Failed || s.Failure() == nil || s.Failure().Error() != want {
			t.Fatalf("state %v, failure %v", s.State(), s.Failure())
		}
		if got := s.Interruption(); got != NotInterrupted {
			t.Fatalf("a failed session reads %v", got)
		}
		noFrames(t, frames, "after the failure")
	}
	restart := func() {
		t.Helper()
		if err := s.Reconfigure("BGRA", 64, 48); err != nil {
			t.Fatal(err)
		}
		if st := settled(t, s, statuses); st.State != ntmediabox.Playing {
			t.Fatalf("Reconfigure after a failure: %+v", st)
		}
		receive(t, frames)
	}
	// Fail(nil) fails as an iOS camera that stops by itself does.
	cam.Fail(nil)
	failed("ntcamera: camera unavailable: the capture session stopped")
	if !errors.Is(s.Failure(), ErrDeviceUnavailable) {
		t.Fatalf("Fail(nil): %v does not match ErrDeviceUnavailable", s.Failure())
	}
	restart()
	// The program's own error, matched by errors.Is as a worker's is.
	cam.Fail(fmt.Errorf("%w: unplugged", ErrDeviceUnavailable))
	failed("ntcamera: camera unavailable: unplugged")
	if !errors.Is(s.Failure(), ErrDeviceUnavailable) || errors.Is(s.Failure(), ErrPermissionDenied) {
		t.Fatalf("failure %v", s.Failure())
	}
	restart()
	cam.Fail(errors.New("the test's own fault"))
	failed("the test's own fault")
	restart()
	// An interrupted camera can fail, as on a device.
	cam.Interrupt(InterruptedInBackground)
	readsInterruption(t, s, InterruptedInBackground)
	cam.Fail(nil)
	failed("ntcamera: camera unavailable: the capture session stopped")
	cam.EndInterruption()
	restart()
	// A paused camera fails when it next plays.
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Paused)
	cam.Fail(nil)
	select {
	case st := <-statuses:
		if st.State == ntmediabox.Failed {
			t.Fatalf("a paused camera failed: %+v", st)
		}
	case <-time.After(200 * time.Millisecond):
	}
	if err := s.Play(); err != nil {
		t.Fatal(err)
	}
	failed("ntcamera: camera unavailable: the capture session stopped")
}

// Fail carries any error's text as the protocol can: valid UTF-8, with
// control and direction characters as spaces, and no longer than a
// status's error may be. The session stays connected and reads Failed
// with that text.
func TestSyntheticFailureTextIsSanitized(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{"bad \xff byte\nnext\tline \x1b[31mred\u202eend", "bad \uFFFD byte next line  [31mred end"},
		{"ntcamera: camera unavailable:\r\nunplugged", "ntcamera: camera unavailable:  unplugged"},
		{strings.Repeat("é", 600), strings.Repeat("é", 512)},
		{"\x00", "ntcamera: camera unavailable: the capture session stopped"},
	} {
		s, frames, statuses := syntheticFrames(t, SessionOptions{})
		waitFor(t, statuses, ntmediabox.Playing)
		receive(t, frames)
		s.Synthetic().Fail(errors.New(c.text))
	wait:
		for {
			select {
			case st := <-statuses:
				if st.State == ntmediabox.Failed {
					break wait
				}
			case <-s.Dead():
				t.Fatalf("%q: the connection ended: %v", c.text, s.Err())
			case <-time.After(3 * time.Second):
				t.Fatalf("%q: no failure", c.text)
			}
		}
		if err := s.Failure(); err == nil || err.Error() != c.want {
			t.Fatalf("%q: failure %q, want %q", c.text, err, c.want)
		}
		s.Close()
	}
}

// A failure set while the session is paused or stopped makes the next
// start fail, without the session reading Playing first, as iOS does, by
// reading its code, for a session started while it would interrupt it.
func TestSyntheticFailureWhileOffFailsTheStart(t *testing.T) {
	const couldNotStart = "AVFoundation could not start the capture session"
	s, frames, statuses := syntheticFrames(t, SessionOptions{})
	waitFor(t, statuses, ntmediabox.Playing)
	receive(t, frames)
	failsToStart := func(start func() error) {
		t.Helper()
		s.Synthetic().Fail(errors.New(couldNotStart))
		if err := start(); err != nil {
			t.Fatal(err)
		}
		for {
			st := receive(t, statuses)
			if st.Gen != s.Gen() {
				continue
			}
			if st.State == ntmediabox.Playing {
				t.Fatalf("the session read Playing before it failed to start")
			}
			if st.State == ntmediabox.Failed {
				if st.Err != couldNotStart {
					t.Fatalf("failed with %q", st.Err)
				}
				return
			}
		}
	}
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Paused)
	failsToStart(s.Play)
	failsToStart(func() error { return s.Reconfigure("BGRA", 64, 48) })
	if err := s.Reconfigure("BGRA", 64, 48); err != nil {
		t.Fatal(err)
	}
	if st := settled(t, s, statuses); st.State != ntmediabox.Playing {
		t.Fatalf("Reconfigure after a failed start: %+v", st)
	}
}

// A failure is noticed within a tick when a frame-rate cap skips the
// tick, as for a camera on iOS.
func TestSyntheticFailureUnderARateCap(t *testing.T) {
	s, frames, statuses := syntheticFrames(t, SessionOptions{MaxFrameRate: minFrameRate})
	waitFor(t, statuses, ntmediabox.Playing)
	receive(t, frames)
	start := time.Now()
	s.Synthetic().Fail(nil)
	for st := receive(t, statuses); st.State != ntmediabox.Failed; st = receive(t, statuses) {
	}
	if waited := time.Since(start); waited > time.Second {
		t.Fatalf("failure noticed after %v", waited)
	}
}

// HoldFrame holds the synthetic camera's next frame on its way: nothing
// arrives while it is held, and once let go it arrives with the count and
// the generation it was taken with. One frame is held at a time. A hold
// asked for while the camera is off ends with its context, holding
// nothing; a nil camera holds nothing; and Close does not wait for a held
// frame.
func TestSyntheticHoldFrame(t *testing.T) {
	s, frames, statuses := syntheticFrames(t, SessionOptions{})
	waitFor(t, statuses, ntmediabox.Playing)
	receive(t, frames)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	release, err := s.Synthetic().HoldFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The backend waits inside the held frame, so reading its count here
	// races with nothing.
	held := s.synthetic.cam.frames
	gen := s.Gen()
	if _, err := s.Synthetic().HoldFrame(ctx); err == nil {
		t.Fatal("a second frame held while one is")
	}
	noFrames(t, frames, "while a frame is held")
	release()
	if f := receive(t, frames); syntheticCount(f.Image) != held || f.Gen != gen {
		t.Fatalf("after release: frame %d of generation %d, want the held frame %d of generation %d", syntheticCount(f.Image), f.Gen, held, gen)
	}
	release() // a second release does nothing
	receive(t, frames)
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Paused)
	short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	if _, err := s.Synthetic().HoldFrame(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a hold while paused: %v", err)
	}
	if err := s.Play(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Playing)
	for range 3 {
		receive(t, frames) // the hold that timed out holds nothing
	}
	var none *SyntheticCamera
	if release, err := none.HoldFrame(ctx); err == nil {
		t.Fatal("a nil synthetic camera held a frame")
	} else {
		release()
	}
	if _, err := s.Synthetic().HoldFrame(ctx); err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close waited for the held frame")
	}
	if _, err := s.Synthetic().HoldFrame(ctx); !errors.Is(err, io.EOF) {
		t.Fatalf("a hold after Close: %v", err)
	}
}

// With a frame held, a program that sends more commands than the backend
// reads ahead waits, as for a backend that has stopped reading, until the
// connection's write times out. The connection then ends, and its end lets
// the held frame go, so the session dies rather than hanging. It takes the
// five seconds of ntmediabox's write timeout, so it runs beside the rest.
func TestSyntheticHeldFrameEndsWithTheConnection(t *testing.T) {
	t.Parallel()
	s, _, statuses := syntheticFrames(t, SessionOptions{})
	waitFor(t, statuses, ntmediabox.Playing)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	release, err := s.Synthetic().HoldFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	sent := make(chan error, 1)
	go func() {
		for i := range 40 {
			call := s.Pause
			if i%2 == 1 {
				call = s.Play
			}
			if err := call(); err != nil {
				sent <- err
				return
			}
		}
		sent <- nil
	}()
	select {
	case err := <-sent:
		if err == nil {
			t.Fatal("40 commands went through with a frame held")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("a command sent with a frame held was still waiting after 15 s")
	}
	select {
	case <-s.Dead():
	case <-time.After(3 * time.Second):
		t.Fatal("the session lived on after its write timed out")
	}
	if s.Err() == nil {
		t.Fatal("a connection that timed out reports no error")
	}
}

func TestSyntheticFrameFromBeforePauseIsNotDeliveredAfterPlay(t *testing.T) {
	checkSyntheticLateFrame(t)
}

// checkSyntheticLateFrame holds a synthetic frame on its way across Pause
// and Play, and checks that once Play has returned neither FrameInto nor
// the frame callback gets it, nor any frame of the generation before Play,
// and that the frames taken since come. It runs on any host and in the
// Simulator.
func checkSyntheticLateFrame(t *testing.T) {
	t.Helper()
	type seen struct {
		gen, count uint64
		afterPlay  bool
	}
	var (
		mu     sync.Mutex
		log    []seen
		played atomic.Bool
	)
	statuses := make(chan ntmediabox.Status, 64)
	s, err := StartSyntheticSession(Mode{SyntheticDevice, "BGRA", 64, 48}, SessionOptions{}, func(st ntmediabox.Status) {
		select {
		case statuses <- st:
		default:
		}
	}, func(f ntmediabox.Frame) {
		mu.Lock()
		log = append(log, seen{f.Gen, syntheticCount(f.Image), played.Load()})
		mu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitFor(t, statuses, ntmediabox.Playing)
	var dst image.RGBA
	frameInto(t, s, &dst)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	release, err := s.Synthetic().HoldFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	held := s.synthetic.cam.frames
	// The frame before the held one reaches the callback before Pause.
	until := func(what string, done func([]seen) bool) {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(time.Millisecond) {
			mu.Lock()
			ok := done(log)
			mu.Unlock()
			if ok {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("no %s", what)
			}
		}
	}
	until("frame before the held one", func(l []seen) bool { return len(l) > 0 && l[len(l)-1].count+1 >= held })
	before := s.Gen()
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	if err := s.Play(); err != nil {
		t.Fatal(err)
	}
	played.Store(true)
	release()
	frameInto(t, s, &dst)
	if got := syntheticCount(&dst); got <= held {
		t.Fatalf("after Play FrameInto returned frame %d; frame %d was taken before Pause", got, held)
	}
	until("frame of the new generation at the callback", func(l []seen) bool {
		return len(l) > 0 && l[len(l)-1].afterPlay && l[len(l)-1].gen != before
	})
	mu.Lock()
	defer mu.Unlock()
	for _, f := range log {
		if f.afterPlay && (f.gen == before || f.count <= held) {
			t.Fatalf("after Play the callback got frame %d of generation %d; frame %d was taken before Pause, in generation %d", f.count, f.gen, held, before)
		}
	}
}

// Only a synthetic session has a synthetic camera. Its calls on any other
// session's, which is nil, do nothing.
func TestOnlyASyntheticSessionHasASyntheticCamera(t *testing.T) {
	s, statuses := pipeSession(t, new(testCapture), Mode{"video0", "YUYV", 640, 480})
	if s.Synthetic() != nil {
		t.Fatal("a camera session has a synthetic camera")
	}
	waitFor(t, statuses, ntmediabox.Playing)
	s.Synthetic().Interrupt(InterruptedByAnotherApp)
	s.Synthetic().EndInterruption()
	s.Synthetic().Fail(nil)
	time.Sleep(100 * time.Millisecond)
	if s.State() != ntmediabox.Playing || s.Interruption() != NotInterrupted {
		t.Fatalf("a camera session after nil synthetic calls: %v, %v", s.State(), s.Interruption())
	}
}
