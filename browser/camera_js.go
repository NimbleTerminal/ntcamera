//go:build js && wasm

// Package browser captures video using the browser's camera permission model.
// Open must run in a goroutine when called from a syscall/js event handler so
// the browser event loop can deliver the permission and playback promises.
//
// Frame polls for the newest picture. Next waits for each frame the browser
// presents and reports when it was captured, where the browser says.
package browser

import (
	"context"
	"errors"
	"image"
	"io"
	"sync"
	"syscall/js"
	"time"
)

// Facing says which way a camera points.
type Facing int

const (
	// FacingAny leaves the choice to the browser, or reports a camera that
	// does not say which way it points.
	FacingAny Facing = iota
	// FacingUser is the front camera, pointing at the person holding the
	// device.
	FacingUser
	// FacingEnvironment is the rear camera.
	FacingEnvironment
)

func (f Facing) String() string {
	switch f {
	case FacingUser:
		return "user"
	case FacingEnvironment:
		return "environment"
	}
	return "any"
}

// Options requests a video device and bounds both dimensions of returned frames.
// Width and Height are required. They are also the capture size asked of the
// camera. Facing, Width, Height and FrameRate are preferences: the browser
// picks the nearest camera and mode, and Settings reports what it gave.
type Options struct {
	// DeviceID selects exactly one camera. Empty leaves the choice to
	// Facing, or to the browser default.
	DeviceID string
	// Facing prefers the front or the rear camera.
	Facing        Facing
	Width, Height int
	// FrameRate prefers a capture rate in frames a second. Zero leaves it
	// to the browser.
	FrameRate float64
}

// Settings is what the browser is delivering now. A phone changes Width and
// Height when it is rotated, so read Settings again when the size matters.
type Settings struct {
	// Width and Height are the size of the camera picture before Options
	// bounds it. Zero until the first picture arrives.
	Width, Height int
	// FrameRate is zero when the browser does not report it.
	FrameRate float64
	Facing    Facing
	// DeviceID and Label name the camera. Label is for display.
	DeviceID, Label string
}

// TimeKind says which moment a Sample's Time records.
type TimeKind int

const (
	// TimeDelivery is the time Next read the frame from the canvas. The
	// browser gave no per-frame metadata, so capture happened earlier by an
	// unknown amount.
	TimeDelivery TimeKind = iota
	// TimePresentation is when the browser submitted the frame for
	// composition. Capture happened earlier by the browser's pipeline delay.
	TimePresentation
	// TimeCapture is when the browser says the camera captured the frame.
	TimeCapture
)

// Sample is one frame with the browser's timing for it.
type Sample struct {
	Image *image.RGBA
	// Time is on the timeline performance.now() reads in this page: the
	// duration since the page's time origin. It is monotonic. Browsers
	// coarsen it, so treat it as millisecond-accurate at best.
	Time time.Duration
	Kind TimeKind
	// Presented is the video element's running count of presented frames,
	// or zero when the browser reports none.
	Presented uint64
	// Dropped counts frames the browser presented since the first Sample
	// that Next did not deliver, because no call was waiting or the browser
	// skipped the callback. It only grows where Presented is reported, so
	// frames missed while Next polls are added at the next frame callback.
	Dropped uint64
}

// The failure reasons a caller can test for with errors.Is.
var (
	ErrPermissionDenied  = errors.New("ntcamera: camera permission denied")
	ErrDeviceUnavailable = errors.New("ntcamera: camera unavailable")
)

// Error is a media request the browser refused. Name is the DOM exception
// name, such as NotAllowedError, or empty when the browser gave none. It
// matches ErrPermissionDenied when the user, the site's permission or a
// permissions policy refused the camera, and ErrDeviceUnavailable when no
// matching camera could be opened.
type Error struct{ Name string }

func (e *Error) Error() string {
	if e.Name == "" {
		return "browser media request failed"
	}
	return "browser media request failed (" + e.Name + ")"
}

