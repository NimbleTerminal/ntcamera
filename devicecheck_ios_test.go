//go:build ios && cgo && ntcamera_avfoundation && ntcamera_devicecheck

package ntcamera

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"nimbleterminal.dev/ntcamera/internal/ioscheck"
	"nimbleterminal.dev/ntcamera/internal/pausecheck"
	"nimbleterminal.dev/ntmediabox"
)

func TestMain(m *testing.M) {
	go func() {
		<-ioscheck.Ready()
		docs := filepath.Join(os.Getenv("HOME"), "Documents")
		id := os.Getenv("NTCAMERA_CHECK_ID")
		if id == "" || filepath.Base(id) != id {
			ioscheck.Display("Launch Camera Check with the device runner.")
			return
		}
		prefix := filepath.Join(docs, "check-"+id)
		log, err := os.Create(prefix + ".log")
		if err != nil {
			ioscheck.Display(err.Error())
			return
		}
		os.Stdout = log
		// Scene and capture session events go to the log as they happen.
		start := time.Now()
		go func() {
			for e := range ioscheck.Events() {
				fmt.Fprintf(log, "    event at %v: %s\n", e.At.Sub(start).Round(time.Millisecond), e.Text)
			}
		}()
		flag.Set("test.v", "true")
		run := os.Getenv("NTCAMERA_CHECK_RUN")
		if run == "" {
			run = "^TestIOS"
		}
		flag.Set("test.run", run)
		ioscheck.Display("Checking camera discovery and live capture…")
		code := m.Run()
		log.Close()
		result := "PASS"
		if code != 0 {
			result = "FAIL"
		}
		// The runner polls this file while the app remains open for visual inspection.
		err = os.WriteFile(prefix+".tmp", []byte(result+"\n"), 0600)
		if err == nil {
			err = os.Rename(prefix+".tmp", prefix+".result")
		}
		if err != nil {
			ioscheck.Display(err.Error())
			return
		}
		ioscheck.Display(result + " — you can close Camera Check.")
	}()
	ioscheck.Run()
}

