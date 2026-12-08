//go:build js && wasm

// Package browser captures video using the browser's camera permission model.
// Open must run in a goroutine when called from a syscall/js event handler so
// the browser event loop can deliver the permission and playback promises.
// Go's wasm runtime runs such a goroutine until it waits, before the handler
// returns to the browser, so go Open(…) from a click asks for the camera
// within the click, as a JavaScript handler would.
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

// Options requests a video device and bounds the size of returned frames.
// Width and Height are required. They are also the capture size asked of the
// camera. A phone held upright delivers a portrait picture whatever was asked,
// so the bounds follow the picture: the longer of Width and Height bounds its
// longer side and the shorter its shorter side. Facing, Width, Height and FrameRate are preferences: the browser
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
	// Aspect crops the picture to this shape, width over height, keeping
	// the largest centered rectangle. Zero keeps the camera's shape.
	Aspect float64
	// Mirror flips the picture left to right, as a mirror shows a face.
	Mirror Mirror
}

// Mirror says whether to flip the picture left to right.
type Mirror int

const (
	// MirrorAuto mirrors a front camera and no other. Where the browser
	// does not say which way the camera points, a camera asked for with
	// FacingUser counts as a front camera.
	MirrorAuto Mirror = iota
	MirrorOn
	MirrorOff
)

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

// Sample is one camera frame and what is known about it.
//
// Next and Latest describe the same frame the same way. Next also copies its
// pixels into Image, with the crop and the mirror applied. Latest copies
// nothing: the caller hands Source to the browser whole and shows the Crop
// rectangle of it, flipped left to right when Mirrored is set. TexCoords gives
// both as texture coordinates.
type Sample struct {
	// Image is the picture as tightly packed sRGB RGBA, cropped to Crop,
	// mirrored when Mirrored is set, and scaled down to fit the Options
	// bounds. Latest leaves it nil.
	Image *image.RGBA
	// Time is on the page's performance.now() timeline. Browsers coarsen
	// it, so treat it as millisecond-accurate at best.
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

	// Seq goes up by one for each new camera frame. It never goes back,
	// also across Pause and Resume. Zero means there is no frame.
	Seq uint64
	// Source is the HTMLVideoElement playing the camera. It shows the
	// newest frame at the moment it is used, so upload it in the same turn
	// of the event loop that returned this Sample, or the picture can be a
	// frame newer than Seq.
	Source js.Value
	// Width and Height are the size of the camera picture in Source.
	Width, Height int
	// Crop is the part of the camera picture to show, in its pixels. Upload
	// the whole picture and sample this part of it. Copying only this
	// rectangle to a GPU texture, by giving copyExternalImageToTexture an
	// origin and a smaller size, killed the page in Safari 27.2 on an
	// iPhone.
	Crop image.Rectangle
	// Mirrored means the picture is to be shown flipped left to right.
	Mirrored bool
}

// TexCoords returns where Crop lies in a texture holding the whole picture:
// the left, top, right and bottom edges, each from 0 to 1. When Mirrored is
// set, left and right are exchanged, so drawing with these coordinates flips
// the picture. A Sample with no frame gives the whole texture.
func (s Sample) TexCoords() (left, top, right, bottom float32) {
	if s.Width < 1 || s.Height < 1 {
		return 0, 0, 1, 1
	}
	w, h := float32(s.Width), float32(s.Height)
	left, right = float32(s.Crop.Min.X)/w, float32(s.Crop.Max.X)/w
	top, bottom = float32(s.Crop.Min.Y)/h, float32(s.Crop.Max.Y)/h
	if s.Mirrored {
		left, right = right, left
	}
	return left, top, right, bottom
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
	// StateMuted means capture is interrupted: the browser reports the
	// source as temporarily unable to provide frames, as when a phone
	// sends the page to the background or another app takes the camera.
	// The camera is still held. Frames may be black or stop. It returns to
	// StateLive by itself.
	StateMuted
	// StateEnded means the camera was closed.
	StateEnded
	// StatePaused means Pause stopped the camera and Resume can start it.
	// The camera is off.
	StatePaused
	// StateStarting means Resume is waiting for the browser or for the
	// first picture.
	StateStarting
	// StateLost means capture ended by itself: the user revoked access or
	// the device went away. Resume asks for the camera again.
	StateLost
)

