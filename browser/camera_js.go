//go:build js && wasm

// Package browser captures video using the browser's camera permission model.
// Open must run in a goroutine when called from a syscall/js event handler so
// the browser event loop can deliver the permission and playback promises.
package browser

import (
	"context"
	"errors"
	"image"
	"io"
	"sync"
	"syscall/js"
)

// Options requests a video device and bounds both dimensions of returned frames.
// An empty DeviceID selects the browser default. Width and Height are required.
type Options struct {
	DeviceID      string
	Width, Height int
}

// Camera owns a MediaStream, a detached video element, and a bounded canvas.
type Camera struct {
	mu                              sync.Mutex
	stream, video, canvas, graphics js.Value
	width, height                   int
	lastTime                        float64
	closed                          bool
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
	promise := nav.Get("mediaDevices").Call("getUserMedia", map[string]any{"video": constraints, "audio": false})
	stream, err := await(ctx, promise, stopTracks)
	if err != nil {
		return nil, err
	}
	c := &Camera{stream: stream, video: video, canvas: canvas, graphics: graphics, width: opts.Width, height: opts.Height, lastTime: -1}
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
		message := "browser media request failed"
		if len(args) > 0 && args[0].Type() == js.TypeObject && args[0].Truthy() {
			if name := args[0].Get("name"); name.Type() == js.TypeString {
				message += " (" + name.String() + ")"
			}
		}
		mu.Lock()
		if !abandoned {
			done <- result{err: errors.New(message)}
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
	defer catchJS(&err)
	if c.closed || !c.stream.Get("active").Bool() {
		return nil, io.EOF
	}
	if c.video.Get("readyState").Int() < 2 {
		return nil, nil
	}
	t := c.video.Get("currentTime").Float()
	vw, vh := c.video.Get("videoWidth").Int(), c.video.Get("videoHeight").Int()
	if t == c.lastTime || vw < 1 || vh < 1 {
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
	img = image.NewRGBA(image.Rect(0, 0, w, h))
	if data.Length() != len(img.Pix) || js.CopyBytesToGo(img.Pix, data) != len(img.Pix) {
		return nil, errors.New("ntcamera: incomplete canvas readback")
	}
	c.lastTime = t
	return img, nil
}

// Close stops every acquired track and detaches the stream.
func (c *Camera) Close() (err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer catchJS(&err)
	if !c.closed {
		stopTracks(c.stream)
		c.video.Set("srcObject", js.Null())
		c.closed = true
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
