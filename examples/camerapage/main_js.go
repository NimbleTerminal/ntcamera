//go:build js && wasm

// Command camerapage is a plain web page for trying ntcamera/browser on a
// phone. Its buttons request permission, start, pause, resume and close the
// camera. It shows what the browser delivered and what each way of taking a
// frame costs, and keeps a log that can be sent back to the machine serving
// the page.
package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"strconv"
	"strings"
	"syscall/js"
	"time"

	"nimbleterminal.dev/ntcamera/browser"
)

var (
	global = js.Global()
	doc    = global.Get("document")
)

func now() float64 { return global.Get("performance").Call("now").Float() }

func logf(format string, args ...any) { global.Call("pageLog", fmt.Sprintf(format, args...)) }

func element(id string) js.Value { return doc.Call("getElementById", id) }

// activation describes the page's user activation for the log.
func activation() string {
	a := browser.UserActivation()
	if !a.Known {
		return "user activation not reported"
	}
	return fmt.Sprintf("user activation: active %v, since load %v", a.Active, a.HasBeenActive)
}

// page holds the one camera the buttons act on. The browser runs Go on one
// thread, so the handlers' goroutines take turns and need no lock. busy keeps
// a second button press out while one waits on the browser.
type page struct {
	cam  *browser.Camera
	stop context.CancelFunc
	busy bool
}

func main() {
	p := new(page)
	for id, action := range map[string]func(){
		"request": p.request,
		"start":   p.start,
		"pause":   p.pause,
		"resume":  p.resume,
		"close":   p.close,
	} {
		element(id).Call("addEventListener", "click", js.FuncOf(func(js.Value, []js.Value) any {
			// Open waits on promises, which settle only after this
			// handler returns. Go runs the goroutine up to that first
			// wait before the handler returns, so the camera is asked
			// for within the tap.
			go action()
			return nil
		}))
	}
	element("path").Call("addEventListener", "change", js.FuncOf(func(js.Value, []js.Value) any {
		if p.cam != nil && !p.busy {
			p.stop()
			p.run(now(), "Path change")
		}
		return nil
	}))
	logf("page ready")
	global.Call("pageReady")
	select {}
}

func (p *page) options() browser.Options {
	w, h, _ := strings.Cut(element("size").Get("value").String(), "x")
	opts := browser.Options{FrameRate: 30}
	opts.Width, _ = strconv.Atoi(w)
	opts.Height, _ = strconv.Atoi(h)
	opts.Aspect, _ = strconv.ParseFloat(element("aspect").Get("value").String(), 64)
	switch element("facing").Get("value").String() {
	case "user":
		opts.Facing = browser.FacingUser
	case "environment":
		opts.Facing = browser.FacingEnvironment
	}
	return opts
}

func reason(err error) string {
	for text, target := range map[string]error{
		"permission denied":        browser.ErrPermissionDenied,
		"no such camera":           browser.ErrNoCamera,
		"camera in use":            browser.ErrCameraInUse,
		"not a secure page":        browser.ErrInsecureContext,
		"browser cannot capture":   browser.ErrUnsupported,
		"stream lost":              browser.ErrStreamLost,
		"no answer in two minutes": context.DeadlineExceeded,
	} {
		if errors.Is(err, target) {
			return " [" + text + "]"
		}
	}
	return ""
}

// wait bounds how long the page waits on the browser and the user.
func wait() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Minute)
}

// request asks for permission and leaves the camera off.
func (p *page) request() {
	if p.busy || p.cam != nil {
		logf("Request: ignored, the camera is open or opening")
		return
	}
	p.busy = true
	defer func() { p.busy = false }()
	global.Call("pagePermission", "before Request")
	logf("Request: %s", activation())
	ctx, cancel := wait()
	defer cancel()
	start := now()
	if err := browser.Request(ctx, p.options()); err != nil {
		logf("Request: failed after %.0f ms: %v%s", now()-start, err, reason(err))
		return
	}
	logf("Request: granted after %.0f ms. The camera indicator should be off", now()-start)
	global.Call("pagePermission", "after Request")
}

func (p *page) start() {
	if p.busy || p.cam != nil {
		logf("Start: ignored, the camera is open or opening. Use Resume after Pause")
		return
	}
	p.busy = true
	defer func() { p.busy = false }()
	ctx, cancel := wait()
	defer cancel()
	opts := p.options()
	logf("Start: %s", activation())
	pressed := now()
	cam, err := browser.Open(ctx, opts)
	if err != nil {
		logf("Start: failed after %.0f ms: %v%s", now()-pressed, err, reason(err))
		return
	}
	logf("Start: first picture ready after %d ms (asked for facing %v, %dx%d at %g fps)", cam.Startup().Milliseconds(), opts.Facing, opts.Width, opts.Height, opts.FrameRate)
	p.cam = cam
	p.watchPage()
	p.run(pressed, "Start")
}

