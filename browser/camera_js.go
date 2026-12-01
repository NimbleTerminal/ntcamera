//go:build js && wasm

// Package browser captures video using the browser's camera permission model.
// Open must run in a goroutine when called from a syscall/js event handler so
// the browser event loop can deliver the permission and playback promises.
//
// Frame polls for the newest picture. Next waits for each frame the browser
// presents and reports when it was captured, where the browser says.
//
// Request settles permission ahead of time and leaves the camera off. Pause
// turns an open camera off and Resume turns it on again.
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
	// ErrPermissionDenied means the user, the site's stored permission or
	// a permissions policy refused the camera.
	ErrPermissionDenied = errors.New("ntcamera: camera permission denied")
	// ErrNoCamera means no camera matches the request.
	ErrNoCamera = errors.New("ntcamera: no such camera")
	// ErrCameraInUse means a camera matched and could not be read, as when
	// another program holds it.
	ErrCameraInUse = errors.New("ntcamera: camera in use")
	// ErrDeviceUnavailable covers both ErrNoCamera and ErrCameraInUse.
	ErrDeviceUnavailable = errors.New("ntcamera: camera unavailable")
	// ErrInsecureContext means the page is not a secure origin. Browsers
	// offer the camera only over HTTPS or on localhost.
	ErrInsecureContext = errors.New("ntcamera: the camera needs a page served over HTTPS or from localhost")
	// ErrUnsupported means the browser lacks something capture needs.
	ErrUnsupported = errors.New("ntcamera: this browser cannot capture video")
	// ErrStreamLost means the browser or the device ended capture, as when
	// the user revokes access or unplugs the camera. It also matches
	// io.EOF, which a closed camera returns.
	ErrStreamLost error = lost{}
)

type lost struct{}

func (lost) Error() string        { return "ntcamera: camera stream lost" }
func (lost) Is(target error) bool { return target == io.EOF }

// unsupported is ErrUnsupported with the missing piece named.
type unsupported string

func (e unsupported) Error() string { return ErrUnsupported.Error() + ": " + string(e) }
func (e unsupported) Unwrap() error { return ErrUnsupported }

