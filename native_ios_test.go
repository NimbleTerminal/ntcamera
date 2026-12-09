//go:build ios && cgo && ntcamera_avfoundation

package ntcamera

import (
	"context"
	"errors"
	"image"
	"os"
	"testing"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

// Exercise the Swift discovery bridge without requesting camera permission.
// Run on a fresh install, with the permission not asked, it settles whether
// discovery lists cameras before the user is asked.
func TestIOSDiscovery(t *testing.T) {
	permission, err := CameraPermission()
	if err != nil {
		t.Fatal(err)
	}
	devices, err := ListDevices()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range devices {
		t.Logf("camera %q: %v", d.Name, d.Position)
	}
	// Listing neither asks nor answers for the user.
	if after, err := CameraPermission(); err != nil || after != permission {
		t.Fatalf("camera permission %v before listing, %v (%v) after", permission, after, err)
	}
	t.Logf("%d cameras listed with camera permission %v", len(devices), permission)
	switch {
	case inSimulator():
		t.Log("the Simulator has no camera, so this says nothing about discovery before permission")
	case len(devices) == 0 && permission == PermissionNotAsked:
		// Every iPhone and iPad has a camera.
		t.Fatal("no cameras listed on a device before the user was asked: discovery waits for permission here")
	case len(devices) == 0:
		t.Fatalf("no cameras listed on a device, with camera permission %v", permission)
	case permission == PermissionNotAsked:
		t.Logf("discovery before permission: %d cameras listed before the user was asked", len(devices))
	}
	if front, ok := FindDevice(devices, PositionFront); ok {
		t.Logf("front camera: %q", front.Name)
	}
	if _, err := ListModes(context.Background(), WorkerConfig{}, "ntcamera-nonexistent-device"); err == nil {
		t.Fatal("expected a discovery error for an unknown camera")
	}
}

// Exercise the local socket transport and session teardown without opening a camera.
func TestIOSPausedSession(t *testing.T) {
	mode := Mode{Device: "default", Format: "BGRA", Width: 640, Height: 480}
	paused := make(chan struct{}, 1)
	client, err := startHelper(WorkerConfig{}, mode, captureOptions{}, func(status ntmediabox.Status) {
		if status.State == ntmediabox.Paused {
			select {
			case paused <- struct{}{}:
			default:
			}
		}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	req, err := mode.OpenRequest(false)
	if err != nil {
		t.Fatal(err)
	}
	if err := initializeClient(client, image.Pt(320, 240), req); err != nil {
		t.Fatal(err)
	}
	for width := 320; width < 384; width++ {
		if err := client.Resize(width, 240); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-paused:
	case <-client.Dead():
		t.Fatalf("connection ended: %v", client.Err())
	case <-time.After(5 * time.Second):
		t.Fatal("no paused status")
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
}

// Set NTCAMERA_TEST_CAMERA=1 in a foreground app with NSCameraUsageDescription.
func TestIOSLiveCapture(t *testing.T) {
	if os.Getenv("NTCAMERA_TEST_CAMERA") != "1" {
		t.Skip("requires a physical camera and user consent")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	checkIOSCapture(t, ctx, nil, nil)
}

// Capture from the front camera in its mode nearest 1280x720, into a box
// so large that each frame comes at the size AVFoundation delivered its
// buffer, and log that size beside the mode's: a camera may deliver
// another. A buffer ntcamera cannot read fails the session with an error
// that says why, in numbers. Set NTCAMERA_TEST_CAMERA=1 as for
// TestIOSLiveCapture, which runs first and leaves the permission answered,
// so this waits only 20 s, well inside a device run's time.
func TestIOSFrontCapture(t *testing.T) {
	if os.Getenv("NTCAMERA_TEST_CAMERA") != "1" {
		t.Skip("requires a physical camera and user consent")
	}
	devices, err := ListDevices()
	if err != nil {
		t.Fatal(err)
	}
	front, ok := FindDevice(devices, PositionFront)
	if !ok {
		t.Skip("no front camera")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ranges, err := ListModes(ctx, WorkerConfig{}, front.ID)
	if err != nil {
		t.Fatal(err)
	}
	mode, ok := ChooseMode(front.ID, ranges, image.Pt(1280, 720))
	if !ok {
		t.Fatal("no supported front camera modes")
	}
	sizes := make(chan image.Point, 1)
	failures := make(chan error, 1)
	s, err := StartSession(WorkerConfig{}, mode, image.Pt(ntmediabox.MaxFrameSide, ntmediabox.MaxFrameSide), func(status ntmediabox.Status) {
		if err := StatusError(status); err != nil {
			select {
			case failures <- err:
			default:
			}
		}
	}, func(frame ntmediabox.Frame) {
		if frame.Image != nil {
			select {
			case sizes <- frame.Image.Bounds().Size():
			default:
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := range 3 {
		select {
		case size := <-sizes:
			info, _ := s.CaptureInfo()
			t.Logf("front camera %q in mode %dx%d: frame %d is %dx%d; capture %+v", front.Name, mode.Width, mode.Height, i, size.X, size.Y, info)
		case err := <-failures:
			t.Fatalf("front camera %q in mode %dx%d: %v", front.Name, mode.Width, mode.Height, err)
		case <-ctx.Done():
			t.Fatalf("front camera %q in mode %dx%d: %v", front.Name, mode.Width, mode.Height, ctx.Err())
		}
	}
}

func checkIOSCapture(t *testing.T, ctx context.Context, beforePause, afterPause func()) {
	t.Helper()
	ranges, err := ListModes(ctx, WorkerConfig{}, "default")
	if err != nil {
		t.Fatal(err)
	}
	mode, ok := ChooseMode("default", ranges, image.Pt(640, 480))
	if !ok {
		t.Fatal("no supported camera modes")
	}
	frames := make(chan ntmediabox.Frame, 1)
	failures := make(chan error, 1)
	paused := make(chan struct{}, 1)
	s, err := StartSession(WorkerConfig{}, mode, image.Point{}, func(status ntmediabox.Status) {
		if err := StatusError(status); err != nil {
			select {
			case failures <- err:
			default:
			}
		}
		if status.State == ntmediabox.Paused {
			select {
			case paused <- struct{}{}:
			default:
			}
		}
	}, func(frame ntmediabox.Frame) {
		select {
		case frames <- frame:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	next := func() ntmediabox.Frame {
		t.Helper()
		select {
		case frame := <-frames:
			if frame.Image == nil || frame.Image.Bounds().Empty() {
				t.Fatal("an empty camera frame")
			}
			// A camera may deliver another size than its mode's; the
			// frame is that size fitted into the mode-sized box.
			if size := frame.Image.Bounds().Size(); size != image.Pt(mode.Width, mode.Height) {
				t.Logf("a %dx%d frame for the %dx%d mode", size.X, size.Y, mode.Width, mode.Height)
			}
			return frame
		case err := <-failures:
			t.Fatal(err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		return ntmediabox.Frame{}
	}
	first, second := next(), next()
	if second.Seq <= first.Seq {
		t.Fatal("frame sequence did not advance")
	}
	if beforePause != nil {
		beforePause()
	}
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-paused:
	case err := <-failures:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-frames:
	default:
	}
	if afterPause != nil {
		afterPause()
		select {
		case <-frames:
			t.Fatal("received a frame before Play")
		case err := <-failures:
			t.Fatal(err)
		case <-time.After(500 * time.Millisecond):
		}
	}
	if err := s.Play(); err != nil {
		t.Fatal(err)
	}
	next()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

// Read the camera permission without prompting. With
// NTCAMERA_EXPECT_PERMISSION set to a Permission's text, also check what
// that answer does to RequestPermission and to capture.
func TestIOSPermission(t *testing.T) {
	p, err := CameraPermission()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("camera permission: %v", p)
	want := os.Getenv("NTCAMERA_EXPECT_PERMISSION")
	if want == "" {
		return
	}
	if p.String() != want {
		t.Fatalf("camera permission %v, want %s", p, want)
	}
	switch p {
	case PermissionNotAsked:
		// A context that is already done asks nothing.
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if got, err := RequestPermission(ctx); !errors.Is(err, context.Canceled) || got != PermissionNotAsked {
			t.Fatalf("RequestPermission with a done context: %v, %v", got, err)
		}
		if got, err := CameraPermission(); err != nil || got != PermissionNotAsked {
			t.Fatalf("permission after a cancelled request: %v, %v", got, err)
		}
		if os.Getenv("NTCAMERA_CHECK_ASK") != "1" {
			return
		}
		// Ask, and give up after a while: the prompt stays up. On a device
		// the person has 30 s to answer first; in the Simulator nobody can.
		wait := 30 * time.Second
		if inSimulator() {
			wait = 3 * time.Second
		}
		ctx, cancel = context.WithTimeout(context.Background(), wait)
		defer cancel()
		start := time.Now()
		got, err := RequestPermission(ctx)
		switch {
		case errors.Is(err, context.DeadlineExceeded) && got == PermissionNotAsked:
			t.Logf("RequestPermission gave up with the prompt unanswered after %v", time.Since(start).Round(time.Millisecond))
		case err == nil && got != PermissionNotAsked:
			t.Logf("RequestPermission: the person answered %v after %v", got, time.Since(start).Round(time.Millisecond))
			// Compare with TestIOSDiscovery's count from before the answer.
			if devices, err := ListDevices(); err == nil {
				t.Logf("after the answer: %d cameras listed with camera permission %v", len(devices), got)
			} else {
				t.Errorf("ListDevices after the answer: %v", err)
			}
		default:
			t.Fatalf("RequestPermission: %v, %v", got, err)
		}
	case PermissionDenied, PermissionRestricted, PermissionGranted:
		// The user has answered: no prompt, the same answer at once.
		start := time.Now()
		got, err := RequestPermission(context.Background())
		if err != nil || got != p {
			t.Fatalf("RequestPermission: %v, %v", got, err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("RequestPermission took %v to repeat a settled answer", elapsed)
		}
		if p != PermissionGranted {
			checkIOSRefusal(t)
		}
	}
}

// A refused camera fails the session without turning on. Where there is no
// camera at all, as in the Simulator, the session reports that first.
func checkIOSRefusal(t *testing.T) {
	t.Helper()
	devices, err := ListDevices()
	if err != nil {
		t.Fatal(err)
	}
	want := ErrPermissionDenied
	if len(devices) == 0 {
		want = ErrDeviceUnavailable
	}
	failures := make(chan error, 1)
	states := make(chan ntmediabox.State, 16)
	s, err := StartSession(WorkerConfig{}, Mode{Device: "default", Format: "BGRA", Width: 640, Height: 480}, image.Point{}, func(status ntmediabox.Status) {
		select {
		case states <- status.State:
		default:
		}
		if err := StatusError(status); err != nil {
			select {
			case failures <- err:
			default:
			}
		}
	}, func(ntmediabox.Frame) { t.Error("a refused session delivered a frame") })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	select {
	case err := <-failures:
		if !errors.Is(err, want) {
			t.Fatalf("failure %v, want %v", err, want)
		}
		t.Logf("refused session reports: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("no failure from a refused session")
	}
	for len(states) > 0 {
		if state := <-states; state == ntmediabox.Playing {
			t.Fatal("a refused session reported Playing")
		}
	}
	if s.State() != ntmediabox.Failed || !errors.Is(s.Failure(), want) {
		t.Fatalf("session state %v, failure %v", s.State(), s.Failure())
	}
}

// What capture does where there is no camera, as in the iOS Simulator: no
// devices, a typed error for modes, and a session that fails at once with
// ErrDeviceUnavailable instead of asking for permission first. The
// Simulator runner sets NTCAMERA_CHECK_SIMULATOR=1.
func TestIOSWithoutCamera(t *testing.T) {
	if os.Getenv("NTCAMERA_CHECK_SIMULATOR") != "1" {
		t.Skip("set NTCAMERA_CHECK_SIMULATOR=1 where there is no camera")
	}
	devices, err := ListDevices()
	if err != nil || len(devices) != 0 {
		t.Fatalf("ListDevices: %v, %v", devices, err)
	}
	if _, ok := FindDevice(devices, PositionFront); ok {
		t.Fatal("found a front camera in an empty list")
	}
	_, err = ListModes(context.Background(), WorkerConfig{}, "default")
	if !errors.Is(err, ErrDeviceUnavailable) {
		t.Fatalf("ListModes: %v", err)
	}
	t.Logf("ListModes(default): %v", err)
	permission, err := CameraPermission()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("camera permission: %v", permission)
	failures := make(chan error, 1)
	start := time.Now()
	s, err := StartSession(WorkerConfig{}, Mode{Device: "default", Format: "BGRA", Width: 640, Height: 480}, image.Point{}, func(status ntmediabox.Status) {
		if err := StatusError(status); err != nil {
			select {
			case failures <- err:
			default:
			}
		}
	}, func(ntmediabox.Frame) { t.Error("a frame arrived without a camera") })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	select {
	case err := <-failures:
		if !errors.Is(err, ErrDeviceUnavailable) {
			t.Fatalf("failure %v", err)
		}
		t.Logf("StartSession(default) failed after %v: %v", time.Since(start).Round(time.Millisecond), err)
	case <-time.After(3 * time.Second):
		t.Fatalf("no failure after 3 s; state %v", s.State())
	}
	if s.State() != ntmediabox.Failed || !errors.Is(s.Failure(), ErrDeviceUnavailable) {
		t.Fatalf("state %v, failure %v", s.State(), s.Failure())
	}
	if after, _ := CameraPermission(); after != permission {
		t.Fatalf("permission changed from %v to %v", permission, after)
	}
}

// The synthetic camera runs inside an app as it does anywhere, is
// interrupted and fails on request, gives its frames to FrameInto, and
// delivers no frame held from before a Pause after the Play that follows,
// as it does anywhere. Its name alone does not give it to StartSession,
// which looks for a camera by that ID, finds none and fails without asking
// for permission.
func TestIOSSyntheticSession(t *testing.T) {
	checkSyntheticSession(t)
	checkSyntheticInterruption(t)
	checkSyntheticFailure(t)
	checkFrameInto(t)
	checkSyntheticLateFrame(t)
	before, _ := CameraPermission()
	failures := make(chan error, 1)
	s, err := StartSession(WorkerConfig{}, Mode{Device: SyntheticDevice, Format: "BGRA", Width: 640, Height: 480}, image.Point{}, func(status ntmediabox.Status) {
		if err := StatusError(status); err != nil {
			select {
			case failures <- err:
			default:
			}
		}
	}, func(ntmediabox.Frame) { t.Error("StartSession delivered a frame for the synthetic camera's name") })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	select {
	case err := <-failures:
		if !errors.Is(err, ErrDeviceUnavailable) {
			t.Fatalf("StartSession on the synthetic camera's name: %v", err)
		}
		t.Logf("StartSession on the synthetic camera's name: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatalf("no failure from StartSession on the synthetic camera's name; state %v", s.State())
	}
	if after, _ := CameraPermission(); after != before {
		t.Fatalf("camera permission changed from %v to %v", before, after)
	}
}

// inSimulator reports a run in the iOS Simulator, which has no camera. The
// Simulator runner says so, and the Simulator names its device.
func inSimulator() bool {
	return os.Getenv("NTCAMERA_CHECK_SIMULATOR") == "1" || os.Getenv("SIMULATOR_UDID") != ""
}