func (e *Error) Is(target error) bool {
	switch e.Name {
	case "NotAllowedError", "SecurityError":
		return target == ErrPermissionDenied
	case "NotFoundError", "NotReadableError", "OverconstrainedError":
		return target == ErrDeviceUnavailable
	}
	return false
}

// State says whether an open camera is delivering frames.
type State int

const (
	// StateLive means the camera is capturing.
	StateLive State = iota
	// StateMuted means the browser reports the source as temporarily unable
	// to provide frames. The camera is still held. Frames may be black or
	// stop until it resumes.
	StateMuted
	// StateEnded means capture is over: Close was called, the user revoked
	// access, or the device went away.
	StateEnded
)

// State reads the camera's state from its tracks. Call it from the UI tick to
// drive a camera indicator.
func (c *Camera) State() (state State) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var err error
	defer func() {
		if err != nil {
			state = StateEnded
		}
	}()
	defer catchJS(&err)
	if c.closed || !c.stream.Get("active").Bool() {
		return StateEnded
	}
	state = StateEnded
	tracks := c.stream.Call("getTracks")
	for i := range tracks.Length() {
		track := tracks.Index(i)
		if ended := track.Get("readyState"); ended.Type() == js.TypeString && ended.String() == "ended" {
			continue
		}
		if muted := track.Get("muted"); muted.Type() == js.TypeBoolean && muted.Bool() {
			return StateMuted
		}
		state = StateLive
	}
	return state
}

// Settings reads what the browser is delivering. It is zero after Close.
func (c *Camera) Settings() (s Settings) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var err error
	defer func() {
		if err != nil {
			s = Settings{}
		}
	}()
	defer catchJS(&err)
	if c.closed {
		return s
	}
	if tracks := c.stream.Call("getTracks"); tracks.Length() > 0 {
		track := tracks.Index(0)
		s.Label = text(track.Get("label"))
		if track.Get("getSettings").Type() == js.TypeFunction {
			given := track.Call("getSettings")
			width, _ := number(given.Get("width"))
			height, _ := number(given.Get("height"))
			s.Width, s.Height = int(width), int(height)
			s.FrameRate, _ = number(given.Get("frameRate"))
			s.DeviceID = text(given.Get("deviceId"))
			switch text(given.Get("facingMode")) {
			case "user":
				s.Facing = FacingUser
			case "environment":
				s.Facing = FacingEnvironment
			}
		}
	}
	// The element reports a rotated picture before the track settings do.
	if w, h := c.video.Get("videoWidth"), c.video.Get("videoHeight"); w.Type() == js.TypeNumber && h.Type() == js.TypeNumber && w.Int() > 0 && h.Int() > 0 {
		s.Width, s.Height = w.Int(), h.Int()
	}
	return s
}

// Video returns the element that plays the camera, for code that hands it to
// the browser directly, such as a GPU texture upload. It is not attached to
// the document. Camera owns it: do not change its source or pause it. After
// Close it shows nothing.
func (c *Camera) Video() js.Value { return c.video }

func text(v js.Value) string {
	if v.Type() != js.TypeString {
		return ""
	}
	return v.String()
}

type sampled struct {
	sample Sample
	err    error
}

const (
	// pollInterval paces Next where the browser has no frame callbacks. It
	// matches the native worker's delivery rate.
	pollInterval = time.Second / 30
	// stallInterval is how long Next waits for a frame callback before it
	// polls. A browser may pause the callbacks while a page is hidden.
	stallInterval = 250 * time.Millisecond
)

// Camera owns a MediaStream, a detached video element, and a bounded canvas.
type Camera struct {
	mu                              sync.Mutex
	stream, video, canvas, graphics js.Value
	width, height                   int
	lastTime                        float64
	closed                          bool
	done                            chan struct{}

	// Frame callbacks, where the video element offers them. onFrame stays
	// registered until Close. stalled is set while it is not being run.
	paced     bool
	stalled   bool
	onFrame   js.Func
	handle    js.Value
	waiter    chan sampled
	presented uint64
	polled    uint64 // pictures delivered by polling since presented was read
	dropped   uint64
}

