package browser

import (
	"context"
	"errors"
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
		const mock = {stops: 0, cancelled: 0, requests: 0, elements: 0, pending: null};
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
		const video = {currentTime: 1, videoWidth: 8, videoHeight: 4, readyState: 2, play: () => ({then: resolve => resolve()})};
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
		const graphics = {drawImage() {}, getImageData(x,y,w,h) { return {data: new Uint8ClampedArray(w*h*4).fill(255)} }};
		const canvas = {width: 0, height: 0, getContext: () => graphics};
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
	mock := installMock(frameCallbacks)
	c, err := Open(context.Background(), testOptions)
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
	mock.Get("track").Set("readyState", "ended")
	if got := c.State(); got != StateEnded {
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