func (p *page) watchPage() {
	attach := element("attach").Get("checked").Bool()
	global.Call("pageWatch", p.cam.Video(), attach)
}

// pause turns the camera off and keeps it for Resume.
func (p *page) pause() {
	if p.busy || p.cam == nil {
		logf("Pause: ignored, no camera is open")
		return
	}
	if err := p.cam.Pause(); err != nil {
		logf("Pause: %v", err)
		return
	}
	logf("Pause: track stopped. The camera indicator should be off")
}

func (p *page) resume() {
	if p.busy || p.cam == nil {
		logf("Resume: ignored, no camera is open. Use Start")
		return
	}
	if p.cam.State() != browser.StatePaused {
		logf("Resume: ignored, the camera is not paused")
		return
	}
	p.busy = true
	defer func() { p.busy = false }()
	ctx, cancel := wait()
	defer cancel()
	pressed := now()
	if err := p.cam.Resume(ctx); err != nil {
		logf("Resume: failed after %.0f ms: %v%s", now()-pressed, err, reason(err))
		return
	}
	logf("Resume: first picture ready after %d ms", p.cam.Startup().Milliseconds())
	// The new stream has a new track for the page to listen to.
	p.watchPage()
}

func (p *page) close() {
	if p.busy || p.cam == nil {
		logf("Close: ignored, no camera is open")
		return
	}
	p.stop()
	global.Call("pageUnwatch")
	p.cam.Close()
	p.cam = nil
	logf("Close: camera released. The camera indicator should be off")
	global.Call("pageStatus", "camera off")
}

// run starts taking frames by the selected path and reporting on them.
func (p *page) run(pressed float64, verb string) {
	ctx, cancel := context.WithCancel(context.Background())
	p.stop = cancel
	path := element("path").Get("value").String()
	m := &meter{path: path, pressed: pressed, verb: verb}
	go watch(ctx, p.cam, m)
	switch path {
	case "next":
		go takeNext(ctx, p.cam, m)
	case "frame", "frame-into":
		go takeFrame(ctx, p.cam, m, path == "frame-into")
	case "gpu-video", "gpu-videoframe", "gpu-crop":
		takeGPU(ctx, m, p.cam, path)
	}
}

// takeNext receives every frame with its time, as pixels in Go memory.
func takeNext(ctx context.Context, cam *browser.Camera, m *meter) {
	kinds := [...]string{"delivery time (polled)", "presentation time", "capture time"}
	for {
		s, err := cam.Next(ctx)
		if err != nil {
			if ctx.Err() == nil {
				logf("Next ended: %v", err)
			}
			return
		}
		t := now()
		m.detail = fmt.Sprintf("%s, out %dx%d of %dx%d, dropped %d", kinds[s.Kind], s.Image.Rect.Dx(), s.Image.Rect.Dy(), s.Width, s.Height, s.Dropped)
		m.add(t, 1, t-float64(s.Time)/float64(time.Millisecond), 0, "lag")
	}
}

// takeFrame polls for the newest picture and times the copy into Go memory:
// a new picture each time with Frame, or with into, one picture that
// FrameInto reuses.
func takeFrame(ctx context.Context, cam *browser.Camera, m *meter, into bool) {
	tick := time.NewTicker(time.Second / 60)
	defer tick.Stop()
	var kept image.RGBA
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		start := now()
		var img *image.RGBA
		var err error
		if into {
			var ok bool
			if ok, err = cam.FrameInto(&kept); ok {
				img = &kept
			}
		} else {
			img, err = cam.Frame()
		}
		if err != nil {
			if ctx.Err() == nil {
				logf("Frame ended: %v", err)
			}
			return
		}
		if img != nil {
			t := now()
			m.detail = fmt.Sprintf("out %dx%d", img.Rect.Dx(), img.Rect.Dy())
			m.add(t, 1, t-start, 0, "copy")
		}
	}
}

