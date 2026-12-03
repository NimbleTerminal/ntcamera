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

// In an app, the capture code learns the interface orientation from the
// main queue without being asked twice.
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

// liveSession starts an upright session on d and shows its frames. It fails
// the test on a failed status.
type liveSession struct {
	*Session
	mode     Mode
	latest   atomic.Pointer[ntmediabox.Frame]
	frames   atomic.Int64
	failures chan error
	states   chan ntmediabox.Status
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
	l := &liveSession{mode: mode, failures: make(chan error, 1), states: make(chan ntmediabox.Status, 64)}
	l.Session, err = StartSessionWithOptions(WorkerConfig{}, mode, opts, func(status ntmediabox.Status) {
		select {
		case l.states <- status:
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
// upright: portrait in a portrait interface and landscape in a landscape
// one, by the same turn AVFoundation's rotation coordinator gives for
// horizon-level capture. Frames keep coming through each rotation. The
// frames are on screen, so the person can see they are upright, and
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
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	mirror := d.Position == PositionFront
	l := startLive(t, ctx, d.ID, SessionOptions{Output: image.Pt(720, 720), Upright: true, Mirror: mirror}, image.Pt(1280, 720))
	if _, ok := l.waitFrame(t, ctx, firstFrame, func(image.Point) bool { return true }); !ok {
		t.Fatal("no frame")
	}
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
		portrait := step.orientation == interfacePortrait
		size, ok := l.waitFrame(t, ctx, 3*time.Second, func(size image.Point) bool { return (size.Y > size.X) == portrait })
		if !ok {
			t.Errorf("interface %d: no frame of the right shape within 3 s", step.orientation)
			continue
		}
		turns := uprightTurns(d.Position, step.orientation)
		coordinator := "unavailable"
		// Held upright, the interface follows the device, so the
		// coordinator's horizon-level angle is the turn that makes it upright.
		time.Sleep(time.Second)
		if angle, ok := ioscheck.HorizonAngle(d.ID); ok {
			coordinator = fmt.Sprintf("%d°", angle)
			if angle != 90*turns {
				t.Errorf("interface %d: %d quarter turns, rotation coordinator %d°", step.orientation, turns, angle)
			}
		}
		t.Logf("interface %d: frame %dx%d after %v, %d frames since turning, %d quarter turns, coordinator %s",
			step.orientation, size.X, size.Y, time.Since(turned).Round(time.Millisecond), l.frames.Load()-before, turns, coordinator)
	}
	if state := l.State(); state != ntmediabox.Playing {
		t.Fatalf("state %v after the rotations", state)
	}
}

// After Pause and after Stop the capture session is not running, by
// AVFoundation's own notices. Log how long each takes, and give the person
// time to see the camera indicator go out.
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
	if n := ioscheck.RunningSessions(); n != 1 {
		t.Fatalf("%d capture sessions running while frames arrive", n)
	}
	report := func(name string, want ntmediabox.State, call func() error) {
		t.Helper()
		start := time.Now()
		if err := call(); err != nil {
			t.Fatal(err)
		}
		for {
			select {
			case s := <-l.states:
				if s.Gen != l.Gen() || s.State != want {
					continue
				}
			case err := <-l.failures:
				t.Fatal(err)
			case <-ctx.Done():
				t.Fatalf("%s: no %v status: %v", name, want, ctx.Err())
			}
			break
		}
		reported := time.Since(start)
		running := ioscheck.RunningSessions()
		for running != 0 && time.Since(start) < 2*time.Second {
			time.Sleep(5 * time.Millisecond)
			running = ioscheck.RunningSessions()
		}
		if running != 0 {
			t.Fatalf("%s: %d capture sessions still running 2 s later", name, running)
		}
		t.Logf("%s: %v reported after %v; AVFoundation had stopped by %v", name, want, reported.Round(time.Millisecond), time.Since(start).Round(time.Millisecond))
		ioscheck.ClearFrame()
		ioscheck.Display(name + ": the camera indicator should go out within a few seconds.")
		time.Sleep(4 * time.Second)
	}
	report("Pause", ntmediabox.Paused, l.Pause)
	if err := l.Play(); err != nil {
		t.Fatal(err)
	}
	if _, ok := l.waitFrame(t, ctx, 10*time.Second, func(image.Point) bool { return true }); !ok {
		t.Fatal("no frame after Play")
	}
	report("Stop", ntmediabox.Idle, l.Stop)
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
	for i, step := range steps {
		t.Logf("step %d: %s", i+1, step.text)
		for left := step.wait; left > 0; left -= time.Second {
			ioscheck.Display(fmt.Sprintf("Step %d of %d, %d s left:\n%s", i+1, len(steps), int(left/time.Second), step.text))
			before := l.frames.Load()
			select {
			case err := <-l.failures:
				t.Logf("failed: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(time.Second):
			}
			t.Logf("  state %v, %d frames in the last second, %d capture sessions running, interface %d",
				l.State(), l.frames.Load()-before, ioscheck.RunningSessions(), ioscheck.InterfaceOrientation())
		}
	}
	ioscheck.Display("Checking that frames come back by themselves…")
	if _, ok := l.waitFrame(t, ctx, 10*time.Second, func(image.Point) bool { return true }); ok {
		before := l.frames.Load()
		time.Sleep(time.Second)
		if l.frames.Load() > before {
			t.Logf("frames returned without Play; state %v", l.State())
			return
		}
	}
	state, failure := l.State(), l.Failure()
	t.Logf("no frames 10 s after the app was alone again; state %v, failure %v", state, failure)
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
	if _, ok := l.waitFrame(t, ctx, 10*time.Second, func(image.Point) bool { return true }); !ok {
		t.Fatalf("no frames after %s either", how)
	}
	t.Logf("frames returned after %s", how)
}