// State reads the camera's state from its tracks. Call it each frame or from
// the UI tick, to drive a camera indicator and to notice an interruption.
func (c *Camera) State() (state State) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var err error
	defer func() {
		if err != nil {
			state = StateLost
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
		return StateLost
	}
	c.wake()
	state = StateLost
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
	aspect                          float64
	mirror                          Mirror
	facing                          Facing
	mirrored                        bool
	closed                          bool
	done                            chan struct{}

	// seq counts camera frames and latest describes the newest. A frame
	// callback counts one. Without callbacks a change of playback time
	// does, noted in seenTime. readSeq is the frame Frame or a polling
	// Next last copied.
	seq, readSeq uint64
	latest       stamp
	seenTime     float64

	// The camera is off while paused, and stream is then undefined.
	// starting is set while Resume waits. gen changes whenever Pause, Resume
	// or Close begins, so a waiting Resume can tell it was overtaken.
	constraints      map[string]any
	paused, starting bool
	gen              uint64
	startup          time.Duration

	// Frame callbacks, where the video element offers them. onFrame stays
	// registered until Close. callbackAt is when one last ran, or when the
	// camera last started.
	paced      bool
	callbackAt time.Time
	onFrame    js.Func
	// wokeAt is when wake last played the video. ignore swallows a refusal.
	wokeAt    time.Time
	ignore    js.Func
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
// a goroutine from a user-initiated action: started with go from a syscall/js
// event handler, it asks the browser before the handler returns.
//
// Request does not check the page's user activation; see UserActivation.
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

// Activation is the page's user activation, as the browser reports it in
// navigator.userActivation.
type Activation struct {
	// Known is false where the browser does not report user activation.
	// Active and HasBeenActive are then false too.
	Known bool
	// Active means the user has just clicked, tapped or pressed a key on
	// the page, and the browser's short window for that has not passed.
	Active bool
	// HasBeenActive means the user has done so since the page loaded.
	HasBeenActive bool
}

// UserActivation reads navigator.userActivation.
//
// Request, Open and Resume do not check it. The camera request does not
// need user activation in the Media Capture and Streams specification, and
// with a stored grant there is no prompt at all, so refusing without it
// would refuse calls that work. Read it to explain a refusal: a call made
// without activation that fails with ErrPermissionDenied may have met the
// browser's policy rather than the user's answer, and a button for the user
// to press is the way to try again.
func UserActivation() (a Activation) {
	var err error
	defer func() {
		if err != nil {
			a = Activation{}
		}
	}()
	defer catchJS(&err)
	nav := js.Global().Get("navigator")
	if nav.Type() != js.TypeObject {
		return a
	}
	ua := nav.Get("userActivation")
	if ua.Type() != js.TypeObject {
		return a
	}
	active, ever := ua.Get("isActive"), ua.Get("hasBeenActive")
	if active.Type() != js.TypeBoolean || ever.Type() != js.TypeBoolean {
		return a
	}
	return Activation{Known: true, Active: active.Bool(), HasBeenActive: ever.Bool()}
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
	if !(opts.Aspect >= 0 && opts.Aspect <= 4096) {
		return nil, errors.New("ntcamera: invalid browser frame aspect")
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
	ignore := js.FuncOf(func(js.Value, []js.Value) any { return nil })
	c = &Camera{ignore: ignore, video: video, canvas: canvas, graphics: graphics, width: opts.Width, height: opts.Height, aspect: opts.Aspect, mirror: opts.Mirror, facing: opts.Facing, done: make(chan struct{}), constraints: opts.constraints(), paused: true}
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
// browser's and the system's camera indicator. It also clears the package's
// own canvas, which held the last picture read. Frame then returns nil and
// Next waits. Resume turns the camera on again. Pausing a paused or closed
// camera does nothing.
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

// release stops the tracks, detaches the stream and clears the canvas that
// still holds the last picture read. The caller holds mu.
func (c *Camera) release() {
	c.paused = true
	stream := c.stream
	c.stream = js.Undefined()
	if stream.Truthy() {
		stopTracks(stream)
	}
	c.video.Set("srcObject", js.Null())
	c.clearCanvas()
}

// clearCanvas lets go of the last picture read. Setting a canvas's size
// clears it, and one of no size keeps no pixels. The next read sizes it
// again. The caller holds mu.
func (c *Camera) clearCanvas() {
	c.canvas.Set("width", 0)
	c.canvas.Set("height", 0)
}

// Resume turns a paused or lost camera on with the options given to Open and
// waits for the first picture. Startup reports how long that took. The browser may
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
	case !c.paused && c.stream.Get("active").Bool():
		c.mu.Unlock()
		return nil
	}
	if !c.paused {
		// Capture ended by itself. Let go of the dead stream.
		c.release()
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
	c.presented, c.polled = 0, 0
	c.startup = time.Since(began)
	c.mirrored = c.mirror == MirrorOn || c.mirror == MirrorAuto && c.frontCamera()
	// The first picture is ready and counts as a frame. Frame callbacks get
	// the stall interval from now to start running.
	c.callbackAt = time.Now()
	c.seenTime = c.video.Get("currentTime").Float()
	c.seq++
	c.latest = stamp{time: now()}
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

// frontCamera reports whether the open camera points at the user.
func (c *Camera) frontCamera() bool {
	if tracks := c.stream.Call("getTracks"); tracks.Length() > 0 && tracks.Index(0).Get("getSettings").Type() == js.TypeFunction {
		switch text(tracks.Index(0).Call("getSettings").Get("facingMode")) {
		case "user":
			return true
		case "":
		default:
			return false
		}
	}
	return c.facing == FacingUser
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

// stamp is what the browser said about one frame.
type stamp struct {
	time      time.Duration
	kind      TimeKind
	presented uint64
}

// check reports why the camera has no picture now: io.EOF once closed,
// ErrStreamLost when capture ended by itself, and idle while it is paused or
// starting. A lost stream also clears the last picture read.
func (c *Camera) check() (idle bool, err error) {
	switch {
	case c.closed:
		return true, io.EOF
	case c.paused || c.starting:
		return true, nil
	case !c.stream.Get("active").Bool():
		c.clearCanvas()
		return true, ErrStreamLost
	}
	c.wake()
	return false, nil
}

// wake plays the video again when the browser has paused it, as a phone can
// when it takes the camera away for a while. Nothing else would restart it.
// The browser may refuse, so this tries once in each stall interval.
func (c *Camera) wake() {
	if !c.video.Get("paused").Truthy() || time.Since(c.wokeAt) < stallInterval {
		return
	}
	c.wokeAt = time.Now()
	if playing := c.video.Call("play"); playing.Truthy() && playing.Get("catch").Type() == js.TypeFunction {
		playing.Call("catch", c.ignore)
	}
}

// live reports whether frame callbacks are running. A hidden page can pause
// them, and Next and Latest then follow the playback time.
func (c *Camera) live() bool {
	return c.paced && time.Since(c.callbackAt) < stallInterval
}

// observe counts a frame when the playback time has moved. It stands in for
// frame callbacks while they are not running.
func (c *Camera) observe() {
	if c.live() || c.video.Get("readyState").Int() < 2 {
		return
	}
	if t := c.video.Get("currentTime").Float(); t != c.seenTime {
		c.seenTime = t
		c.seq++
		c.latest = stamp{time: now()}
	}
}

// describe fills in how the newest frame is to be shown. It reports false
// before the camera has a picture.
func (c *Camera) describe(s *Sample) bool {
	w, h := c.video.Get("videoWidth").Int(), c.video.Get("videoHeight").Int()
	if c.seq == 0 || w < 1 || h < 1 {
		return false
	}
	s.Time, s.Kind, s.Presented = c.latest.time, c.latest.kind, c.latest.presented
	s.Seq, s.Dropped = c.seq, c.dropped
	s.Source, s.Width, s.Height = c.video, w, h
	s.Crop, s.Mirrored = cropRect(w, h, c.aspect), c.mirrored
	return true
}

// cropRect returns the largest centered rectangle of the shape aspect, width
// over height, in a w by h picture. An aspect of zero keeps the whole picture.
func cropRect(w, h int, aspect float64) image.Rectangle {
	if aspect > 0 && float64(w) > float64(h)*aspect {
		cw := min(max(int(float64(h)*aspect+0.5), 1), w)
		x := (w - cw) / 2
		return image.Rect(x, 0, x+cw, h)
	}
	if aspect > 0 {
		ch := min(max(int(float64(w)/aspect+0.5), 1), h)
		y := (h - ch) / 2
		return image.Rect(0, y, w, y+ch)
	}
	return image.Rect(0, 0, w, h)
}

// Latest describes the newest camera frame without copying its pixels. Call
// it from the render loop and act when Seq has changed. The Sample has a zero
// Seq while the camera is paused or has no picture yet. After Close it returns
// io.EOF, and ErrStreamLost when the browser or the device ended capture.
func (c *Camera) Latest() (s Sample, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer catchJS(&err)
	if idle, err := c.check(); idle {
		return s, err
	}
	c.observe()
	if !c.describe(&s) {
		return Sample{}, nil
	}
	return s, nil
}

// Frame copies the newest camera frame into an owned RGBA image, cropped and
// mirrored as Options asked. It returns nil, nil when there is no frame newer
// than the last one it returned, and while the camera is paused. After Close
// it returns io.EOF. When the browser or the device ended capture it returns
// ErrStreamLost.
func (c *Camera) Frame() (img *image.RGBA, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.poll(nil)
}

// FrameInto copies the newest camera frame into dst, as Frame does, and
// reports whether there was one. It reuses dst's pixel memory only when dst
// looks as image.NewRGBA makes a picture: bounds that start at the origin,
// and packed rows that cover exactly those bounds (Stride is four bytes
// times the width and len(Pix) is Stride times the height); and only when
// the frame is no larger than dst. It never writes past len(dst.Pix).
// Otherwise, as for a SubImage cut from inside or at the bottom of its
// parent, whose memory belongs to the parent, it gives dst new memory and
// leaves the old memory untouched. Go cannot tell whether a slice's memory
// is shared, so a picture that passes the check and still shares it is
// written through: a full-width bottom band whose bounds start at the
// origin, cut from a picture whose bounds start above it, or a picture
// built by hand over shared memory. Either way it sets dst's bounds to the
// frame's size, from the origin, and its stride to four bytes a pixel, so
// dst changes size with the picture, as when a phone is turned: a frame the
// same size as the last reuses the memory, and a larger one after a smaller
// one takes new memory. It returns false and leaves dst alone when there is
// no frame newer than the last one Frame or FrameInto returned, and while
// the camera is paused. After Close it returns io.EOF, and ErrStreamLost when the
// browser or the device ended capture. A nil dst is an error.
//
// Go then allocates nothing for a frame that fits. The browser still makes
// a new ImageData for each read: a 2D canvas cannot read into an existing
// one.
func (c *Camera) FrameInto(dst *image.RGBA) (bool, error) {
	if dst == nil {
		return false, errors.New("ntcamera: FrameInto needs a picture to copy into")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	img, err := c.poll(dst)
	return img != nil, err
}

// poll reads the newest frame into dst, or a new image when dst is nil, if
// it is newer than the last one read.
func (c *Camera) poll(dst *image.RGBA) (img *image.RGBA, err error) {
	defer catchJS(&err)
	if idle, err := c.check(); idle {
		return nil, err
	}
	c.observe()
	if c.seq == c.readSeq {
		return nil, nil
	}
	seq := c.seq
	if img, err = c.read(dst); img != nil {
		c.readSeq = seq
	}
	return img, err
}

// read copies the video's current picture into dst, reusing its memory when
// that is large enough, or into a new image when dst is nil. It returns nil
// before the video has a picture. One drawImage call crops, mirrors and
// scales it.
func (c *Camera) read(dst *image.RGBA) (*image.RGBA, error) {
	vw, vh := c.video.Get("videoWidth").Int(), c.video.Get("videoHeight").Int()
	if vw < 1 || vh < 1 {
		return nil, nil
	}
	crop := cropRect(vw, vh, c.aspect)
	cw, ch := crop.Dx(), crop.Dy()
	// The longer bound applies to the picture's longer side.
	boundW, boundH := max(c.width, c.height), min(c.width, c.height)
	if ch > cw {
		boundW, boundH = boundH, boundW
	}
	w, h := min(boundW, cw), min(boundH, ch)
	if int64(w)*int64(ch) > int64(h)*int64(cw) {
		w = max(1, int(int64(cw)*int64(h)/int64(ch)))
	} else {
		h = max(1, int(int64(ch)*int64(w)/int64(cw)))
	}
	if c.canvas.Get("width").Int() != w || c.canvas.Get("height").Int() != h {
		c.canvas.Set("width", w)
		c.canvas.Set("height", h)
	}
	if c.mirrored {
		c.graphics.Call("setTransform", -1, 0, 0, 1, w, 0)
	} else {
		c.graphics.Call("setTransform", 1, 0, 0, 1, 0, 0)
	}
	c.graphics.Call("drawImage", c.video, crop.Min.X, crop.Min.Y, cw, ch, 0, 0, w, h)
	data := c.graphics.Call("getImageData", 0, 0, w, h).Get("data")
	n := w * h * 4
	if data.Length() != n {
		return nil, errors.New("ntcamera: incomplete canvas readback")
	}
	// Reuse only pixels dst looks to own: bounds from the origin and packed
	// rows that cover exactly them, as image.NewRGBA makes them, and never
	// past their length. A SubImage shares its parent's memory, and one cut
	// at the bottom of its parent is packed and exactly as long as its rows,
	// but its bounds do not start at the origin. A slice's capacity can run
	// past its length. Neither is written beyond the picture's own pixels.
	var pix []byte
	if dst != nil && dst.Rect.Min == (image.Point{}) && dst.Stride == 4*dst.Rect.Dx() && len(dst.Pix) == dst.Stride*dst.Rect.Dy() && n <= len(dst.Pix) {
		pix = dst.Pix[:n]
	} else {
		pix = make([]byte, n)
	}
	if js.CopyBytesToGo(pix, data) != n {
		return nil, errors.New("ntcamera: incomplete canvas readback")
	}
	if dst == nil {
		dst = new(image.RGBA)
	}
	dst.Pix, dst.Stride, dst.Rect = pix, 4*w, image.Rect(0, 0, w, h)
	return dst, nil
}

// Next waits for the next frame and returns it with its time. Where the
// browser runs a callback for each presented frame, Next reads the picture
// inside that callback, so Image and Time describe the same frame. Elsewhere,
// and whenever those callbacks stop arriving, it polls as Frame does and
// reports the time of the read. While the camera is paused it waits. Close
// ends a waiting call with io.EOF. Only one call may wait at a time.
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
	if !c.live() {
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
		if c.live() {
			c.mu.Unlock()
			continue
		}
		// The browser paused the callbacks, as it may for a hidden page,
		// or does not run them for a detached element. Poll until one
		// runs again.
		ticker.Reset(pollInterval)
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
	if s.Image, err = c.poll(nil); s.Image == nil {
		return Sample{}, err
	}
	// The count of presented frames is unknown for a polled frame. The
	// next callback subtracts the polled pictures from the frames it missed.
	c.polled++
	c.describe(&s)
	s.Time, s.Kind, s.Presented = now(), TimeDelivery, 0
	return s, nil
}

func (c *Camera) frameCallback(_ js.Value, args []js.Value) any {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || !c.paced {
		return nil
	}
	s, err := c.presentedFrame(args)
	if c.waiter != nil && (err != nil || s.Image != nil) {
		c.waiter <- sampled{s, err}
		c.waiter = nil
	}
	return nil
}

// presentedFrame asks for the following frame, notes this one, and reads it
// if a Next call is waiting for it.
func (c *Camera) presentedFrame(args []js.Value) (s Sample, err error) {
	defer catchJS(&err)
	c.handle = c.video.Call("requestVideoFrameCallback", c.onFrame)
	if c.paused || c.starting || len(args) < 2 || args[1].Type() != js.TypeObject {
		return s, nil
	}
	metadata := args[1]
	c.callbackAt = time.Now()
	c.seq++
	c.latest = stamp{time: now()}
	if t, ok := number(metadata.Get("captureTime")); ok {
		c.latest.time, c.latest.kind = milliseconds(t), TimeCapture
	} else if t, ok := number(metadata.Get("presentationTime")); ok {
		c.latest.time, c.latest.kind = milliseconds(t), TimePresentation
	}
	if n, ok := number(metadata.Get("presentedFrames")); ok && n > 0 {
		c.latest.presented = uint64(n)
	}
	if c.waiter == nil {
		return s, nil
	}
	if !c.stream.Get("active").Bool() {
		c.clearCanvas()
		return s, ErrStreamLost
	}
	seq := c.seq
	if s.Image, err = c.read(nil); s.Image == nil {
		return Sample{}, err
	}
	c.readSeq = seq
	if n := c.latest.presented; n > 0 {
		if missed := n - c.presented - 1; c.presented != 0 && n > c.presented && missed > c.polled {
			c.dropped += missed - c.polled
		}
	}
	c.presented, c.polled = c.latest.presented, 0
	c.describe(&s)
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

// Close stops every acquired track, detaches the stream, clears the canvas
// that held the last picture read, and ends a waiting Next.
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
		c.ignore.Release()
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