// Open requests video-only access and waits for playback. If ctx expires while
// permission is pending, a later grant is immediately stopped.
func Open(ctx context.Context, opts Options) (camera *Camera, err error) {
	defer catchJS(&err)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.Width < 1 || opts.Height < 1 || opts.Width > 4096 || opts.Height > 4096 {
		return nil, errors.New("ntcamera: invalid browser frame bounds")
	}
	nav := js.Global().Get("navigator")
	if !nav.Truthy() || !nav.Get("mediaDevices").Truthy() || nav.Get("mediaDevices").Get("getUserMedia").Type() != js.TypeFunction {
		return nil, errors.New("ntcamera: getUserMedia unavailable in this context")
	}
	doc := js.Global().Get("document")
	if !doc.Truthy() {
		return nil, errors.New("ntcamera: browser document unavailable")
	}
	video := doc.Call("createElement", "video")
	video.Set("muted", true)
	video.Set("playsInline", true)
	canvas := doc.Call("createElement", "canvas")
	graphics := canvas.Call("getContext", "2d", map[string]any{"alpha": false, "willReadFrequently": true})
	if !graphics.Truthy() {
		return nil, errors.New("ntcamera: 2D canvas unavailable")
	}
	constraints := map[string]any{"width": opts.Width, "height": opts.Height}
	if opts.DeviceID != "" {
		constraints["deviceId"] = map[string]any{"exact": opts.DeviceID}
	}
	if opts.Facing != FacingAny {
		constraints["facingMode"] = opts.Facing.String()
	}
	if opts.FrameRate > 0 {
		constraints["frameRate"] = opts.FrameRate
	}
	promise := nav.Get("mediaDevices").Call("getUserMedia", map[string]any{"video": constraints, "audio": false})
	stream, err := await(ctx, promise, stopTracks)
	if err != nil {
		return nil, err
	}
	c := &Camera{stream: stream, video: video, canvas: canvas, graphics: graphics, width: opts.Width, height: opts.Height, lastTime: -1, done: make(chan struct{})}
	ready := false
	defer func() {
		if !ready {
			c.Close()
		}
	}()
	video.Set("srcObject", stream)
	if _, err := await(ctx, video.Call("play"), nil); err != nil {
		return nil, err
	}
	if video.Get("requestVideoFrameCallback").Type() == js.TypeFunction {
		c.onFrame = js.FuncOf(c.frameCallback)
		c.handle = video.Call("requestVideoFrameCallback", c.onFrame)
		c.paced = true
	}
	ready = true
	return c, nil
}

func stopTracks(stream js.Value) {
	tracks := stream.Call("getTracks")
	for i := range tracks.Length() {
		tracks.Index(i).Call("stop")
	}
}

type result struct {
	value js.Value
	err   error
}

// The JS permission prompt can outlive ctx. Keep its handlers until the
// promise settles so a late stream always has an owner to stop its tracks.
func await(ctx context.Context, promise js.Value, discard func(js.Value)) (js.Value, error) {
	var mu sync.Mutex
	abandoned := false
	done := make(chan result, 1)
	var resolve, reject js.Func
	resolve = js.FuncOf(func(_ js.Value, args []js.Value) any {
		defer resolve.Release()
		defer reject.Release()
		var value js.Value
		if len(args) > 0 {
			value = args[0]
		}
		mu.Lock()
		drop := abandoned
		if !drop {
			done <- result{value: value}
		}
		mu.Unlock()
		if drop && discard != nil && value.Truthy() {
			discard(value)
		}
		return nil
	})
	reject = js.FuncOf(func(_ js.Value, args []js.Value) any {
		defer resolve.Release()
		defer reject.Release()
		failure := new(Error)
		if len(args) > 0 && args[0].Type() == js.TypeObject && args[0].Truthy() {
			if name := args[0].Get("name"); name.Type() == js.TypeString {
				failure.Name = name.String()
			}
		}
		mu.Lock()
		if !abandoned {
			done <- result{err: failure}
		}
		mu.Unlock()
		return nil
	})
	promise.Call("then", resolve, reject)
	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
		mu.Lock()
		abandoned = true
		select {
		case r := <-done:
			mu.Unlock()
			if discard != nil && r.value.Truthy() {
				discard(r.value)
			}
		default:
			mu.Unlock()
		}
		return js.Undefined(), ctx.Err()
	}
}