// takeGPU is a renderer's loop without the drawing. On each animation frame
// it asks Latest for the newest camera frame and, when that is a new one, has
// the page upload the source to a WebGPU texture. No pixels pass through Go.
//
// A renderer uploads the whole picture, from the video element or a VideoFrame
// made from it, and samples the crop with Sample.TexCoords. The gpu-crop path
// copies only the crop rectangle instead, to check a browser: that copy kills
// the page in iPhone Safari 27.2.
func takeGPU(ctx context.Context, m *meter, cam *browser.Camera, path string) {
	run := global.Call("pageGPUStart")
	var seq uint64
	failed := ""
	var frame js.Func
	frame = js.FuncOf(func(js.Value, []js.Value) any {
		if ctx.Err() != nil {
			global.Call("pageGPUStop", run)
			frame.Release()
			return nil
		}
		global.Call("requestAnimationFrame", frame)
		s, err := cam.Latest()
		if err != nil || s.Seq == 0 || s.Seq == seq {
			return nil
		}
		x, y, w, h, origin := 0, 0, s.Width, s.Height, false
		if path == "gpu-crop" {
			x, y, w, h, origin = s.Crop.Min.X, s.Crop.Min.Y, s.Crop.Dx(), s.Crop.Dy(), true
		}
		cost := global.Call("pageGPUUpload", run, s.Source, x, y, w, h, path == "gpu-videoframe", origin).Float()
		got := global.Call("pageGPUTake", run)
		if text := got.Get("error").String(); text != "" && text != failed {
			failed = text
			logf("GPU upload failed: %s", text)
		}
		if cost < 0 {
			return nil
		}
		skipped := ""
		if seq != 0 && s.Seq > seq+1 {
			m.skipped += s.Seq - seq - 1
		}
		if m.skipped > 0 {
			skipped = fmt.Sprintf(", skipped %d", m.skipped)
		}
		seq = s.Seq
		if done := got.Get("doneCount").Int(); done > 0 {
			m.done = fmt.Sprintf(", GPU finished after %.1f ms", got.Get("doneSum").Float()/float64(done))
		}
		left, top, right, bottom := s.TexCoords()
		m.detail = fmt.Sprintf("texture %dx%d, crop at u %.3f to %.3f, v %.3f to %.3f%s%s", w, h, left, right, top, bottom, skipped, m.done)
		m.add(now(), 1, cost, 0, "upload call")
		return nil
	})
	global.Call("requestAnimationFrame", frame)
}

// meter counts frames and what each cost over the last second for the status
// line and over five seconds for the log.
type meter struct {
	path, verb, detail, unit, done string
	skipped                        uint64
	pressed, last                  float64
	started                        bool
	second, five                   window
}

type window struct {
	frames   int
	sum, max float64
}

func (w *window) add(frames int, sum, worst float64) {
	w.frames += frames
	w.sum += sum
	w.max = max(w.max, worst)
}

// add records frames that arrived at time t. sum is their total cost in
// milliseconds and worst the largest, or zero when frames is one.
func (m *meter) add(t float64, frames int, sum, worst float64, unit string) {
	if worst == 0 {
		worst = sum
	}
	if !m.started {
		m.started = true
		logf("%s: first frame %.0f ms after the button, by path %q", m.verb, t-m.pressed, m.path)
	} else if gap := t - m.last; gap > 1000 {
		logf("frames resumed after a gap of %.0f ms", gap)
	}
	m.last, m.unit = t, unit
	m.second.add(frames, sum, worst)
	m.five.add(frames, sum, worst)
}

func (m *meter) take(w *window, seconds float64) string {
	if m.path == "off" {
		return "path off: preview only"
	}
	if w.frames == 0 {
		return fmt.Sprintf("path %s: no frames", m.path)
	}
	text := fmt.Sprintf("path %s: %.1f fps, %s mean %.2f ms, max %.2f ms, %s", m.path, float64(w.frames)/seconds, m.unit, w.sum/float64(w.frames), w.max, m.detail)
	*w = window{}
	return text
}

// watch reports the camera's state and settings when they change, the meter
// every second on the status line, and every five seconds in the log.
func watch(ctx context.Context, cam *browser.Camera, m *meter) {
	states := [...]string{"live", "interrupted", "closed", "paused", "starting", "lost"}
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	state := browser.State(-1)
	var settings browser.Settings
	for n := 1; ; n++ {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if ctx.Err() != nil {
			return
		}
		if got := cam.State(); got != state {
			state = got
			logf("state: %s", states[state])
		}
		got := cam.Settings()
		got.DeviceID = "" // an identifier for this device and site: keep it out of the log
		if got != settings {
			settings = got
			logf("settings: %dx%d at %.4g fps, facing %v, label %q", got.Width, got.Height, got.FrameRate, got.Facing, got.Label)
		}
		if s, err := cam.Latest(); err == nil && s.Seq != 0 {
			global.Call("pageView", s.Crop.Min.X, s.Crop.Min.Y, s.Crop.Dx(), s.Crop.Dy(), s.Mirrored)
		}
		if n%4 != 0 {
			continue
		}
		line := m.take(&m.second, 1)
		global.Call("pageStatus", fmt.Sprintf("%s  %dx%d at %.4g fps  facing %v\n%s", states[state], settings.Width, settings.Height, settings.FrameRate, settings.Facing, line))
		if n%20 == 0 {
			logf("stats: %s", m.take(&m.five, 5))
		}
	}
}