// Error is a media request the browser refused. Name is the DOM exception
// name, such as NotAllowedError, or empty when the browser gave none. It
// matches ErrPermissionDenied, or ErrNoCamera or ErrCameraInUse together with
// ErrDeviceUnavailable. Other names match none of them.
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
	case "NotFoundError", "OverconstrainedError":
		return target == ErrNoCamera || target == ErrDeviceUnavailable
	case "NotReadableError":
		return target == ErrCameraInUse || target == ErrDeviceUnavailable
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
	// StatePaused means Pause stopped the camera and Resume can start it.
	// The camera is off.
	StatePaused
	// StateStarting means Resume is waiting for the browser or for the
	// first picture.
	StateStarting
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
	switch {
	case c.closed:
		return StateEnded
	case c.starting:
		return StateStarting
	case c.paused:
		return StatePaused
	case !c.stream.Get("active").Bool():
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

// Settings reads what the browser is delivering. It is zero while the camera
// is paused and after Close.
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
	if c.closed || c.paused {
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

	// The camera is off while paused, and stream is then undefined.
	// starting is set while Resume waits. gen changes whenever Pause, Resume
	// or Close begins, so a waiting Resume can tell it was overtaken.
	constraints      map[string]any
	paused, starting bool
	gen              uint64
	startup          time.Duration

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

var errOvertaken = errors.New("ntcamera: paused before the camera started")

// mediaDevices finds the browser's capture interface.
func mediaDevices() (js.Value, error) {
	if secure := js.Global().Get("isSecureContext"); secure.Type() == js.TypeBoolean && !secure.Bool() {
		return js.Undefined(), ErrInsecureContext
	}
	nav := js.Global().Get("navigator")
	if !nav.Truthy() || !nav.Get("mediaDevices").Truthy() || nav.Get("mediaDevices").Get("getUserMedia").Type() != js.TypeFunction {
		return js.Undefined(), unsupported("no getUserMedia")
	}
	return nav.Get("mediaDevices"), nil
}

func (opts Options) constraints() map[string]any {
	video := map[string]any{}
	if opts.Width > 0 {
		video["width"] = opts.Width
	}
	if opts.Height > 0 {
		video["height"] = opts.Height
	}
	if opts.DeviceID != "" {
		video["deviceId"] = map[string]any{"exact": opts.DeviceID}
	}
	if opts.Facing != FacingAny {
		video["facingMode"] = opts.Facing.String()
	}
	if opts.FrameRate > 0 {
		video["frameRate"] = opts.FrameRate
	}
	return map[string]any{"video": video, "audio": false}
}

// Request asks the user for the camera and turns it off again at once. It
// returns nil when access was granted. Use it to settle permission before the
// picture is needed, then Open later. Width and Height may be zero.
//
// A browser that does not store the grant keeps it for the life of the page
// only, so call Request and Open in the same page load. Like Open, call it in
// a goroutine from a user-initiated action.
func Request(ctx context.Context, opts Options) (err error) {
	defer catchJS(&err)
	if err := ctx.Err(); err != nil {
		return err
	}
	devices, err := mediaDevices()
	if err != nil {
		return err
	}
	stream, err := await(ctx, devices.Call("getUserMedia", opts.constraints()), stopTracks)
	if err != nil {
		return err
	}
	stopTracks(stream)
	return nil
}

// Open requests video-only access and waits for the first picture. Startup
// reports how long that took. If ctx expires while permission is pending, a
// later grant is immediately stopped.
func Open(ctx context.Context, opts Options) (camera *Camera, err error) {
	var c *Camera
	defer func() {
		// Runs after catchJS, so a JavaScript failure also turns the
		// camera off.
		if err != nil && c != nil {
			c.Close()
		}
	}()
	defer catchJS(&err)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.Width < 1 || opts.Height < 1 || opts.Width > 4096 || opts.Height > 4096 {
		return nil, errors.New("ntcamera: invalid browser frame bounds")
	}
	if _, err := mediaDevices(); err != nil {
		return nil, err
	}
	doc := js.Global().Get("document")
	if !doc.Truthy() {
		return nil, unsupported("no document")
	}
	video := doc.Call("createElement", "video")
	video.Set("muted", true)
	video.Set("playsInline", true)
	canvas := doc.Call("createElement", "canvas")
	graphics := canvas.Call("getContext", "2d", map[string]any{"alpha": false, "willReadFrequently": true})
	if !graphics.Truthy() {
		return nil, unsupported("no 2D canvas")
	}
	c = &Camera{video: video, canvas: canvas, graphics: graphics, width: opts.Width, height: opts.Height, lastTime: -1, done: make(chan struct{}), constraints: opts.constraints(), paused: true}
	if err := c.Resume(ctx); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed && video.Get("requestVideoFrameCallback").Type() == js.TypeFunction {
		c.onFrame = js.FuncOf(c.frameCallback)
		c.handle = video.Call("requestVideoFrameCallback", c.onFrame)
		c.paced = true
	}
	return c, nil
}

// Pause turns the camera off: it stops the track, which also clears the
// browser's and the system's camera indicator. Frame then returns nil and Next
// waits. Resume turns the camera on again. Pausing a paused or closed camera
// does nothing.
func (c *Camera) Pause() (err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer catchJS(&err)
	if c.closed || c.paused && !c.starting {
		return nil
	}
	c.gen++
	c.starting = false
	c.release()
	return nil
}

// release stops the tracks and detaches the stream. The caller holds mu.
func (c *Camera) release() {
	c.paused = true
	stream := c.stream
	c.stream = js.Undefined()
	if stream.Truthy() {
		stopTracks(stream)
	}
	c.video.Set("srcObject", js.Null())
}

// Resume turns a paused camera on with the options given to Open and waits
// for the first picture. Startup reports how long that took. The browser may
// ask the user again. Resuming a live camera does nothing. If Pause or Close
// is called meanwhile, Resume stops what it started and returns an error.
// Like Open, call it in a goroutine when in a syscall/js event handler.
func (c *Camera) Resume(ctx context.Context) (err error) {
	defer catchJS(&err)
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	switch {
	case c.closed:
		c.mu.Unlock()
		return io.EOF
	case c.starting:
		c.mu.Unlock()
		return errors.New("ntcamera: the camera is already starting")
	case !c.paused:
		c.mu.Unlock()
		return nil
	}
	c.starting = true
	c.gen++
	gen := c.gen
	c.mu.Unlock()
	began := time.Now()
	err = c.start(ctx, gen)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		// Pause or Close took over and has already released the stream.
		if c.closed {
			return io.EOF
		}
		return errOvertaken
	}
	c.starting = false
	if err != nil {
		c.release()
		return err
	}
	c.lastTime, c.presented, c.polled = -1, 0, 0
	c.startup = time.Since(began)
	return nil
}

// start acquires a stream and plays it until the first picture is ready. It
// returns early, with any error, once gen is no longer current.
func (c *Camera) start(ctx context.Context, gen uint64) error {
	devices, err := mediaDevices()
	if err != nil {
		return err
	}
	stream, err := await(ctx, devices.Call("getUserMedia", c.constraints), stopTracks)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.gen != gen {
		c.mu.Unlock()
		stopTracks(stream)
		return errOvertaken
	}
	c.stream, c.paused = stream, false
	c.video.Set("srcObject", stream)
	play := c.video.Call("play")
	c.mu.Unlock()
	if _, err := await(ctx, play, nil); err != nil {
		return err
	}
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		c.mu.Lock()
		current := c.gen == gen
		lost := current && !c.stream.Get("active").Bool()
		ready := current && c.video.Get("readyState").Int() >= 2 && c.video.Get("videoWidth").Int() > 0
		c.mu.Unlock()
		switch {
		case !current:
			return errOvertaken
		case lost:
			return ErrStreamLost
		case ready:
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

// Startup reports how long the last Open or Resume took, from the call to the
// first picture. It includes any time the user spent at a permission prompt.
func (c *Camera) Startup() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.startup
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
// nil before a sample is ready, while the playback time is unchanged, and
// while the camera is paused. After Close it returns io.EOF. When the browser
// or the device ended capture it returns ErrStreamLost.
func (c *Camera) Frame() (img *image.RGBA, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.poll()
}

func (c *Camera) poll() (img *image.RGBA, err error) {
	defer catchJS(&err)
	switch {
	case c.closed:
		return nil, io.EOF
	case c.paused || c.starting:
		return nil, nil
	case !c.stream.Get("active").Bool():
		return nil, ErrStreamLost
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
// While the camera is paused it waits. Close ends a waiting call with io.EOF.
// Only one call may wait at a time.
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
	if c.waiter == nil || c.paused || c.starting || len(args) < 2 || args[1].Type() != js.TypeObject {
		return s, nil
	}
	if !c.stream.Get("active").Bool() {
		return s, ErrStreamLost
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
		c.gen++
		c.starting = false
		close(c.done)
		c.release()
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