// Frame samples the current video into an owned RGBA image. It returns nil,
// nil before a sample is ready or while the playback time is unchanged.
func (c *Camera) Frame() (img *image.RGBA, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.poll()
}

func (c *Camera) poll() (img *image.RGBA, err error) {
	defer catchJS(&err)
	if c.closed || !c.stream.Get("active").Bool() {
		return nil, io.EOF
	}
	if c.video.Get("readyState").Int() < 2 {
		return nil, nil
	}
	t := c.video.Get("currentTime").Float()
	if t == c.lastTime {
		return nil, nil
	}
	if img, err = c.read(); img != nil {
		c.lastTime = t
	}
	return img, err
}

// read copies the video's current picture, or returns nil before it has one.
func (c *Camera) read() (*image.RGBA, error) {
	vw, vh := c.video.Get("videoWidth").Int(), c.video.Get("videoHeight").Int()
	if vw < 1 || vh < 1 {
		return nil, nil
	}
	w, h := min(c.width, vw), min(c.height, vh)
	if int64(w)*int64(vh) > int64(h)*int64(vw) {
		w = max(1, int(int64(vw)*int64(h)/int64(vh)))
	} else {
		h = max(1, int(int64(vh)*int64(w)/int64(vw)))
	}
	if c.canvas.Get("width").Int() != w || c.canvas.Get("height").Int() != h {
		c.canvas.Set("width", w)
		c.canvas.Set("height", h)
	}
	c.graphics.Call("drawImage", c.video, 0, 0, w, h)
	data := c.graphics.Call("getImageData", 0, 0, w, h).Get("data")
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	if data.Length() != len(img.Pix) || js.CopyBytesToGo(img.Pix, data) != len(img.Pix) {
		return nil, errors.New("ntcamera: incomplete canvas readback")
	}
	return img, nil
}

// Next waits for the next frame and returns it with its time. Where the
// browser runs a callback for each presented frame, Next reads the picture
// inside that callback, so Image and Time describe the same frame. Elsewhere,
// and whenever those callbacks stop arriving, it polls as Frame
// does, reports the time of the read, and can return one picture twice.
// Close ends a waiting call with io.EOF. Only one call may wait at a time.
func (c *Camera) Next(ctx context.Context) (Sample, error) {
	if err := ctx.Err(); err != nil {
		return Sample{}, err
	}
	wait := make(chan sampled, 1)
	c.mu.Lock()
	if c.waiter != nil {
		c.mu.Unlock()
		return Sample{}, errors.New("ntcamera: another Next call is waiting")
	}
	if c.paced {
		c.waiter = wait
	}
	interval := stallInterval
	if !c.paced || c.stalled {
		interval = pollInterval
		if s, err := c.pollSample(); err != nil || s.Image != nil {
			c.waiter = nil
			c.mu.Unlock()
			return s, err
		}
	}
	c.mu.Unlock()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		var stopped error
		select {
		case r := <-wait:
			return r.sample, r.err
		case <-c.done:
			return Sample{}, io.EOF
		case <-ctx.Done():
			stopped = ctx.Err()
		case <-ticker.C:
		}
		c.mu.Lock()
		// A callback delivers under the lock, so this cannot miss its frame.
		select {
		case r := <-wait:
			c.mu.Unlock()
			return r.sample, r.err
		default:
		}
		if stopped != nil {
			c.waiter = nil
			c.mu.Unlock()
			return Sample{}, stopped
		}
		if c.paced && !c.stalled {
			// The browser paused the callbacks, as it may for a hidden
			// page, or does not run them for a detached element. Poll
			// until one runs again.
			c.stalled = true
			ticker.Reset(pollInterval)
		}
		s, err := c.pollSample()
		if err != nil || s.Image != nil {
			c.waiter = nil
			c.mu.Unlock()
			return s, err
		}
		c.mu.Unlock()
	}
}