func TestIOSAppSwitch(t *testing.T) {
	if os.Getenv("NTCAMERA_CHECK_SWITCH") != "1" {
		t.Skip("manual app-switch check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	wait := func(event <-chan struct{}, name string) {
		t.Helper()
		select {
		case <-event:
			t.Log(name)
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", name, ctx.Err())
		}
	}
	// Discard notifications from launching the app or an earlier consent prompt.
	select {
	case <-ioscheck.Foreground():
	default:
	}
	select {
	case <-ioscheck.Background():
	default:
	}
	checkIOSCapture(t, ctx, func() {
		ioscheck.Display("Live frames received. Swipe Home, wait three seconds, then reopen Camera Check.")
		wait(ioscheck.Background(), "entered background")
	}, func() {
		wait(ioscheck.Foreground(), "returned to foreground")
	})
}

// In an app, the capture code's orientation reader, the one each camera's
// upright frames read, learns the interface orientation from the main
// queue without being asked twice. This reads it through a reader with no
// camera, so it needs none.
func TestIOSInterfaceOrientationKnown(t *testing.T) {
	want := ioscheck.InterfaceOrientation()
	if want == 0 {
		t.Fatal("the check scene has no interface orientation")
	}
	deadline := time.Now().Add(2 * time.Second)
	for currentInterfaceOrientation() != interfaceOrientation(want) {
		if time.Now().After(deadline) {
			t.Fatalf("capture reads interface orientation %d, the scene %d", currentInterfaceOrientation(), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Logf("interface orientation %d", want)
}

// liveSession is a session that shows its frames and records each status
// with whether the capture session was running when it arrived.
type liveSession struct {
	*Session
	mode     Mode
	latest   atomic.Pointer[ntmediabox.Frame]
	frames   atomic.Int64
	failures chan error
	reports  chan statusReport
	// watch times the first frame and, once told Play has returned,
	// counts the frames after it by generation. The frame callback feeds
	// it, with atomics only.
	watch *pausecheck.Watch
}

// statusReport is a status and whether AVFoundation's capture session was
// running at the moment the status reached the host.
type statusReport struct {
	ntmediabox.Status
	running bool
}

func startLive(t *testing.T, ctx context.Context, id string, opts SessionOptions, target image.Point) *liveSession {
	t.Helper()
	ranges, err := ListModes(ctx, WorkerConfig{}, id)
	if err != nil {
		t.Fatal(err)
	}
	mode, ok := ChooseMode(id, ranges, target)
	if !ok {
		t.Fatal("no supported camera modes")
	}
	l := &liveSession{mode: mode, failures: make(chan error, 1), reports: make(chan statusReport, 64), watch: pausecheck.New()}
	l.Session, err = StartSessionWithOptions(WorkerConfig{}, mode, opts, func(status ntmediabox.Status) {
		select {
		case l.reports <- statusReport{status, ioscheck.LastSessionRunning()}:
		default:
		}
		if err := StatusError(status); err != nil {
			select {
			case l.failures <- err:
			default:
			}
		}
	}, func(f ntmediabox.Frame) {
		if f.Image == nil {
			return
		}
		// The callback can run before l.Session is set, so it reads the
		// session's Gen only through the watch, after Played. The watch
		// hashes the picture first, and holds the frame here when told to.
		l.watch.Frame(f)
		l.frames.Add(1)
		l.latest.Store(&f)
		ioscheck.ShowFrame(f.Image)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close(); ioscheck.ClearFrame() })
	t.Logf("capturing %dx%d from %q", mode.Width, mode.Height, id)
	return l
}

// firstFrame leaves time to answer the permission prompt, which appears
// with the first capture of a fresh install.
const firstFrame = 90 * time.Second

// newFrames waits up to limit for frames to arrive after the call.
func (l *liveSession) newFrames(t *testing.T, ctx context.Context, limit time.Duration) bool {
	t.Helper()
	before := l.frames.Load()
	deadline := time.After(limit)
	for l.frames.Load() == before {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-deadline:
			return false
		case <-time.After(20 * time.Millisecond):
		}
	}
	return true
}

// checkConnection fails unless the started session's video connection
// delivers the sensor's own buffer: not mirrored, not mirroring by itself,
// and on iOS 17 and later not rotated. The turn table and Mirror rely on it.
func checkConnection(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	mirrored, adjusts, rotation, ok := ioscheck.Connection()
	for !ok && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		mirrored, adjusts, rotation, ok = ioscheck.Connection()
	}
	if !ok {
		t.Fatal("no video connection reported for the started session")
	}
	t.Logf("video connection: mirrored %v, mirrors by itself %v, rotation %d", mirrored, adjusts, rotation)
	if mirrored || adjusts || rotation > 0 {
		t.Fatal("the video connection does not deliver the sensor's own buffer")
	}
}

// waitFrame waits for a frame that passes ok.
func (l *liveSession) waitFrame(t *testing.T, ctx context.Context, limit time.Duration, ok func(image.Point) bool) (image.Point, bool) {
	t.Helper()
	deadline := time.After(limit)
	for {
		if f := l.latest.Load(); f != nil && f.Gen == l.Gen() && ok(f.Image.Bounds().Size()) {
			return f.Image.Bounds().Size(), true
		}
		select {
		case err := <-l.failures:
			t.Fatal(err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-deadline:
			return image.Point{}, false
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// Hold the device in each orientation in turn. Each frame must be turned
// upright for the interface, and the person says at each pose whether the
// picture on screen is upright. The log shows the turn and where it came
// from beside the table and AVFoundation's rotation coordinator angles. A frame's shape does not decide it: a
// camera whose buffers have the mode's shape gives portrait frames in a
// portrait interface, but one that delivers its buffers with their sides
// swapped gives landscape ones, so the shape and the buffer's size against
// the mode are logged instead. Frames keep coming through each rotation,
// mirrored for the front camera.
func TestIOSUpright(t *testing.T) {
	if os.Getenv("NTCAMERA_CHECK_ROTATE") != "1" {
		t.Skip("manual rotation check")
	}
	devices, err := ListDevices()
	if err != nil {
		t.Fatal(err)
	}
	for _, position := range []Position{PositionBack, PositionFront} {
		d, ok := FindDevice(devices, position)
		if !ok {
			t.Logf("no %v camera", position)
			continue
		}
		t.Run(position.String(), func(t *testing.T) { checkUpright(t, d) })
	}
}

func checkUpright(t *testing.T, d Device) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	mirror := d.Position == PositionFront
	// The empty Output is a square whose side is the mode's longer side,
	// so a buffer no larger than the mode arrives whole, whichever way it
	// is turned, and the frame gives its size.
	l := startLive(t, ctx, d.ID, SessionOptions{Upright: true, Mirror: mirror}, image.Pt(1280, 720))
	if _, ok := l.waitFrame(t, ctx, firstFrame, func(image.Point) bool { return true }); !ok {
		t.Fatal("no frame")
	}
	checkConnection(t)
	look := "upright"
	if mirror {
		look = "upright and mirrored, like a mirror"
	}
	steps := []struct {
		text        string
		orientation interfaceOrientation
	}{
		{"Hold the device upright in portrait, not flat.", interfacePortrait},
		{"Turn the device so its top is on the left.", interfaceLandscapeRight},
		{"Turn the device so its top is on the right.", interfaceLandscapeLeft},
		{"Turn the device back to portrait, watching the picture as it turns.", interfacePortrait},
	}
	handChecked := false
	for _, step := range steps {
		ioscheck.Display(fmt.Sprintf("%v camera: %s\nThe picture should look %s.", d.Position, step.text, look))
		for interfaceOrientation(ioscheck.InterfaceOrientation()) != step.orientation {
			select {
			case err := <-l.failures:
				t.Fatal(err)
			case <-ctx.Done():
				t.Fatalf("waiting for interface orientation %d: %v", step.orientation, ctx.Err())
			case <-time.After(100 * time.Millisecond):
			}
		}
		turned := time.Now()
		before := l.frames.Load()
		// The first frame after the turn may have been sampled before it.
		size, ok := l.waitFrame(t, ctx, 3*time.Second, func(image.Point) bool { return l.frames.Load() >= before+2 })
		if !ok {
			t.Errorf("interface %d: no frame within 3 s", step.orientation)
			continue
		}
		// The turn the capture code gives, by its own rule from the same
		// inputs: the coordinator's angle for the interface where there is
		// a usable one (iOS 27 and later), else the table. The quarter
		// turns applied to the buffer are that, less the connection's own.
		table := uprightTurns(d.Position, step.orientation)
		var relative avAngle
		forInterface := "unavailable"
		if a, ok := ioscheck.InterfaceAngle(d.ID, int(step.orientation)); ok {
			forInterface = fmt.Sprintf("%d°", a)
			relative = avAngle{degrees: a, read: true}
		}
		turns, source, _ := (&avFrames{upright: true, position: d.Position}).quarterTurns(avLayout{orientation: step.orientation, relative: relative})
		from := map[turnSource]string{turnInterfaceAngle: "the coordinator's angle for the interface", turnTable: "the table"}[source]
		if _, _, rotation, ok := ioscheck.Connection(); ok && rotation > 0 {
			turns = (turns - rotation/90%4 + 4) % 4
		}
		buffer := size
		if turns%2 == 1 {
			buffer = image.Pt(size.Y, size.X)
		}
		portrait := step.orientation == interfacePortrait || step.orientation == interfacePortraitUpsideDown
		shape := "the interface's shape"
		switch {
		case size.X == size.Y:
			shape = "square"
		case (size.Y > size.X) != portrait:
			shape = "not the interface's shape: the buffer's sides are swapped against the mode"
		}
		// Held upright, the interface follows the device, so the
		// coordinator's horizon-level angle should match its angle for the
		// interface. Either may differ from the table, which assumes how
		// the camera is mounted; the person's answer decides. The horizon
		// angle is logged only: it never sets the turn.
		horizon := "unavailable"
		time.Sleep(time.Second)
		if a, ok := ioscheck.HorizonAngle(d.ID); ok {
			horizon = fmt.Sprintf("%d°", a)
		}
		t.Logf("interface %d: frame %dx%d after %v, %d frames since turning; %d quarter turns applied, from %s (table %d, coordinator horizon-level %s, for the interface %s); from a %dx%d buffer (fitted into the box) for the %dx%d mode; %s",
			step.orientation, size.X, size.Y, time.Since(turned).Round(time.Millisecond), l.frames.Load()-before, turns, from, table, horizon, forInterface,
			buffer.X, buffer.Y, l.mode.Width, l.mode.Height, shape)
		if info, ok := l.CaptureInfo(); ok {
			t.Logf("interface %d: capture %+v", step.orientation, info)
		}
		checkLooksUpright(t, ctx, d.Position, step.orientation, size)
		if step.orientation == interfacePortrait && !handChecked {
			handChecked = true
			checkHand(t, ctx, d.Position)
		}
	}
	if state := l.State(); state != ntmediabox.Playing {
		t.Fatalf("state %v after the rotations", state)
	}
}

// checkLooksUpright asks the person whether the picture on screen is
// upright. Their answer decides it, not the frame's shape.
func checkLooksUpright(t *testing.T, ctx context.Context, position Position, orientation interfaceOrientation, size image.Point) {
	t.Helper()
	select {
	case <-ioscheck.Taps():
	default:
	}
	ioscheck.Display(fmt.Sprintf("%v camera: is the picture upright?\nTap the right half of the screen for yes, the left half for no.", position))
	select {
	case side := <-ioscheck.Taps():
		if side != "right" {
			t.Errorf("interface %d: the person says the %dx%d picture is not upright", orientation, size.X, size.Y)
			return
		}
		t.Logf("interface %d: the person says the %dx%d picture is upright", orientation, size.X, size.Y)
	case <-time.After(time.Minute):
		t.Errorf("interface %d: no answer within a minute whether the picture is upright", orientation)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

// checkHand catches a mirrored or wrongly turned picture, which the rotation
// coordinator cannot: it gives an angle, not a side. The person puts a hand
// on their right and taps the side of the screen where it appears. Both
// cameras should show it on the right: the back camera as others see the
// scene, and the front camera, mirrored, as a mirror shows it.
func checkHand(t *testing.T, ctx context.Context, position Position) {
	t.Helper()
	select {
	case <-ioscheck.Taps():
	default:
	}
	text := "Hold the device in your left hand and hold your right hand out in front of the camera, to the right."
	if position == PositionFront {
		text = "Raise your right hand beside your face."
	}
	ioscheck.Display(text + "\nThen tap the side of the screen where your hand appears in the picture.")
	select {
	case side := <-ioscheck.Taps():
		t.Logf("%v camera: the right hand appears on the %s", position, side)
		if side != "right" {
			t.Errorf("%v camera: the right hand appears on the left; the picture is mirrored the wrong way", position)
		}
	case <-time.After(time.Minute):
		t.Errorf("%v camera: no tap within a minute", position)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

// After Pause and after Stop the capture session has stopped before the
// status reaches the host: the session itself says it is not running when
// the Paused or Idle status arrives. Log how long each takes, and give the
// person time to see the camera indicator go out. Between them, check the
// Play after the Pause, then Pause and Play again with a frame held across
// them (see checkAfterPlay). Pictures are compared by hashes kept in
// memory only; the log has counts, never a hash or a picture.
func TestIOSStopsCapture(t *testing.T) {
	if os.Getenv("NTCAMERA_TEST_CAMERA") != "1" {
		t.Skip("requires a physical camera and user consent")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	l := startLive(t, ctx, "default", SessionOptions{}, image.Pt(640, 480))
	if _, ok := l.waitFrame(t, ctx, firstFrame, func(image.Point) bool { return true }); !ok {
		t.Fatal("no frame")
	}
	first, _ := l.watch.FirstFrame()
	t.Logf("first frame %v after the session started", first.Round(time.Millisecond))
	checkConnection(t)
	if n := ioscheck.RunningSessions(); n != 1 || !ioscheck.LastSessionRunning() {
		t.Fatalf("while frames arrive: %d capture sessions running by AVFoundation's notices, the last one running %v", n, ioscheck.LastSessionRunning())
	}
	report := func(name string, want ntmediabox.State, call func() error) {
		t.Helper()
		for len(l.reports) > 0 {
			<-l.reports
		}
		start := time.Now()
		if err := call(); err != nil {
			t.Fatal(err)
		}
		var r statusReport
	wait:
		for {
			select {
			case r = <-l.reports:
				if r.Gen == l.Gen() && r.State == want {
					break wait
				}
			case err := <-l.failures:
				t.Fatal(err)
			case <-ctx.Done():
				t.Fatalf("%s: no %v status: %v", name, want, ctx.Err())
			}
		}
		reported := time.Since(start)
		if r.running {
			t.Fatalf("%s: the capture session was still running when %v reached the host", name, want)
		}
		for ioscheck.RunningSessions() != 0 && time.Since(start) < 2*time.Second {
			time.Sleep(5 * time.Millisecond)
		}
		t.Logf("%s: %v reached the host after %v with the capture session already stopped; AVFoundation's stop notice by %v",
			name, want, reported.Round(time.Millisecond), time.Since(start).Round(time.Millisecond))
		ioscheck.ClearFrame()
		ioscheck.Display(name + ": the camera indicator should go out within a few seconds.")
		time.Sleep(4 * time.Second)
	}
	// FrameInto keeps frames from its first call on, so call it before the
	// Pause for it to have frames to give after Play.
	if _, err := l.FrameInto(new(image.RGBA)); err != nil {
		t.Fatal(err)
	}

	// A real stop and start, with a second of pictures kept before it.
	// The stream runs two seconds first, so frames a camera gives at the
	// start of a stream are not kept as from before the Pause.
	l.pause(t, ctx, 2*time.Second)
	c := l.watch.Cycle()
	l.pause(t, ctx, time.Second)
	before := l.Gen()
	c.Pausing()
	report("Pause", ntmediabox.Paused, l.Pause)
	if err := l.Play(); err != nil {
		t.Fatal(err)
	}
	// Session.Gen is an atomic read of the client's generation, so the
	// frame callback may call it; l.Session is set by now.
	c.Played(before, l.Session.Gen)
	deadline := time.Now().Add(10 * time.Second)
	stopInto := l.pollFrameInto(c)
	playing := pausecheck.WaitState(l.State, ntmediabox.Playing, 10*time.Second)
	t.Logf("Play: %s", playing.Describe("Play"))
	l.checkAfterPlay(t, ctx, "Play", c, deadline, stopInto)

	// A frame held in the frame callback across Pause and Play, so the
	// frame the capture code took before the Pause reaches the session
	// after Play has returned.
	ioscheck.Display("Pausing and playing with a frame held…")
	h := l.watch.Cycle()
	l.pause(t, ctx, time.Second)
	if err := h.HoldAcrossPausePlay(l.Session, 150*time.Millisecond, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(10 * time.Second)
	r := l.checkAfterPlay(t, ctx, "Held", h, deadline, l.pollFrameInto(h))
	t.Logf("Held: %s", r.Race())
	report("Stop", ntmediabox.Idle, l.Stop)
}

// pause waits d, unless the session fails or ctx ends first.
func (l *liveSession) pause(t *testing.T, ctx context.Context, d time.Duration) {
	t.Helper()
	select {
	case err := <-l.failures:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-time.After(d):
	}
}

// checkAfterPlay waits for the frames after the Play c was told of, until
// deadline for the first and a second after it, stops the FrameInto poll
// and checks what c saw: Play changed Gen; a frame came and the first was
// of Play's generation; the frame callback got no frame of another
// generation than the session's after Play returned; unless the camera
// repeated frames before the Pause, none whose picture is one from the
// second before it; and FrameInto gave at least one picture after Play,
// each one the callback got after Play and none from before the Pause.
// It logs the counts and timings under label.
func (l *liveSession) checkAfterPlay(t *testing.T, ctx context.Context, label string, c *pausecheck.Cycle, deadline time.Time, stopInto func() error) pausecheck.Result {
	t.Helper()
	wait := func(ch <-chan struct{}, limit time.Duration) {
		t.Helper()
		select {
		case <-ch:
		case err := <-l.failures:
			t.Fatal(err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(limit):
		}
	}
	wait(c.AfterPlay(), time.Until(deadline))
	select {
	case <-c.AfterPlay():
		wait(nil, time.Second)
	default:
	}
	intoErr := stopInto()
	// FrameInto's copy is made before the frame callback hashes the same
	// frame, so give the callback time to finish the last one polled.
	l.pause(t, ctx, 50*time.Millisecond)
	r := c.Result()
	t.Logf("%s: %v", label, r)
	t.Logf("%s: pictures: %s", label, r.Pictures())
	t.Logf("%s: %s", label, r.FrameInto())
	if err := r.Err(); err != nil {
		t.Errorf("%s: %v", label, err)
	}
	switch {
	case intoErr != nil:
		t.Errorf("%s: FrameInto after Play: %v", label, intoErr)
	case r.Given == 0:
		t.Errorf("%s: FrameInto gave no frame in the %v after Play returned", label, r.Since.Round(time.Millisecond))
	}
	return r
}

// pollFrameInto calls FrameInto every 5 ms until stop is called, which
// returns FrameInto's error if it gave one, and hands c each picture
// FrameInto gives, to be judged by its pixels alone. FrameInto's copy is
// byte-identical to the picture the frame callback got: the session
// copies the frame for FrameInto as delivered, after Mirror if set, and
// the callback hashes it before anything else touches it. The pictures
// are left in one of the poll's own, which is let go when the poll ends.
func (l *liveSession) pollFrameInto(c *pausecheck.Cycle) (stop func() error) {
	quit, result := make(chan struct{}), make(chan error, 1)
	go func() {
		var err error
		defer func() { result <- err }()
		var dst image.RGBA
		for {
			var got bool
			if got, err = l.FrameInto(&dst); err != nil {
				return
			}
			if got {
				c.Given(&dst)
			}
			select {
			case <-quit:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}()
	return func() error {
		close(quit)
		return <-result
	}
}

// A session capped at 10 frames a second delivers about 30 frames in three
// seconds, against what the same camera gives uncapped. That the frames
// over the cap are dropped before conversion is checked by unit tests; this
// checks the cap holds with a real camera. Run it in a lit room: a camera
// slowed by the dark below 10 frames a second fails it.
func TestIOSFrameRateCap(t *testing.T) {
	if os.Getenv("NTCAMERA_TEST_CAMERA") != "1" {
		t.Skip("requires a physical camera and user consent")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	count := func(rate float64) int64 {
		t.Helper()
		l := startLive(t, ctx, "default", SessionOptions{MaxFrameRate: rate}, image.Pt(640, 480))
		if _, ok := l.waitFrame(t, ctx, firstFrame, func(image.Point) bool { return true }); !ok {
			t.Fatal("no frame")
		}
		before := l.frames.Load()
		time.Sleep(3 * time.Second)
		n := l.frames.Load() - before
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		return n
	}
	free, capped := count(0), count(10)
	t.Logf("frames in 3 s: %d uncapped, %d capped at 10 a second", free, capped)
	if capped < 24 || capped > 32 {
		t.Errorf("capped at 10 a second: %d frames in 3 s, want 24 to 32", capped)
	}
	if free <= capped {
		t.Errorf("uncapped, %d frames in 3 s, not more than capped, %d", free, capped)
	}
}

// On an iPad, Split View, Slide Over and Stage Manager can take the camera
// from an app that stays visible. Log what a program sees, each second and
// at each scene and capture session event, through the steps the person
// takes; then check frames return once the app is alone again.
func TestIOSMultitasking(t *testing.T) {
	if os.Getenv("NTCAMERA_CHECK_MULTITASK") != "1" {
		t.Skip("manual multitasking check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	l := startLive(t, ctx, "default", SessionOptions{Upright: true}, image.Pt(640, 480))
	if _, ok := l.waitFrame(t, ctx, firstFrame, func(image.Point) bool { return true }); !ok {
		t.Fatal("no frame")
	}
	steps := []struct {
		text string
		wait time.Duration
	}{
		{"Put another app beside Camera Check in Split View, or over it in Slide Over or Stage Manager. Keep Camera Check visible.", 30 * time.Second},
		{"Tap inside the other app so it is the active one.", 20 * time.Second},
		{"Tap inside Camera Check.", 15 * time.Second},
		{"Close the other app or make Camera Check full screen again.", 25 * time.Second},
	}
	start := ioscheck.Interruptions()
	judged := 0 // whole seconds the interruption rows were checked
	for i, step := range steps {
		t.Logf("step %d: %s", i+1, step.text)
		for left := step.wait; left > 0; left -= time.Second {
			ioscheck.Display(fmt.Sprintf("Step %d of %d, %d s left:\n%s", i+1, len(steps), int(left/time.Second), step.text))
			before, count, wasInterrupted := l.frames.Load(), ioscheck.Interruptions(), ioscheck.Interrupted()
			select {
			case err := <-l.failures:
				t.Errorf("failed: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(time.Second):
			}
			frames, state, reported := l.frames.Load()-before, l.State(), l.Interruption()
			t.Logf("  state %v, %d frames in the last second, interrupted %v, session.Interruption %q, %d capture sessions running, interface %d",
				state, frames, ioscheck.Interrupted(), reported, ioscheck.RunningSessions(), ioscheck.InterfaceOrientation())
			// The documented table: interrupted for the whole second, the
			// session reads Playing, delivers no frames, bar one taken just
			// before the interruption, and says it is interrupted.
			if wasInterrupted && ioscheck.Interrupted() && ioscheck.Interruptions() == count {
				judged++
				if state != ntmediabox.Playing {
					t.Errorf("an interrupted session reads %v, not Playing", state)
				}
				if frames > 1 {
					t.Errorf("an interrupted session delivered %d frames in a second", frames)
				}
				if reported == NotInterrupted {
					t.Error("session.Interruption reads not interrupted while AVFoundation says it is")
				}
			}
		}
	}
	if ioscheck.Interruptions() == start {
		t.Log("iOS did not interrupt capture during the steps, so the interruption rows were not exercised")
	} else {
		t.Logf("iOS interrupted capture %d times; the interruption rows were checked for %d whole seconds",
			ioscheck.Interruptions()-start, judged)
	}
	if ioscheck.Interrupted() {
		t.Errorf("capture is still interrupted after the app was alone again; state %v", l.State())
	} else if reported := l.Interruption(); reported != NotInterrupted {
		t.Errorf("session.Interruption reads %q after the interruption ended", reported)
	}
	ioscheck.Display("Checking that frames come back by themselves…")
	if l.newFrames(t, ctx, 10*time.Second) {
		t.Logf("frames returned without Play; state %v", l.State())
		return
	}
	state, failure := l.State(), l.Failure()
	t.Errorf("no frames 10 s after the app was alone again; state %v, failure %v", state, failure)
	// A failed session needs its mode again; a paused one needs Play.
	restart, how := l.Play, "Play"
	if state == ntmediabox.Failed {
		restart, how = func() error { return l.Reconfigure(l.mode.Format, l.mode.Width, l.mode.Height) }, "Reconfigure"
		if errors.Is(failure, ErrDeviceUnavailable) {
			t.Log("the session had failed with ErrDeviceUnavailable")
		}
	}
	if err := restart(); err != nil {
		t.Fatal(err)
	}
	if !l.newFrames(t, ctx, 10*time.Second) {
		t.Fatalf("no frames after %s either", how)
	}
	t.Logf("frames returned after %s", how)
}
