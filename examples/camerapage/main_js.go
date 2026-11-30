//go:build js && wasm

// Command camerapage is a plain web page for trying ntcamera/browser on a
// phone. Its buttons request permission, start, pause, resume and close the
// camera. It shows what the browser delivered and what each way of taking a
// frame costs, and keeps a log that can be sent back to the machine serving
// the page.
//
// The page stands in for a caller of the package. Request, Pause and Resume
// are built here from Open and Close.
package main

import (
	"context"
	"errors"
	"fmt"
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
		"start":   func() { p.start("Start") },
		"pause":   func() { p.end("Pause") },
		"resume":  func() { p.start("Resume") },
		"close":   func() { p.end("Close") },
	} {
		element(id).Call("addEventListener", "click", js.FuncOf(func(js.Value, []js.Value) any {
			// Open waits on promises, which settle only after this
			// handler returns.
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
	switch element("facing").Get("value").String() {
	case "user":
		opts.Facing = browser.FacingUser
	case "environment":
		opts.Facing = browser.FacingEnvironment
	}
	return opts
}

func (p *page) open(verb string) *browser.Camera {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	opts := p.options()
	start := now()
	cam, err := browser.Open(ctx, opts)
	if err != nil {
		logf("%s: failed after %.0f ms: %v%s", verb, now()-start, err, reason(err))
		return nil
	}
	logf("%s: stream open after %.0f ms (asked for facing %v, %dx%d at %g fps)", verb, now()-start, opts.Facing, opts.Width, opts.Height, opts.FrameRate)
	return cam
}

func reason(err error) string {
	switch {
	case errors.Is(err, browser.ErrPermissionDenied):
		return " [permission denied]"
	case errors.Is(err, browser.ErrDeviceUnavailable):
		return " [camera unavailable]"
	case errors.Is(err, context.DeadlineExceeded):
		return " [no answer in two minutes]"
	}
	return ""
}

// request asks for permission and leaves no live track behind.
func (p *page) request() {
	if p.busy || p.cam != nil {
		logf("Request: ignored, the camera is open or opening")
		return
	}
	p.busy = true
	defer func() { p.busy = false }()
	global.Call("pagePermission", "before Request")
	if cam := p.open("Request"); cam != nil {
		cam.Close()
		logf("Request: granted, track stopped. The camera indicator should be off")
		global.Call("pagePermission", "after Request")
	}
}

func (p *page) start(verb string) {
	if p.busy || p.cam != nil {
		logf("%s: ignored, the camera is open or opening", verb)
		return
	}
	p.busy = true
	defer func() { p.busy = false }()
	pressed := now()
	cam := p.open(verb)
	if cam == nil {
		return
	}
	p.cam = cam
	attach := element("attach").Get("checked").Bool()
	global.Call("pageWatch", cam.Video(), attach, p.options().Facing == browser.FacingUser)
	p.run(pressed, verb)
}

// end closes the camera. Stopping its track is the only way a page can turn
// the camera off, so Pause and Close are the same act.
func (p *page) end(verb string) {
	if p.busy || p.cam == nil {
		logf("%s: ignored, no camera is open", verb)
		return
	}
	p.stop()
	global.Call("pageUnwatch")
	p.cam.Close()
	p.cam = nil
	logf("%s: track stopped. The camera indicator should be off", verb)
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
	case "frame":
		go takeFrame(ctx, p.cam, m)
	case "gpu-video", "gpu-videoframe":
		go takeGPU(ctx, p.cam, m, path == "gpu-videoframe")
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
		m.detail = fmt.Sprintf("%s, out %dx%d, dropped %d", kinds[s.Kind], s.Image.Rect.Dx(), s.Image.Rect.Dy(), s.Dropped)
		m.add(t, 1, t-float64(s.Time)/float64(time.Millisecond), 0, "lag")
	}
}

// takeFrame polls for the newest picture and times the copy into Go memory.
func takeFrame(ctx context.Context, cam *browser.Camera, m *meter) {
	tick := time.NewTicker(time.Second / 60)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		start := now()
		img, err := cam.Frame()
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

// takeGPU has the page upload the video element, or a VideoFrame made from
// it, to a WebGPU texture. No pixels pass through Go.
func takeGPU(ctx context.Context, cam *browser.Camera, m *meter, videoFrame bool) {
	global.Call("pageGPUStart", cam.Video(), videoFrame)
	defer global.Call("pageGPUStop")
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	failed := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		got := global.Call("pageGPUTake")
		if text := got.Get("error").String(); text != "" && text != failed {
			failed = text
			logf("GPU upload failed: %s", text)
		}
		if n := got.Get("frames").Int(); n > 0 {
			m.detail = "texture " + got.Get("size").String()
			if done := got.Get("doneCount").Int(); done > 0 {
				m.detail += fmt.Sprintf(", GPU finished after %.1f ms", got.Get("doneSum").Float()/float64(done))
			}
			t := now()
			if !m.started {
				// The page noted when the first upload ran. This loop
				// only looks four times a second.
				t = got.Get("firstAt").Float()
			}
			m.add(t, n, got.Get("costSum").Float(), got.Get("costMax").Float(), "upload call")
		}
	}
}

// meter counts frames and what each cost over the last second for the status
// line and over five seconds for the log.
type meter struct {
	path, verb, detail, unit string
	pressed, last            float64
	started                  bool
	second, five             window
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
	rate := "fps"
	if m.path == "frame" {
		// A poll can read one camera frame twice, so this is not the
		// camera's rate.
		rate = "reads a second"
	}
	text := fmt.Sprintf("path %s: %.1f %s, %s mean %.2f ms, max %.2f ms, %s", m.path, float64(w.frames)/seconds, rate, m.unit, w.sum/float64(w.frames), w.max, m.detail)
	*w = window{}
	return text
}

// watch reports the camera's state and settings when they change, the meter
// every second on the status line, and every five seconds in the log.
func watch(ctx context.Context, cam *browser.Camera, m *meter) {
	states := [...]string{"live", "muted", "ended"}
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