func (c *Camera) pollSample() (s Sample, err error) {
	defer catchJS(&err)
	if s.Image, err = c.poll(); s.Image == nil {
		return s, err
	}
	// The count of presented frames is unknown for a polled frame. The
	// next callback subtracts the polled pictures from the frames it missed.
	c.polled++
	s.Time, s.Dropped = now(), c.dropped
	return s, nil
}

func (c *Camera) frameCallback(_ js.Value, args []js.Value) any {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || !c.paced {
		return nil
	}
	c.stalled = false
	s, err := c.presentedFrame(args)
	if c.waiter != nil && (err != nil || s.Image != nil) {
		c.waiter <- sampled{s, err}
		c.waiter = nil
	}
	return nil
}

// presentedFrame asks for the following frame, then reads this one if a Next
// call is waiting for it.
func (c *Camera) presentedFrame(args []js.Value) (s Sample, err error) {
	defer catchJS(&err)
	c.handle = c.video.Call("requestVideoFrameCallback", c.onFrame)
	if c.waiter == nil || len(args) < 2 || args[1].Type() != js.TypeObject {
		return s, nil
	}
	if !c.stream.Get("active").Bool() {
		return s, io.EOF
	}
	if s.Image, err = c.read(); s.Image == nil {
		return s, err
	}
	c.lastTime = c.video.Get("currentTime").Float()
	metadata := args[1]
	if t, ok := number(metadata.Get("captureTime")); ok {
		s.Time, s.Kind = milliseconds(t), TimeCapture
	} else if t, ok := number(metadata.Get("presentationTime")); ok {
		s.Time, s.Kind = milliseconds(t), TimePresentation
	} else {
		s.Time = now()
	}
	if n, ok := number(metadata.Get("presentedFrames")); ok && n > 0 {
		s.Presented = uint64(n)
		if missed := s.Presented - c.presented - 1; c.presented != 0 && s.Presented > c.presented && missed > c.polled {
			c.dropped += missed - c.polled
		}
	}
	c.presented, c.polled = s.Presented, 0
	s.Dropped = c.dropped
	return s, nil
}

func (c *Camera) stopCallbacks() {
	if c.paced {
		c.paced = false
		c.video.Call("cancelVideoFrameCallback", c.handle)
		c.onFrame.Release()
	}
}

func number(v js.Value) (float64, bool) {
	if v.Type() != js.TypeNumber {
		return 0, false
	}
	return v.Float(), true
}

func milliseconds(t float64) time.Duration {
	return time.Duration(t * float64(time.Millisecond))
}

func now() time.Duration {
	performance := js.Global().Get("performance")
	if !performance.Truthy() {
		return 0
	}
	t, _ := number(performance.Call("now"))
	return milliseconds(t)
}

// Close stops every acquired track, detaches the stream, and ends a waiting Next.
func (c *Camera) Close() (err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer catchJS(&err)
	if !c.closed {
		c.closed = true
		close(c.done)
		stopTracks(c.stream)
		c.video.Set("srcObject", js.Null())
		c.stopCallbacks()
	}
	return nil
}

func catchJS(err *error) {
	if r := recover(); r != nil {
		if e, ok := r.(js.Error); ok {
			*err = e
			return
		}
		panic(r)
	}
}
