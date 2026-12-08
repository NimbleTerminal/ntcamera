package ntcamera

import (
	"image"
	"sync/atomic"
	"testing"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

// avFrames keeps, for each frame it delivers, the numbers behind it: the
// buffer's size and pixel format, the connection's turn, the coordinator's
// angles, the interface orientation, and the turn it gave and from where.
func TestAVFramesCaptureInfo(t *testing.T) {
	f := &avFrames{width: 1280, height: 720, upright: true, position: PositionFront}
	if _, ok := f.captureInfo(); ok {
		t.Fatal("information before any frame")
	}
	buf, l := bgraBuffer(9, 16, 4, 1)
	l.orientation, l.horizon, l.relative, l.rotation = interfacePortrait, angle(-360), angle(0), 90
	r := &reader{t: t, buf: buf}
	if _, _, _, err := f.frame(l, r.read, 64, 64); err != nil {
		t.Fatal(err)
	}
	info, ok := f.captureInfo()
	want := CaptureInfo{
		Buffer: image.Pt(9, 16), PixelFormat: "BGRA", ConnectionRotation: 90,
		HorizonAngle: 0, InterfaceAngle: 0, Interface: 1, QuarterTurns: 3, TurnSource: TurnInterfaceAngle,
	}
	if !ok || info != want {
		t.Fatalf("%+v, %v; want %+v", info, ok, want)
	}
	// No angle read reads -1, one that is not a finite number -2; a frame
	// that is not upright says so.
	f = &avFrames{width: 1280, height: 720}
	l.rotation, l.horizon, l.relative = 0, avAngle{}, angle(avRotationNotFinite)
	if _, _, _, err := f.frame(l, r.read, 64, 64); err != nil {
		t.Fatal(err)
	}
	info, _ = f.captureInfo()
	if info.HorizonAngle != -1 || info.InterfaceAngle != -2 || info.QuarterTurns != 0 || info.TurnSource != TurnNone {
		t.Fatalf("%+v", info)
	}
	// A buffer that cannot be read, or a dropped frame, leaves the last.
	bad := l
	bad.format = 0x34323066
	if _, _, _, err := f.frame(bad, r.read, 64, 64); err == nil {
		t.Fatal("accepted a 420f buffer")
	}
	if again, _ := f.captureInfo(); again != info {
		t.Fatalf("a rejected buffer changed the information to %+v", again)
	}
	// An interface angle too far from a quarter turn is reported as read,
	// and the table, not it, is the source.
	f = &avFrames{width: 1280, height: 720, upright: true, position: PositionFront}
	l.orientation, l.horizon, l.relative = interfacePortrait, angle(90), angle(45)
	if _, _, _, err := f.frame(l, r.read, 64, 64); err != nil {
		t.Fatal(err)
	}
	if info, _ := f.captureInfo(); info.InterfaceAngle != 45 || info.TurnSource != TurnTable || info.QuarterTurns != 1 {
		t.Fatalf("a rejected angle: %+v", info)
	}
	// An external camera's angles are reported as read, its frames not
	// turned.
	f = &avFrames{width: 1280, height: 720, upright: true, position: PositionExternal}
	l.horizon, l.relative = angle(0), angle(0)
	if _, _, _, err := f.frame(l, r.read, 64, 64); err != nil {
		t.Fatal(err)
	}
	if info, _ := f.captureInfo(); info.InterfaceAngle != 0 || info.HorizonAngle != 0 || info.TurnSource != TurnNone || info.QuarterTurns != 0 {
		t.Fatalf("an external camera: %+v", info)
	}
}

// A session reads the numbers behind its latest frame from a backend in
// its process, and has none before the first frame or from another backend.
func TestSessionCaptureInfo(t *testing.T) {
	cam := new(avScript)
	buf, l := bgraBuffer(12, 9, 0, 1)
	cam.add(buf, l)
	frames := make(chan ntmediabox.Frame, 4)
	session, statuses := pipeSessionWith(t, cam, Mode{"camera", "BGRA", 16, 9}, SessionOptions{Output: image.Pt(64, 64)}, func(f ntmediabox.Frame) {
		select {
		case frames <- f:
		default:
		}
	})
	waitFor(t, statuses, ntmediabox.Playing)
	receive(t, frames)
	info, ok := session.CaptureInfo()
	if !ok || info.Buffer != image.Pt(12, 9) || info.PixelFormat != "BGRA" || info.TurnSource != TurnNone {
		t.Fatalf("%+v, %v", info, ok)
	}
	other, statuses := pipeSessionWith(t, new(testCapture), Mode{"video0", "YUYV", 640, 480}, SessionOptions{}, nil)
	waitFor(t, statuses, ntmediabox.Playing)
	if info, ok := other.CaptureInfo(); ok {
		t.Fatalf("a backend that keeps no numbers gave %+v", info)
	}
}

func (c *avScript) captureInfo() (CaptureInfo, bool) { return c.frames.captureInfo() }

func (c *stallingCamera) captureInfo() (CaptureInfo, bool) { return c.frames.captureInfo() }

// Frames whose numbers do not change allocate nothing for CaptureInfo,
// neither in avFrames nor on the way to the session.
func TestCaptureInfoAllocatesNothingPerFrame(t *testing.T) {
	cam := new(avScript)
	buf, l := bgraBuffer(16, 9, 0, 1)
	l.orientation, l.relative = interfacePortrait, angle(90)
	cam.add(buf, l)
	if err := cam.Start("BGRA", 16, 9); err != nil {
		t.Fatal(err)
	}
	cam.frames.upright, cam.frames.position = true, PositionBack
	d := &decoder{camera: cam, signals: new(backendSignals)}
	step := func() {
		if pix, _, _, err := cam.Frame(64, 64); err != nil || pix == nil {
			t.Fatalf("no frame: %v", err)
		}
		d.inform()
	}
	step()
	if allocs := testing.AllocsPerRun(100, step); allocs != 0 {
		t.Fatalf("%v allocations a frame", allocs)
	}
	if _, ok := (&Session{signals: d.signals}).CaptureInfo(); !ok {
		t.Fatal("no information after frames")
	}
}

// An angle not read and one that is not a finite number read differently.
func TestCaptureInfoAngleThatIsNotFinite(t *testing.T) {
	f := &avFrames{width: 16, height: 9, upright: true, position: PositionBack}
	buf, l := bgraBuffer(16, 9, 0, 1)
	l.horizon, l.relative = avAngle{}, angle(avRotationNotFinite)
	r := &reader{t: t, buf: buf}
	if _, _, _, err := f.frame(l, r.read, 64, 64); err != nil {
		t.Fatal(err)
	}
	if info, _ := f.captureInfo(); info.HorizonAngle == info.InterfaceAngle {
		t.Fatalf("none read and not finite both read %d", info.HorizonAngle)
	}
}

// stallingCamera is avScript with no frame while stalled.
type stallingCamera struct {
	avScript
	stalled atomic.Bool
}

func (c *stallingCamera) Frame(boxW, boxH int) ([]byte, int, int, error) {
	if c.stalled.Load() {
		return nil, 0, 0, nil
	}
	return c.avScript.Frame(boxW, boxH)
}

// After Pause, Stop or Reconfigure a session reports no CaptureInfo until a
// frame of the new run arrives.
func TestSessionCaptureInfoAfterPauseStopAndReconfigure(t *testing.T) {
	cam := new(stallingCamera)
	buf, l := bgraBuffer(12, 9, 0, 1)
	cam.add(buf, l)
	frames := make(chan ntmediabox.Frame, 64)
	session, statuses := pipeSessionWith(t, cam, Mode{"camera", "BGRA", 16, 9}, SessionOptions{Output: image.Pt(64, 64)}, func(f ntmediabox.Frame) {
		select {
		case frames <- f:
		default:
		}
	})
	fresh := func(what string) {
		t.Helper()
		for len(frames) > 0 {
			<-frames
		}
		receive(t, frames)
		if _, ok := session.CaptureInfo(); !ok {
			t.Fatalf("no information after a frame %s", what)
		}
	}
	gone := func(what string) {
		t.Helper()
		if info, ok := session.CaptureInfo(); ok {
			t.Fatalf("information %+v %s", info, what)
		}
	}
	waitFor(t, statuses, ntmediabox.Playing)
	fresh("at the start")
	if err := session.Pause(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Paused)
	gone("after Pause")
	if err := session.Play(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Playing)
	fresh("after Play")
	if err := session.Stop(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Idle)
	gone("after Stop")
	if err := session.Reconfigure("BGRA", 16, 9); err != nil {
		t.Fatal(err)
	}
	if err := session.Play(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Playing)
	fresh("after Reconfigure and Play")
	cam.stalled.Store(true)
	if err := session.Reconfigure("BGRA", 16, 9); err != nil {
		t.Fatal(err)
	}
	for s := settled(t, session, statuses); s.State != ntmediabox.Playing; s = settled(t, session, statuses) {
	}
	gone("after Reconfigure, before a frame")
	cam.stalled.Store(false)
	fresh("after Reconfigure")
}

// gatedCamera is avScript whose next frame, once the test arms it, waits
// inside Frame until the test lets it go: Serve is then busy with that
// frame while the host sends a command, and delivers it after the command
// has returned on the host and before the backend has handled it.
type gatedCamera struct {
	avScript
	armed  atomic.Bool
	inside chan struct{}
	gate   chan struct{}
}

func newGatedCamera() *gatedCamera {
	c := &gatedCamera{inside: make(chan struct{}, 1), gate: make(chan struct{})}
	buf, l := bgraBuffer(12, 9, 0, 1)
	c.add(buf, l)
	return c
}

func (c *gatedCamera) Frame(boxW, boxH int) ([]byte, int, int, error) {
	if c.armed.CompareAndSwap(true, false) {
		c.inside <- struct{}{}
		<-c.gate
	}
	return c.avScript.Frame(boxW, boxH)
}

// hold arms the camera and waits until Serve is inside Frame.
func (c *gatedCamera) hold(t *testing.T) {
	t.Helper()
	c.armed.Store(true)
	receive(t, c.inside)
}

// A frame the backend took before it handled the host's latest command
// does not bring CaptureInfo back: not after Pause and the Play that
// follows it, nor after Reconfigure, until a frame taken since arrives.
// The backend is held inside a frame while the commands return on the
// host, then held again while it sends that frame, so it cannot handle
// them meanwhile.
func TestCaptureInfoIgnoresAFrameFromBeforeACommand(t *testing.T) {
	for _, step := range []struct {
		name     string
		commands func(*Session) error
	}{
		{"Pause and Play", func(s *Session) error {
			if err := s.Pause(); err != nil {
				return err
			}
			return s.Play()
		}},
		{"Reconfigure", func(s *Session) error { return s.Reconfigure("BGRA", 16, 9) }},
	} {
		t.Run(step.name, func(t *testing.T) {
			cam := newGatedCamera()
			frames := make(chan ntmediabox.Frame, 64)
			session, _, backend, statuses := holdingSessionWith(t, cam, Mode{"camera", "BGRA", 16, 9}, SessionOptions{Output: image.Pt(64, 64)}, func(f ntmediabox.Frame) {
				select {
				case frames <- f:
				default:
				}
			})
			waitFor(t, statuses, ntmediabox.Playing)
			receive(t, frames)
			if _, ok := session.CaptureInfo(); !ok {
				t.Fatal("no information after the first frame")
			}
			cam.hold(t) // Serve is inside Frame
			if err := step.commands(session); err != nil {
				t.Fatal(err)
			}
			release := backend.hold()
			close(cam.gate)
			receive(t, backend.waiting) // the late frame is taken, and held on its way
			if info, ok := session.CaptureInfo(); ok {
				release()
				t.Fatalf("after %s returned, a frame from before gave %+v", step.name, info)
			}
			release()
			for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
				if _, ok := session.CaptureInfo(); ok {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("no information from the frames after %s", step.name)
				}
			}
		})
	}
}

