package browser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"slices"
	"syscall/js"
	"testing"
	"time"
)

// installMock replaces the browser globals Open uses. With frameCallbacks the
// video offers requestVideoFrameCallback and mock.present(metadata) presents
// one frame to the registered callback, as the browser does once per frame.
func installMock(frameCallbacks bool) js.Value {
	return js.Global().Call("eval", `(frameCallbacks => {
		const nav = globalThis.navigator ??= {};
		const mock = {stops: 0, cancelled: 0, requests: 0, elements: 0, reads: 0, plays: 0, caught: 0, pending: null};
		mock.settings = {width: 8, height: 4, frameRate: 30, facingMode: "user", deviceId: "selected"};
		// Every grant is a new stream with a new track, as in a browser.
		const grant = () => {
			const track = {readyState: "live", muted: false, label: "Mock Camera", getSettings: () => mock.settings};
			const stream = {active: true, getTracks: () => [track]};
			track.stop = () => { mock.stops++; track.readyState = "ended"; stream.active = false; };
			mock.track = track;
			mock.stream = stream;
			return stream;
		};
		mock.grant = () => mock.resolve(grant());
		const video = {currentTime: 1, videoWidth: 8, videoHeight: 4, readyState: 2, paused: false, play: () => { mock.plays++; return {then: resolve => resolve(), catch: () => { mock.caught++; }}; }};
		if (frameCallbacks) {
			video.requestVideoFrameCallback = callback => { mock.pending = callback; return 7; };
			video.cancelVideoFrameCallback = handle => { if (handle === 7 && mock.pending) { mock.pending = null; mock.cancelled++; } };
			mock.present = metadata => {
				const callback = mock.pending;
				mock.pending = null;
				video.currentTime++;
				callback(0, metadata);
			};
		}
		mock.video = video;
		// With mock.picture set the canvas samples a camera picture whose
		// pixel at (x, y) is red x, green y, as drawImage and a horizontal
		// flip would. Otherwise every pixel is white.
		const graphics = {
			transform: [1, 0, 0, 1, 0, 0],
			setTransform(...m) { graphics.transform = m; },
			drawImage(source, ...r) {
				const [sx, sy, sw, sh, dx, dy, dw, dh] = r.length === 4 ? [0, 0, video.videoWidth, video.videoHeight, ...r] : r;
				graphics.drawn = {sx, sy, sw, sh, dx, dy, dw, dh, flip: graphics.transform[0] < 0, shift: graphics.transform[4]};
				mock.canvasHolds = true;
			},
			getImageData(x, y, w, h) {
				mock.reads++;
				const data = new Uint8ClampedArray(w*h*4).fill(255);
				const d = graphics.drawn;
				if (mock.picture && d) for (let j = 0; j < h; j++) for (let i = 0; i < w; i++) {
					const u = d.flip ? d.shift - 1 - i : i;
					const k = (j*w + i) * 4;
					data[k] = Math.floor(d.sx + (u - d.dx + 0.5) * d.sw / d.dw);
					data[k+1] = Math.floor(d.sy + (j - d.dy + 0.5) * d.sh / d.dh);
					data[k+2] = 0;
				}
				return {data};
			},
		};
		// Setting either dimension clears a canvas, as in a browser. The
		// mock tracks whether it still holds a picture drawn into it.
		let canvasWidth = 0, canvasHeight = 0;
		mock.canvasHolds = false;
		const canvas = {
			get width() { return canvasWidth; },
			set width(v) { canvasWidth = v; mock.canvasHolds = false; },
			get height() { return canvasHeight; },
			set height(v) { canvasHeight = v; mock.canvasHolds = false; },
			getContext: () => graphics,
		};
		mock.canvas = canvas;
		globalThis.document = {createElement: tag => { mock.elements++; return tag === "video" ? video : canvas; }};
		nav.mediaDevices = {getUserMedia: opts => {
			mock.constraints = opts;
			mock.requests++;
			if (opts.audio !== false || (opts.video.deviceId && opts.video.deviceId.exact !== "selected")) throw Error("bad constraints");
			if (mock.reject) return Promise.reject(Object.assign(new Error("refused"), {name: mock.reject}));
			return mock.delay ? new Promise(resolve => mock.resolve = resolve) : Promise.resolve(grant());
		}};
		return mock;
	})`).Invoke(frameCallbacks)
}

var testOptions = Options{DeviceID: "selected", Width: 4, Height: 3}

func openMock(t *testing.T, frameCallbacks bool) (*Camera, js.Value) {
	t.Helper()
	return openWith(t, frameCallbacks, testOptions)
}

func openWith(t *testing.T, frameCallbacks bool, opts Options) (*Camera, js.Value) {
	t.Helper()
	mock := installMock(frameCallbacks)
	c, err := Open(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c, mock
}

type nextResult struct {
	sample Sample
	err    error
}

// startNext calls Next on another goroutine and returns once it is waiting.
func startNext(ctx context.Context, c *Camera) <-chan nextResult {
	done := make(chan nextResult, 1)
	go func() {
		s, err := c.Next(ctx)
		done <- nextResult{s, err}
	}()
	time.Sleep(time.Millisecond)
	return done
}

func metadata(fields map[string]any) js.Value { return js.ValueOf(fields) }

func await1(t *testing.T, done <-chan nextResult) Sample {
	t.Helper()
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatal(r.err)
		}
		return r.sample
	case <-time.After(2 * time.Second):
		t.Fatal("Next did not return")
		return Sample{}
	}
}