// The pixel format is written as its four characters even when the first
// or last of them is a quote.
func TestCaptureInfoPixelFormatWithAQuote(t *testing.T) {
	var f avFrames
	_, l := bgraBuffer(4, 4, 0, 1)
	l.format = uint32('\'')<<24 | uint32('A')<<16 | uint32('B')<<8 | uint32('\'')
	f.inform(l, 0, turnNone)
	if info, _ := f.captureInfo(); info.PixelFormat != "'AB'" {
		t.Fatalf("pixel format %q, want %q", info.PixelFormat, "'AB'")
	}
	l.format = 0x00000001
	f.inform(l, 0, turnNone)
	if info, _ := f.captureInfo(); info.PixelFormat != "0x00000001" {
		t.Fatalf("pixel format %q", info.PixelFormat)
	}
}

// An upright frame from a camera that does not turn with the screen comes
// before the interface orientation has been read, which reads -1.
func TestCaptureInfoInterfaceNotYetRead(t *testing.T) {
	f := &avFrames{width: 16, height: 9, upright: true, position: PositionExternal}
	buf, l := bgraBuffer(16, 9, 0, 1)
	l.orientation = interfacePending
	r := &reader{t: t, buf: buf}
	if _, _, _, err := f.frame(l, r.read, 64, 64); err != nil {
		t.Fatal(err)
	}
	if info, ok := f.captureInfo(); !ok || info.Interface != -1 || info.TurnSource != TurnNone {
		t.Fatalf("%+v, %v", info, ok)
	}
}

// The synthetic camera reports what an external camera's frames would: its
// buffer at the mode's size in BGRA, not turned, with no angles read. It
// keeps nothing across a pause and follows a new mode.
func TestSyntheticSessionCaptureInfo(t *testing.T) {
	frames := make(chan ntmediabox.Frame, 64)
	s, err := StartSyntheticSession(Mode{SyntheticDevice, "BGRA", 64, 48}, SessionOptions{Upright: true}, nil, func(f ntmediabox.Frame) {
		select {
		case frames <- f:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	next := func() {
		t.Helper()
		for len(frames) > 0 {
			<-frames
		}
		for f := receive(t, frames); f.Gen != s.Gen(); f = receive(t, frames) {
		}
	}
	next()
	want := CaptureInfo{Buffer: image.Pt(64, 48), PixelFormat: "BGRA", InterfaceAngle: -1, HorizonAngle: -1, TurnSource: TurnNone}
	if info, ok := s.CaptureInfo(); !ok || info != want {
		t.Fatalf("%+v, %v; want %+v", info, ok, want)
	}
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	if info, ok := s.CaptureInfo(); ok {
		t.Fatalf("after Pause: %+v", info)
	}
	if err := s.Play(); err != nil {
		t.Fatal(err)
	}
	if err := s.Reconfigure("BGRA", 32, 24); err != nil {
		t.Fatal(err)
	}
	next()
	want.Buffer = image.Pt(32, 24)
	if info, ok := s.CaptureInfo(); !ok || info != want {
		t.Fatalf("after Reconfigure: %+v, %v; want %+v", info, ok, want)
	}
}