// Exercise real JS promises and typed array copies under Go's Node WASM runner.
func TestBrowserCapture(t *testing.T) {
	mock := installMock(false)
	opts := testOptions
	c, err := Open(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := mock.Get("constraints").Get("video"); got.Get("deviceId").Get("exact").String() != "selected" || got.Get("facingMode").Truthy() || got.Get("frameRate").Truthy() {
		t.Fatal("constraints for an exact device")
	}
	img, err := c.Frame()
	if err != nil || img == nil || img.Rect.Dx() != 4 || img.Rect.Dy() != 2 || img.Pix[0] != 255 {
		t.Fatalf("first sample %v, %v", img, err)
	}
	if img, err := c.Frame(); img != nil || err != nil {
		t.Fatal("duplicate sample")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil || mock.Get("stops").Int() != 1 {
		t.Fatal("track cleanup")
	}
	if _, err := c.Frame(); !errors.Is(err, io.EOF) {
		t.Fatal("expected EOF")
	}
	mock.Set("delay", true)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := Open(ctx, opts); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	mock.Call("grant")
	deadline := time.Now().Add(2 * time.Second)
	for mock.Get("stops").Int() != 2 {
		if time.Now().After(deadline) {
			t.Fatal("late camera grant leaked")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestNextReportsCaptureTime(t *testing.T) {
	c, mock := openMock(t, true)
	done := startNext(context.Background(), c)
	mock.Call("present", metadata(map[string]any{"presentedFrames": 1, "presentationTime": 20.5, "captureTime": 12.25}))
	s := await1(t, done)
	if s.Kind != TimeCapture || s.Time != 12250*time.Microsecond {
		t.Fatalf("got %v at %v, want capture time 12.25ms", s.Kind, s.Time)
	}
	if s.Image == nil || s.Image.Rect.Dx() != 4 || s.Image.Rect.Dy() != 2 || s.Presented != 1 || s.Dropped != 0 {
		t.Fatalf("sample %+v", s)
	}
}

func TestNextUsesPresentationTimeWithoutCaptureTime(t *testing.T) {
	c, mock := openMock(t, true)
	done := startNext(context.Background(), c)
	mock.Call("present", metadata(map[string]any{"presentedFrames": 1, "presentationTime": 20.5}))
	if s := await1(t, done); s.Kind != TimePresentation || s.Time != 20500*time.Microsecond {
		t.Fatalf("got %v at %v, want presentation time 20.5ms", s.Kind, s.Time)
	}
}

func TestNextCountsFramesItDidNotDeliver(t *testing.T) {
	c, mock := openMock(t, true)
	present := func(n int) {
		mock.Call("present", metadata(map[string]any{"presentedFrames": n, "presentationTime": float64(n)}))
	}
	done := startNext(context.Background(), c)
	present(3) // frames before the first delivery are not drops
	if s := await1(t, done); s.Dropped != 0 || s.Presented != 3 {
		t.Fatalf("first sample %+v", s)
	}
	present(4) // presented while no caller was waiting
	done = startNext(context.Background(), c)
	present(7) // the browser skipped the callback for 5 and 6
	if s := await1(t, done); s.Dropped != 3 || s.Presented != 7 {
		t.Fatalf("dropped %d at frame %d, want 3 at 7", s.Dropped, s.Presented)
	}
}

func TestNextPollsWithoutFrameCallbacks(t *testing.T) {
	c, _ := openMock(t, false)
	s := await1(t, startNext(context.Background(), c))
	if s.Kind != TimeDelivery || s.Time <= 0 || s.Presented != 0 || s.Image == nil {
		t.Fatalf("polled sample %+v", s)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if s, err := c.Next(ctx); !errors.Is(err, context.DeadlineExceeded) || s.Image != nil {
		t.Fatalf("unchanged video returned %+v, %v", s, err)
	}
}

func TestNextPollsWhenFrameCallbacksNeverRun(t *testing.T) {
	c, _ := openMock(t, true)
	s := await1(t, startNext(context.Background(), c))
	if s.Kind != TimeDelivery || s.Image == nil {
		t.Fatalf("stalled callbacks returned %+v", s)
	}
}

func TestCloseEndsNextAndCancelsTheFrameCallback(t *testing.T) {
	c, mock := openMock(t, true)
	done := startNext(context.Background(), c)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if !errors.Is(r.err, io.EOF) {
			t.Fatalf("Next after Close: %v", r.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Next still waiting after Close")
	}
	if mock.Get("cancelled").Int() != 1 || mock.Get("stops").Int() != 1 {
		t.Fatalf("cancelled %d callbacks, stopped %d tracks", mock.Get("cancelled").Int(), mock.Get("stops").Int())
	}
}

func TestNextReturnsToFrameCallbacksAfterAStall(t *testing.T) {
	c, mock := openMock(t, true)
	if s := await1(t, startNext(context.Background(), c)); s.Kind != TimeDelivery {
		t.Fatalf("stalled callbacks returned %+v", s)
	}
	// While stalled, a new picture is delivered without another stall wait.
	mock.Get("video").Set("currentTime", 5)
	start := time.Now()
	if s := await1(t, startNext(context.Background(), c)); s.Kind != TimeDelivery || time.Since(start) > stallInterval/2 {
		t.Fatalf("second stalled sample %+v after %v", s, time.Since(start))
	}
	done := startNext(context.Background(), c)
	mock.Call("present", metadata(map[string]any{"presentedFrames": 9, "captureTime": 40.0}))
	if s := await1(t, done); s.Kind != TimeCapture || s.Dropped != 0 {
		t.Fatalf("resumed callbacks returned %+v", s)
	}
}

func TestNextCountsFramesMissedWhileItPolled(t *testing.T) {
	c, mock := openMock(t, true)
	present := func(n int) {
		mock.Call("present", metadata(map[string]any{"presentedFrames": n, "presentationTime": float64(n)}))
	}
	done := startNext(context.Background(), c)
	present(1)
	if s := await1(t, done); s.Dropped != 0 || s.Presented != 1 {
		t.Fatalf("first sample %+v", s)
	}
	// Callbacks stop, as in a hidden tab, and one picture arrives by polling.
	mock.Get("video").Set("currentTime", 50)
	if s := await1(t, startNext(context.Background(), c)); s.Kind != TimeDelivery || s.Dropped != 0 {
		t.Fatalf("polled sample %+v", s)
	}
	// Frames 2 to 9 were presented meanwhile and one of them was polled.
	done = startNext(context.Background(), c)
	present(10)
	if s := await1(t, done); s.Dropped != 7 || s.Presented != 10 {
		t.Fatalf("dropped %d at frame %d, want 7 at 10", s.Dropped, s.Presented)
	}
}

func TestOpenAsksForFacingAndFrameRate(t *testing.T) {
	mock := installMock(false)
	c, err := Open(context.Background(), Options{Facing: FacingUser, Width: 1280, Height: 720, FrameRate: 30})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	video := mock.Get("constraints").Get("video")
	if video.Get("deviceId").Truthy() {
		t.Fatal("asked for a device by ID")
	}
	// Bare values are ideals: the browser picks the nearest camera and mode
	// and never refuses for want of an exact match.
	if got := video.Get("facingMode"); got.Type() != js.TypeString || got.String() != "user" {
		t.Fatalf("facingMode %v", got)
	}
	if video.Get("width").Int() != 1280 || video.Get("height").Int() != 720 || video.Get("frameRate").Float() != 30 {
		t.Fatal("ideal size and rate")
	}
	mock = installMock(false)
	rear, err := Open(context.Background(), Options{Facing: FacingEnvironment, Width: 4, Height: 3})
	if err != nil {
		t.Fatal(err)
	}
	defer rear.Close()
	video = mock.Get("constraints").Get("video")
	if got := video.Get("facingMode"); got.Type() != js.TypeString || got.String() != "environment" || video.Get("frameRate").Truthy() {
		t.Fatalf("rear camera constraints: facingMode %v", got)
	}
}

func TestSettingsReportWhatTheBrowserGave(t *testing.T) {
	c, mock := openMock(t, false)
	want := Settings{Width: 8, Height: 4, FrameRate: 30, Facing: FacingUser, DeviceID: "selected", Label: "Mock Camera"}
	if got := c.Settings(); got != want {
		t.Fatalf("settings %+v, want %+v", got, want)
	}
	// A phone turned on its side delivers a different picture mid-stream.
	// The video element knows the new size before the track settings do.
	mock.Get("video").Set("videoWidth", 4)
	mock.Get("video").Set("videoHeight", 8)
	mock.Get("settings").Set("facingMode", "environment")
	if got := c.Settings(); got.Width != 4 || got.Height != 8 || got.Facing != FacingEnvironment {
		t.Fatalf("after a size change %+v", got)
	}
	mock.Get("settings").Set("facingMode", js.Undefined())
	if got := c.Settings(); got.Facing != FacingAny {
		t.Fatalf("unreported facing %v", got.Facing)
	}
	c.Close()
	if got := c.Settings(); got != (Settings{}) {
		t.Fatalf("closed camera %+v", got)
	}
}

func TestVideoIsTheElementThatPlaysTheCamera(t *testing.T) {
	c, mock := openMock(t, false)
	if !c.Video().Equal(mock.Get("video")) {
		t.Fatal("Video is not the playing element")
	}
}

func TestOpenFailuresAreTyped(t *testing.T) {
	reasons := []error{ErrPermissionDenied, ErrNoCamera, ErrCameraInUse, ErrDeviceUnavailable, ErrInsecureContext, ErrUnsupported, ErrStreamLost}
	for name, want := range map[string][]error{
		"NotAllowedError":      {ErrPermissionDenied},
		"SecurityError":        {ErrPermissionDenied},
		"NotFoundError":        {ErrNoCamera, ErrDeviceUnavailable},
		"OverconstrainedError": {ErrNoCamera, ErrDeviceUnavailable},
		"NotReadableError":     {ErrCameraInUse, ErrDeviceUnavailable},
		"AbortError":           nil,
	} {
		installMock(false).Set("reject", name)
		_, err := Open(context.Background(), testOptions)
		var failure *Error
		if !errors.As(err, &failure) || failure.Name != name {
			t.Fatalf("%s: got %v", name, err)
		}
		for _, reason := range reasons {
			if got := errors.Is(err, reason); got != slices.Contains(want, reason) {
				t.Errorf("%s: errors.Is(%v) = %v", name, reason, got)
			}
		}
	}
}

func TestPagesThatCannotCaptureAreTyped(t *testing.T) {
	installMock(false)
	t.Cleanup(func() { js.Global().Set("isSecureContext", js.Undefined()) })
	// A page served over plain HTTP has no mediaDevices at all.
	js.Global().Set("isSecureContext", false)
	js.Global().Get("navigator").Set("mediaDevices", js.Undefined())
	if _, err := Open(context.Background(), testOptions); !errors.Is(err, ErrInsecureContext) || errors.Is(err, ErrUnsupported) {
		t.Fatalf("Open on an insecure page: %v", err)
	}
	if err := Request(context.Background(), testOptions); !errors.Is(err, ErrInsecureContext) {
		t.Fatalf("Request on an insecure page: %v", err)
	}
	js.Global().Set("isSecureContext", true)
	if _, err := Open(context.Background(), testOptions); !errors.Is(err, ErrUnsupported) || errors.Is(err, ErrInsecureContext) {
		t.Fatalf("Open without mediaDevices: %v", err)
	}
	if err := Request(context.Background(), testOptions); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Request without mediaDevices: %v", err)
	}
}

func TestRequestPromptsAndLeavesNoLiveTrack(t *testing.T) {
	mock := installMock(false)
	if err := Request(context.Background(), Options{Facing: FacingUser}); err != nil {
		t.Fatal(err)
	}
	if mock.Get("requests").Int() != 1 || mock.Get("stops").Int() != 1 || mock.Get("stream").Get("active").Bool() {
		t.Fatalf("%d requests, %d tracks stopped", mock.Get("requests").Int(), mock.Get("stops").Int())
	}
	if mock.Get("elements").Int() != 0 {
		t.Fatal("Request built page elements")
	}
	video := mock.Get("constraints").Get("video")
	if video.Get("facingMode").String() != "user" || video.Get("width").Truthy() || video.Get("height").Truthy() {
		t.Fatal("Request constraints")
	}
	mock.Set("reject", "NotAllowedError")
	if err := Request(context.Background(), Options{}); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("refused Request: %v", err)
	}
}

func TestPauseStopsTheTrackAndResumeOpensANewOne(t *testing.T) {
	c, mock := openMock(t, true)
	video := c.Video()
	if err := c.Pause(); err != nil {
		t.Fatal(err)
	}
	if mock.Get("stops").Int() != 1 || !mock.Get("video").Get("srcObject").IsNull() || c.State() != StatePaused {
		t.Fatalf("paused: %d tracks stopped, state %v", mock.Get("stops").Int(), c.State())
	}
	if img, err := c.Frame(); img != nil || err != nil {
		t.Fatalf("Frame while paused: %v, %v", img, err)
	}
	if got := c.Settings(); got != (Settings{}) {
		t.Fatalf("settings while paused: %+v", got)
	}
	if err := c.Pause(); err != nil || mock.Get("stops").Int() != 1 {
		t.Fatal("second Pause")
	}
	if err := c.Resume(context.Background()); err != nil {
		t.Fatal(err)
	}
	if mock.Get("requests").Int() != 2 || mock.Get("constraints").Get("video").Get("deviceId").Get("exact").String() != "selected" {
		t.Fatal("Resume did not ask for the same camera again")
	}
	if c.State() != StateLive || !c.Video().Equal(video) || !mock.Get("video").Get("srcObject").Equal(mock.Get("stream")) {
		t.Fatalf("resumed: state %v", c.State())
	}
	if img, err := c.Frame(); img == nil || err != nil {
		t.Fatalf("Frame after Resume: %v, %v", img, err)
	}
	if err := c.Resume(context.Background()); err != nil || mock.Get("requests").Int() != 2 {
		t.Fatal("Resume of a live camera asked again")
	}
	c.Close()
	if err := c.Resume(context.Background()); !errors.Is(err, io.EOF) {
		t.Fatalf("Resume after Close: %v", err)
	}
}

// The detached canvas Frame reads through holds the last picture read. A
// program cannot reach it, so Pause and Close clear it.
func TestPauseAndCloseClearTheReadBackCanvas(t *testing.T) {
	c, mock := openMock(t, true)
	canvas := mock.Get("canvas")
	holds := func() bool { return mock.Get("canvasHolds").Bool() }
	if img, err := c.Frame(); img == nil || err != nil || !holds() {
		t.Fatalf("first frame: %v, %v; canvas holds a picture %v", img, err, holds())
	}
	if err := c.Pause(); err != nil {
		t.Fatal(err)
	}
	if holds() || canvas.Get("width").Int() != 0 || canvas.Get("height").Int() != 0 {
		t.Fatalf("after Pause the canvas is %dx%d, holds a picture %v", canvas.Get("width").Int(), canvas.Get("height").Int(), holds())
	}
	if err := c.Resume(context.Background()); err != nil {
		t.Fatal(err)
	}
	if img, err := c.Frame(); img == nil || err != nil || img.Rect != image.Rect(0, 0, 4, 2) {
		t.Fatalf("Frame after Resume: %v, %v", img, err)
	}
	// Next reads inside the frame callback through the same canvas.
	done := startNext(context.Background(), c)
	mock.Call("present", metadata(map[string]any{"presentedFrames": 2, "captureTime": 1.0}))
	if s := await1(t, done); s.Image == nil || !holds() {
		t.Fatalf("Next: %+v; canvas holds a picture %v", s, holds())
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if holds() || canvas.Get("width").Int() != 0 || canvas.Get("height").Int() != 0 {
		t.Fatalf("after Close the canvas is %dx%d, holds a picture %v", canvas.Get("width").Int(), canvas.Get("height").Int(), holds())
	}
}

// A Resume that fails leaves no picture on the canvas either. Here the
// browser ends capture and nothing reads a frame before Resume, which the
// browser then refuses.
func TestAFailedResumeLeavesTheCanvasEmpty(t *testing.T) {
	c, mock := openMock(t, false)
	canvas := mock.Get("canvas")
	holds := func() bool { return mock.Get("canvasHolds").Bool() }
	if img, err := c.Frame(); img == nil || err != nil || !holds() {
		t.Fatalf("first frame: %v, %v; canvas holds a picture %v", img, err, holds())
	}
	mock.Get("track").Set("readyState", "ended")
	mock.Get("stream").Set("active", false)
	mock.Set("reject", "NotReadableError")
	if err := c.Resume(context.Background()); !errors.Is(err, ErrCameraInUse) {
		t.Fatalf("Resume refused by the browser: %v", err)
	}
	if holds() || canvas.Get("width").Int() != 0 || canvas.Get("height").Int() != 0 {
		t.Fatalf("after a failed Resume the canvas is %dx%d, holds a picture %v", canvas.Get("width").Int(), canvas.Get("height").Int(), holds())
	}
}

// When the browser or the device ends capture, the last picture read is
// cleared as soon as a read finds the stream lost, not only on Pause, Close
// or Resume: by Frame, by Latest, and by Next in a frame callback.
func TestALostStreamClearsTheReadBackCanvas(t *testing.T) {
	for _, read := range []string{"Frame", "Latest", "Next"} {
		c, mock := openMock(t, true)
		canvas := mock.Get("canvas")
		holds := func() bool { return mock.Get("canvasHolds").Bool() }
		if img, err := c.Frame(); img == nil || err != nil || !holds() {
			t.Fatalf("%s: first frame: %v, %v; canvas holds a picture %v", read, img, err, holds())
		}
		var err error
		switch read {
		case "Frame":
			mock.Get("stream").Set("active", false)
			_, err = c.Frame()
		case "Latest":
			mock.Get("stream").Set("active", false)
			_, err = c.Latest()
		case "Next":
			done := startNext(context.Background(), c)
			mock.Get("stream").Set("active", false)
			mock.Call("present", metadata(map[string]any{"presentedFrames": 2}))
			select {
			case r := <-done:
				err = r.err
			case <-time.After(2 * time.Second):
				t.Fatal("Next did not return")
			}
		}
		if !errors.Is(err, ErrStreamLost) {
			t.Fatalf("%s on a lost stream: %v", read, err)
		}
		if holds() || canvas.Get("width").Int() != 0 || canvas.Get("height").Int() != 0 {
			t.Fatalf("%s on a lost stream left the canvas %dx%d, holding a picture %v", read, canvas.Get("width").Int(), canvas.Get("height").Int(), holds())
		}
		c.Close()
	}
}

func TestNextWaitsThroughAPause(t *testing.T) {
	c, mock := openMock(t, true)
	done := startNext(context.Background(), c)
	mock.Call("present", metadata(map[string]any{"presentedFrames": 5, "captureTime": 1.0}))
	await1(t, done)
	c.Pause()
	done = startNext(context.Background(), c)
	select {
	case r := <-done:
		t.Fatalf("Next returned while paused: %+v, %v", r.sample, r.err)
	case <-time.After(stallInterval + 100*time.Millisecond):
	}
	if err := c.Resume(context.Background()); err != nil {
		t.Fatal(err)
	}
	mock.Call("present", metadata(map[string]any{"presentedFrames": 1, "captureTime": 900.0}))
	if s := await1(t, done); s.Image == nil || s.Dropped != 0 {
		t.Fatalf("after Resume: %+v", s)
	}
}

func TestOpenWaitsForTheFirstPicture(t *testing.T) {
	mock := installMock(false)
	mock.Get("video").Set("readyState", 0)
	js.Global().Call("setTimeout", js.FuncOf(func(js.Value, []js.Value) any {
		mock.Get("video").Set("readyState", 2)
		return nil
	}), 60)
	c, err := Open(context.Background(), testOptions)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if img, err := c.Frame(); img == nil || err != nil {
		t.Fatalf("no picture when Open returned: %v, %v", img, err)
	}
	if got := c.Startup(); got < 50*time.Millisecond || got > 2*time.Second {
		t.Fatalf("startup took %v, want about 60ms", got)
	}
	// A camera that never delivers is given up on, with its track stopped.
	mock = installMock(false)
	mock.Get("video").Set("readyState", 0)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if _, err := Open(ctx, testOptions); !errors.Is(err, context.DeadlineExceeded) || mock.Get("stops").Int() != 1 {
		t.Fatalf("Open with no picture: %v, %d tracks stopped", err, mock.Get("stops").Int())
	}
}

func TestALostStreamIsNotAnOrdinaryEnd(t *testing.T) {
	c, mock := openMock(t, false)
	mock.Get("stream").Set("active", false)
	if _, err := c.Frame(); !errors.Is(err, ErrStreamLost) || !errors.Is(err, io.EOF) {
		t.Fatalf("Frame on a lost stream: %v", err)
	}
	c.Close()
	if _, err := c.Frame(); !errors.Is(err, io.EOF) || errors.Is(err, ErrStreamLost) {
		t.Fatalf("Frame after Close: %v", err)
	}
}

func TestPauseOrCloseDuringResumeStopsTheLateStream(t *testing.T) {
	for _, interrupt := range []string{"Pause", "Close"} {
		c, mock := openMock(t, false)
		c.Pause()
		mock.Set("delay", true)
		result := make(chan error, 1)
		go func() { result <- c.Resume(context.Background()) }()
		time.Sleep(5 * time.Millisecond)
		if c.State() != StateStarting {
			t.Fatalf("%s: state %v while the browser is asked", interrupt, c.State())
		}
		want := StatePaused
		if interrupt == "Close" {
			c.Close()
			want = StateEnded
		} else {
			c.Pause()
		}
		mock.Call("grant")
		select {
		case err := <-result:
			if err == nil {
				t.Fatalf("%s: Resume reported success", interrupt)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: Resume still waiting", interrupt)
		}
		if mock.Get("stops").Int() != 2 || mock.Get("stream").Get("active").Bool() || c.State() != want {
			t.Fatalf("%s: %d tracks stopped, state %v", interrupt, mock.Get("stops").Int(), c.State())
		}
	}
}

func TestCropIsTheLargestCenteredRectangleOfTheShape(t *testing.T) {
	tall := 9 / 19.5
	for _, tc := range []struct {
		w, h   int
		aspect float64
		want   image.Rectangle
	}{
		{720, 1280, 0, image.Rect(0, 0, 720, 1280)},
		{720, 1280, tall, image.Rect(64, 0, 655, 1280)},
		{1280, 720, tall, image.Rect(474, 0, 806, 720)},
		{720, 1280, 16.0 / 9, image.Rect(0, 437, 720, 842)},
		{8, 4, 2, image.Rect(0, 0, 8, 4)},
		{1, 1, 5, image.Rect(0, 0, 1, 1)},
	} {
		if got := cropRect(tc.w, tc.h, tc.aspect); got != tc.want {
			t.Errorf("crop of %dx%d to %.3f: %v, want %v", tc.w, tc.h, tc.aspect, got, tc.want)
		}
	}
	installMock(false)
	if _, err := Open(context.Background(), Options{Width: 4, Height: 4, Aspect: -1}); err == nil {
		t.Error("a negative aspect was accepted")
	}
}

func TestLatestDescribesTheFrameWithoutCopyingIt(t *testing.T) {
	c, mock := openWith(t, true, Options{Facing: FacingUser, Width: 8, Height: 8, Aspect: 1})
	first, err := c.Latest()
	if err != nil || first.Seq == 0 {
		t.Fatalf("no frame when Open returned: %+v, %v", first, err)
	}
	mock.Call("present", metadata(map[string]any{"presentedFrames": 4, "captureTime": 12.5}))
	s, err := c.Latest()
	if err != nil {
		t.Fatal(err)
	}
	if s.Seq != first.Seq+1 || s.Kind != TimeCapture || s.Time != 12500*time.Microsecond || s.Presented != 4 {
		t.Fatalf("frame %+v after %+v", s, first)
	}
	if !s.Source.Equal(mock.Get("video")) || s.Image != nil || s.Width != 8 || s.Height != 4 {
		t.Fatalf("source of %+v", s)
	}
	if s.Crop != image.Rect(2, 0, 6, 4) || !s.Mirrored {
		t.Fatalf("crop %v mirrored %v", s.Crop, s.Mirrored)
	}
	if again, _ := c.Latest(); again.Seq != s.Seq {
		t.Fatalf("sequence moved without a frame: %d then %d", s.Seq, again.Seq)
	}
	if mock.Get("reads").Int() != 0 {
		t.Fatal("Latest copied pixels")
	}
	c.Pause()
	if s, err := c.Latest(); err != nil || s.Seq != 0 {
		t.Fatalf("paused: %+v, %v", s, err)
	}
	c.Close()
	if _, err := c.Latest(); !errors.Is(err, io.EOF) {
		t.Fatalf("closed: %v", err)
	}
}

func TestLatestFollowsPlaybackWithoutFrameCallbacks(t *testing.T) {
	c, mock := openMock(t, false)
	first, _ := c.Latest()
	if first.Seq == 0 || first.Kind != TimeDelivery || first.Time <= 0 {
		t.Fatalf("first frame %+v", first)
	}
	if s, _ := c.Latest(); s.Seq != first.Seq {
		t.Fatal("sequence moved while playback stood still")
	}
	mock.Get("video").Set("currentTime", 9)
	if s, _ := c.Latest(); s.Seq != first.Seq+1 {
		t.Fatalf("sequence %d after a new picture, want %d", s.Seq, first.Seq+1)
	}
}

// The no-copy path gives the crop and the mirror as numbers for the caller to
// apply. The copying path applies them. Both must show the same picture.
func TestPixelsAreCroppedAndMirroredAsTheFrameSays(t *testing.T) {
	for _, mirror := range []Mirror{MirrorOn, MirrorOff} {
		c, mock := openWith(t, true, Options{Width: 8, Height: 8, Aspect: 1, Mirror: mirror})
		mock.Set("picture", true)
		done := startNext(context.Background(), c)
		mock.Call("present", metadata(map[string]any{"presentedFrames": 1, "captureTime": 1.0}))
		copied := await1(t, done)
		described, err := c.Latest()
		if err != nil {
			t.Fatal(err)
		}
		if described.Seq != copied.Seq || described.Crop != copied.Crop || described.Mirrored != copied.Mirrored || described.Mirrored != (mirror == MirrorOn) {
			t.Fatalf("mirror %v: the two paths describe the frame differently: %+v and %+v", mirror, described, copied)
		}
		crop := described.Crop
		if copied.Image.Rect != image.Rect(0, 0, crop.Dx(), crop.Dy()) || crop.Dx() != 4 {
			t.Fatalf("mirror %v: image %v for crop %v", mirror, copied.Image.Rect, crop)
		}
		// What a caller shows from the source: the crop, flipped left to
		// right when mirrored.
		for y := range crop.Dy() {
			for x := range crop.Dx() {
				sx := crop.Min.X + x
				if described.Mirrored {
					sx = crop.Max.X - 1 - x
				}
				got := copied.Image.RGBAAt(x, y)
				if int(got.R) != sx || int(got.G) != crop.Min.Y+y {
					t.Fatalf("mirror %v: pixel (%d,%d) shows source (%d,%d), want (%d,%d)", mirror, x, y, got.R, got.G, sx, crop.Min.Y+y)
				}
			}
		}
		c.Close()
	}
	// The output bounds still cap the copy.
	c, _ := openWith(t, false, Options{Width: 2, Height: 2, Aspect: 1})
	if img, err := c.Frame(); err != nil || img == nil || img.Rect != image.Rect(0, 0, 2, 2) {
		t.Fatalf("capped copy: %v, %v", img, err)
	}
}

// An upright phone delivers a portrait picture to a caller that asked in
// landscape terms. The longer bound applies to the picture's longer side.
func TestTheOutputBoundsFollowThePicturesOrientation(t *testing.T) {
	for _, tc := range []struct {
		pictureW, pictureH, boundW, boundH, wantW, wantH int
	}{
		{4, 8, 8, 4, 4, 8},  // portrait picture, landscape bounds
		{8, 4, 4, 8, 8, 4},  // landscape picture, portrait bounds
		{8, 4, 8, 4, 8, 4},  // both landscape
		{8, 16, 8, 4, 4, 8}, // the bounds still cap a larger picture
		{16, 8, 4, 8, 8, 4},
		{8, 8, 8, 4, 4, 4}, // a square picture fits the shorter bound
		{8, 4, 4, 3, 4, 2},
	} {
		mock := installMock(false)
		mock.Get("video").Set("videoWidth", tc.pictureW)
		mock.Get("video").Set("videoHeight", tc.pictureH)
		c, err := Open(context.Background(), Options{Width: tc.boundW, Height: tc.boundH})
		if err != nil {
			t.Fatal(err)
		}
		img, err := c.Frame()
		if err != nil || img == nil || img.Rect != image.Rect(0, 0, tc.wantW, tc.wantH) {
			t.Errorf("%dx%d picture within %dx%d: %v, %v, want %dx%d", tc.pictureW, tc.pictureH, tc.boundW, tc.boundH, img, err, tc.wantW, tc.wantH)
		}
		c.Close()
	}
}

// A renderer uploads the whole picture and samples the crop from it.
func TestTexCoordsPlaceTheCropInTheWholePicture(t *testing.T) {
	s := Sample{Width: 720, Height: 1280, Crop: image.Rect(64, 320, 424, 960)}
	if u0, v0, u1, v1 := s.TexCoords(); u0 != 64.0/720 || v0 != 0.25 || u1 != 424.0/720 || v1 != 0.75 {
		t.Fatalf("crop %v of 720x1280: %v %v %v %v", s.Crop, u0, v0, u1, v1)
	}
	// A mirrored picture is sampled right to left.
	s.Mirrored = true
	if u0, v0, u1, v1 := s.TexCoords(); u0 != 424.0/720 || v0 != 0.25 || u1 != 64.0/720 || v1 != 0.75 {
		t.Fatalf("mirrored: %v %v %v %v", u0, v0, u1, v1)
	}
	if u0, v0, u1, v1 := (Sample{}).TexCoords(); u0 != 0 || v0 != 0 || u1 != 1 || v1 != 1 {
		t.Fatalf("no frame: %v %v %v %v", u0, v0, u1, v1)
	}
}

func TestAFrontCameraIsMirroredUnlessToldOtherwise(t *testing.T) {
	for _, tc := range []struct {
		reported any
		opts     Options
		want     bool
	}{
		{"user", Options{}, true},
		{"environment", Options{}, false},
		{"environment", Options{Facing: FacingUser}, false},
		{js.Undefined(), Options{Facing: FacingUser}, true},
		{js.Undefined(), Options{}, false},
		{"user", Options{Mirror: MirrorOff}, false},
		{"environment", Options{Mirror: MirrorOn}, true},
	} {
		mock := installMock(false)
		mock.Get("settings").Set("facingMode", tc.reported)
		tc.opts.Width, tc.opts.Height = 4, 4
		c, err := Open(context.Background(), tc.opts)
		if err != nil {
			t.Fatal(err)
		}
		if s, _ := c.Latest(); s.Mirrored != tc.want {
			t.Errorf("camera facing %v with %+v: mirrored %v", tc.reported, tc.opts, s.Mirrored)
		}
		c.Close()
	}
}

func TestFrameReturnsEachPresentedFrameOnce(t *testing.T) {
	c, mock := openMock(t, true)
	if img, err := c.Frame(); img == nil || err != nil {
		t.Fatalf("first picture: %v, %v", img, err)
	}
	// Chrome moves currentTime between camera frames. That is not a frame.
	mock.Get("video").Set("currentTime", 1.005)
	if img, _ := c.Frame(); img != nil {
		t.Fatal("Frame returned the same camera frame twice")
	}
	mock.Call("present", metadata(map[string]any{"presentedFrames": 2, "captureTime": 5.0}))
	if img, _ := c.Frame(); img == nil {
		t.Fatal("Frame missed a presented frame")
	}
	if img, _ := c.Frame(); img != nil {
		t.Fatal("Frame returned the presented frame twice")
	}
}

// FrameInto copies into the caller's picture, reusing its memory while the
// frame fits, and follows the picture's size as a phone turns.
func TestFrameIntoReusesTheCallersPicture(t *testing.T) {
	c, mock := openMock(t, true)
	present := func(n int) {
		mock.Call("present", metadata(map[string]any{"presentedFrames": n, "captureTime": float64(n)}))
	}
	var dst image.RGBA
	if ok, err := c.FrameInto(&dst); err != nil || !ok || dst.Rect != image.Rect(0, 0, 4, 2) || dst.Stride != 16 || len(dst.Pix) != 32 || dst.Pix[0] != 255 {
		t.Fatalf("first frame: %v, %v, %v stride %d, %d bytes", ok, err, dst.Rect, dst.Stride, len(dst.Pix))
	}
	memory := &dst.Pix[0]
	if ok, err := c.FrameInto(&dst); ok || err != nil {
		t.Fatalf("the same frame twice: %v, %v", ok, err)
	}
	reads := mock.Get("reads").Int()
	present(2)
	if ok, err := c.FrameInto(&dst); !ok || err != nil || &dst.Pix[0] != memory || mock.Get("reads").Int() != reads+1 {
		t.Fatalf("a frame of the same size: %v, %v, same memory %v", ok, err, &dst.Pix[0] == memory)
	}
	// The phone turns: a portrait picture within the same bounds, which
	// still fits the memory.
	mock.Get("video").Set("videoWidth", 4)
	mock.Get("video").Set("videoHeight", 8)
	present(3)
	if ok, err := c.FrameInto(&dst); !ok || err != nil || dst.Rect != image.Rect(0, 0, 2, 4) || dst.Stride != 8 || len(dst.Pix) != 32 || &dst.Pix[0] != memory {
		t.Fatalf("a turned frame: %v, %v, %v stride %d, same memory %v", ok, err, dst.Rect, dst.Stride, &dst.Pix[0] == memory)
	}
	// A picture too small for the frame gets new memory.
	small := image.NewRGBA(image.Rect(5, 5, 6, 6))
	present(4)
	if ok, err := c.FrameInto(small); !ok || err != nil || small.Rect != image.Rect(0, 0, 2, 4) || len(small.Pix) != 32 {
		t.Fatalf("into a small picture: %v, %v, %v, %d bytes", ok, err, small.Rect, len(small.Pix))
	}
	// A nil picture is an error and leaves the frame for the next call.
	present(5)
	if ok, err := c.FrameInto(nil); ok || err == nil {
		t.Fatalf("a nil picture: %v, %v", ok, err)
	}
	if img, err := c.Frame(); img == nil || err != nil {
		t.Fatalf("the frame a nil picture left: %v, %v", img, err)
	}
	// Paused, there is no frame and the picture is left alone.
	c.Pause()
	before := dst.Rect
	if ok, err := c.FrameInto(&dst); ok || err != nil || dst.Rect != before {
		t.Fatalf("paused: %v, %v, %v", ok, err, dst.Rect)
	}
	c.Close()
	if ok, err := c.FrameInto(&dst); ok || !errors.Is(err, io.EOF) {
		t.Fatalf("closed: %v, %v", ok, err)
	}
}

// FrameInto applies the crop and the mirror as Frame does.
func TestFrameIntoGivesFramesPixels(t *testing.T) {
	c, mock := openWith(t, true, Options{Width: 8, Height: 8, Aspect: 1, Mirror: MirrorOn})
	mock.Set("picture", true)
	var dst image.RGBA
	mock.Call("present", metadata(map[string]any{"presentedFrames": 1}))
	if ok, err := c.FrameInto(&dst); !ok || err != nil {
		t.Fatal(ok, err)
	}
	mock.Call("present", metadata(map[string]any{"presentedFrames": 2}))
	img, err := c.Frame()
	if err != nil || img == nil || img.Rect != dst.Rect || string(img.Pix) != string(dst.Pix) {
		t.Fatalf("Frame %v and FrameInto %v differ for the same picture: %v", img.Rect, dst.Rect, err)
	}
}

// FrameInto writes only into pixels the picture owns. A SubImage shares its
// parent's memory, and a slice's capacity can run past its length into
// memory that belongs to something else: neither may be written beyond the
// picture's own packed pixels.
func TestFrameIntoNeverWritesOutsideThePicture(t *testing.T) {
	c, mock := openMock(t, true)
	present := func(n int) {
		mock.Call("present", metadata(map[string]any{"presentedFrames": n}))
	}
	untouched := func(name string, pix []byte, want byte) {
		t.Helper()
		for i, p := range pix {
			if p != want {
				t.Fatalf("%s: byte %d changed to %d", name, i, p)
			}
		}
	}
	// A SubImage inside an 8×8 parent: the frame (4×2) would fit in its
	// capacity, which runs to the parent's end.
	parent := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := range parent.Pix {
		parent.Pix[i] = 7
	}
	sub := parent.SubImage(image.Rect(2, 2, 6, 6)).(*image.RGBA)
	if ok, err := c.FrameInto(sub); !ok || err != nil || sub.Rect != image.Rect(0, 0, 4, 2) || len(sub.Pix) != 32 {
		t.Fatalf("into a SubImage: %v, %v, %v, %d bytes", ok, err, sub.Rect, len(sub.Pix))
	}
	untouched("the SubImage's parent", parent.Pix, 7)
	sub.Pix[0] = 99
	untouched("the parent after writing the SubImage", parent.Pix, 7)
	// A band of whole rows, packed in stride but with the parent's rows
	// below it in its length.
	band := parent.SubImage(image.Rect(0, 0, 8, 2)).(*image.RGBA)
	present(2)
	if ok, err := c.FrameInto(band); !ok || err != nil {
		t.Fatalf("into a band: %v, %v", ok, err)
	}
	untouched("the band's parent", parent.Pix, 7)
	// A band of whole rows at the bottom of its parent: packed in stride,
	// with exactly its own rows in its length, but bounds that do not
	// start at the origin.
	bottom := parent.SubImage(image.Rect(0, 6, 8, 8)).(*image.RGBA)
	present(3)
	if ok, err := c.FrameInto(bottom); !ok || err != nil || bottom.Rect != image.Rect(0, 0, 4, 2) || len(bottom.Pix) != 32 {
		t.Fatalf("into a bottom band: %v, %v, %v, %d bytes", ok, err, bottom.Rect, len(bottom.Pix))
	}
	untouched("the bottom band's parent", parent.Pix, 7)
	square := image.NewRGBA(image.Rect(0, 0, 4, 4))
	present(4)
	if ok, err := c.FrameInto(square.SubImage(image.Rect(0, 2, 4, 4)).(*image.RGBA)); !ok || err != nil {
		t.Fatalf("into a 4×4 picture's bottom half: %v, %v", ok, err)
	}
	untouched("a 4×4 picture under its bottom half", square.Pix, 0)
	// A slice whose capacity runs past its length.
	buf := make([]byte, 64)
	for i := range buf {
		buf[i] = 0xAB
	}
	short := &image.RGBA{Pix: buf[:4:64], Stride: 4, Rect: image.Rect(0, 0, 1, 1)}
	present(5)
	if ok, err := c.FrameInto(short); !ok || err != nil || len(short.Pix) != 32 {
		t.Fatalf("into a short slice: %v, %v, %d bytes", ok, err, len(short.Pix))
	}
	untouched("the memory past a short slice", buf, 0xAB)
	// A packed picture larger than the frame is reused, within its length.
	big := image.NewRGBA(image.Rect(0, 0, 4, 4))
	memory := &big.Pix[0]
	present(6)
	if ok, err := c.FrameInto(big); !ok || err != nil || &big.Pix[0] != memory || len(big.Pix) != 32 || big.Rect != image.Rect(0, 0, 4, 2) {
		t.Fatalf("into a larger packed picture: %v, %v, same memory %v, %d bytes, %v", ok, err, &big.Pix[0] == memory, len(big.Pix), big.Rect)
	}
}

// tapFromTheEventLoop has JavaScript call handler from a task of its own,
// as a browser calls a click handler, and records into the global named
// after what check returns at the moment handler has returned to
// JavaScript, before any later task runs.
func tapFromTheEventLoop(t *testing.T, handler func(), check string) js.Value {
	t.Helper()
	tap := js.FuncOf(func(js.Value, []js.Value) any { handler(); return nil })
	defer tap.Release()
	done := make(chan struct{})
	finished := js.FuncOf(func(js.Value, []js.Value) any { close(done); return nil })
	defer finished.Release()
	js.Global().Set("ntcameraTap", tap)
	js.Global().Set("ntcameraFinished", finished)
	js.Global().Call("eval", `setTimeout(() => {
		globalThis.ntcameraTap();
		globalThis.ntcameraAfterTap = (`+check+`)();
		globalThis.ntcameraFinished();
	}, 0)`)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the tap never ran")
	}
	return js.Global().Get("ntcameraAfterTap")
}

// The picture can change shape from one frame to the next, as a phone's
// does when it turns. Frame gives each frame at its own size, and
// FrameInto follows it into a picture sized for the frame before: every
// pixel inside the picture's new bounds is the new frame's, nothing is
// written past the new length nor past the picture's own, and a frame
// larger than the picture's length takes new memory and leaves the old as
// it was. The mock's pixel at (x, y) is red x and green y.
func TestFramesThatChangeShape(t *testing.T) {
	c, mock := openWith(t, true, Options{DeviceID: "selected", Width: 8, Height: 8, Mirror: MirrorOff})
	mock.Set("picture", true)
	video := mock.Get("video")
	presented := 1
	present := func() {
		presented++
		mock.Call("present", metadata(map[string]any{"presentedFrames": presented}))
	}
	shaped := func(what string, img *image.RGBA, size image.Point) {
		t.Helper()
		if img.Rect != (image.Rectangle{Max: size}) || img.Stride != 4*size.X || len(img.Pix) != 4*size.X*size.Y {
			t.Fatalf("%s: %v with stride %d and %d bytes, want %v packed", what, img.Rect, img.Stride, len(img.Pix), size)
		}
		for y := range size.Y {
			for x := range size.X {
				if p := img.RGBAAt(x, y); int(p.R) != x || int(p.G) != y {
					t.Fatalf("%s: pixel (%d, %d) is %v", what, x, y, p)
				}
			}
		}
	}
	// A picture sized for the first shape, 8×4, whose memory runs past its
	// length into bytes it does not own.
	buf := make([]byte, 4*8*4+64)
	for i := range buf {
		buf[i] = 0xEE
	}
	dst := &image.RGBA{Pix: buf[: 4*8*4 : len(buf)], Stride: 4 * 8, Rect: image.Rect(0, 0, 8, 4)}
	for _, size := range []image.Point{{8, 4}, {4, 8}, {8, 2}, {2, 2}, {6, 6}, {8, 8}, {1, 1}} {
		video.Set("videoWidth", size.X)
		video.Set("videoHeight", size.Y)
		present()
		memory := dst.Pix[:cap(dst.Pix)]
		before := append([]byte(nil), memory...)
		length, n := len(dst.Pix), 4*size.X*size.Y
		what := fmt.Sprintf("%v into a picture of %d bytes", size, length)
		if ok, err := c.FrameInto(dst); !ok || err != nil {
			t.Fatalf("%s: %v, %v", what, ok, err)
		}
		shaped(what, dst, size)
		if n <= length {
			if &dst.Pix[0] != &memory[0] {
				t.Fatalf("%s: new memory for a frame that fits", what)
			}
			if !bytes.Equal(memory[n:], before[n:]) {
				t.Fatalf("%s: bytes past the frame's %d changed", what, n)
			}
		} else if &dst.Pix[0] == &memory[0] || !bytes.Equal(memory, before) {
			t.Fatalf("%s: a frame larger than the picture's length reused or changed its memory", what)
		}
		for j, b := range buf[4*8*4:] {
			if b != 0xEE {
				t.Fatalf("%s: byte %d past the first picture's length changed", what, j)
			}
		}
		present()
		img, err := c.Frame()
		if img == nil || err != nil {
			t.Fatalf("Frame at %v: %v, %v", size, img, err)
		}
		shaped(fmt.Sprintf("Frame at %v", size), img, size)
	}
}

// In Go's wasm runtime, a goroutine started from a js.FuncOf handler runs
// until it waits, before control returns to JavaScript, unless what it
// waits on needs the event loop, as a timer does.
func TestAGoroutineFromAHandlerRunsBeforeJavaScriptContinues(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	js.Global().Set("ntcameraStarted", false)
	started := tapFromTheEventLoop(t, func() {
		go func() {
			js.Global().Set("ntcameraStarted", true)
			<-block // a wait only another goroutine can end
		}()
	}, `() => globalThis.ntcameraStarted`)
	if !started.Bool() {
		t.Fatal("the goroutine had not run when the handler returned to JavaScript")
	}
	js.Global().Set("ntcameraSlept", false)
	slept := tapFromTheEventLoop(t, func() {
		go func() {
			time.Sleep(time.Millisecond) // a timer needs the event loop
			js.Global().Set("ntcameraSlept", true)
		}()
	}, `() => globalThis.ntcameraSlept`)
	if slept.Bool() {
		t.Fatal("a goroutine ran past a sleep before the handler returned to JavaScript")
	}
}

// So go Request(…) and go Open(…) from a tap call getUserMedia inside the
// tap's own task, while the tap's user activation is current.
func TestRequestAndOpenAskBeforeATapReturns(t *testing.T) {
	mock := installMock(false)
	mock.Set("delay", true) // the browser has not answered yet
	js.Global().Set("ntcameraMock", mock)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	requested := make(chan error, 1)
	asked := tapFromTheEventLoop(t, func() {
		go func() { requested <- Request(ctx, testOptions) }()
	}, `() => globalThis.ntcameraMock.requests`)
	if asked.Int() != 1 {
		t.Fatalf("getUserMedia called %d times when the tap returned, want 1", asked.Int())
	}
	mock.Call("grant")
	if err := <-requested; err != nil {
		t.Fatal(err)
	}
	opened := make(chan error, 1)
	asked = tapFromTheEventLoop(t, func() {
		go func() {
			c, err := Open(ctx, testOptions)
			if err == nil {
				c.Close()
			}
			opened <- err
		}()
	}, `() => globalThis.ntcameraMock.requests`)
	if asked.Int() != 2 {
		t.Fatalf("getUserMedia called %d times in all when the second tap returned, want 2", asked.Int())
	}
	mock.Call("grant")
	if err := <-opened; err != nil {
		t.Fatal(err)
	}
}

func TestUserActivation(t *testing.T) {
	installMock(false)
	nav := js.Global().Get("navigator")
	t.Cleanup(func() { nav.Set("userActivation", js.Undefined()) })
	for _, c := range []struct {
		value any
		want  Activation
	}{
		{js.Undefined(), Activation{}},
		{5, Activation{}},
		{map[string]any{"isActive": true}, Activation{}},
		{map[string]any{"isActive": true, "hasBeenActive": true}, Activation{Known: true, Active: true, HasBeenActive: true}},
		{map[string]any{"isActive": false, "hasBeenActive": true}, Activation{Known: true, HasBeenActive: true}},
		{map[string]any{"isActive": false, "hasBeenActive": false}, Activation{Known: true}},
	} {
		nav.Set("userActivation", c.value)
		if got := UserActivation(); got != c.want {
			t.Errorf("navigator.userActivation %v: %+v, want %+v", c.value, got, c.want)
		}
	}
}

func TestALostCameraCanBeResumed(t *testing.T) {
	c, mock := openMock(t, false)
	lost := mock.Get("stream")
	mock.Get("track").Set("readyState", "ended")
	lost.Set("active", false)
	if got := c.State(); got != StateLost {
		t.Fatalf("lost camera is %v", got)
	}
	if err := c.Resume(context.Background()); err != nil {
		t.Fatal(err)
	}
	if mock.Get("requests").Int() != 2 || c.State() != StateLive || mock.Get("stream").Equal(lost) {
		t.Fatalf("after Resume: %d requests, state %v", mock.Get("requests").Int(), c.State())
	}
	if img, err := c.Frame(); img == nil || err != nil {
		t.Fatalf("Frame after Resume: %v, %v", img, err)
	}
}

// A phone can pause the video element when it takes the camera away for a
// while. Nothing starts it again unless the page does.
func TestAnInterruptedVideoIsPlayedAgain(t *testing.T) {
	c, mock := openMock(t, false)
	plays := mock.Get("plays").Int()
	if _, err := c.Latest(); err != nil || mock.Get("plays").Int() != plays {
		t.Fatalf("a playing video was played again: %v", err)
	}
	mock.Get("video").Set("paused", true)
	if _, err := c.Latest(); err != nil || mock.Get("plays").Int() != plays+1 || mock.Get("caught").Int() != 1 {
		t.Fatalf("%d plays and %d rejection handlers after an interruption: %v", mock.Get("plays").Int()-plays, mock.Get("caught").Int(), err)
	}
	// Not on every frame while the browser refuses.
	c.Latest()
	c.Frame()
	c.State()
	if got := mock.Get("plays").Int(); got != plays+1 {
		t.Fatalf("%d plays in one interval", got-plays)
	}
	c.Pause()
	mock.Set("plays", 0)
	c.Latest()
	c.State()
	if mock.Get("plays").Int() != 0 {
		t.Fatal("a paused camera was played")
	}
}

func TestStateFollowsTheTrack(t *testing.T) {
	c, mock := openMock(t, false)
	if got := c.State(); got != StateLive {
		t.Fatalf("open camera is %v", got)
	}
	mock.Get("track").Set("muted", true)
	if got := c.State(); got != StateMuted {
		t.Fatalf("muted track is %v", got)
	}
	mock.Get("track").Set("muted", false)
	// A track the browser or the device ended is lost, not closed.
	mock.Get("track").Set("readyState", "ended")
	if got := c.State(); got != StateLost {
		t.Fatalf("ended track is %v", got)
	}
	mock.Get("track").Set("readyState", "live")
	if got := c.State(); got != StateLive {
		t.Fatalf("live track is %v", got)
	}
	c.Close()
	if got := c.State(); got != StateEnded {
		t.Fatalf("closed camera is %v", got)
	}
}
