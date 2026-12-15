package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"nimbleterminal.dev/booba"
	"nimbleterminal.dev/ntimgui"
	"nimbleterminal.dev/ntpicture"
)

type cameraSession struct {
	cancel context.CancelFunc
	latest atomic.Pointer[image.RGBA]
	done   chan error
}

type renderJob struct {
	source     *image.RGBA
	controls   controls
	generation uint64
}
type rendered struct {
	generation uint64
	live       bool
	image      *image.NRGBA
	err        error
}
type tick time.Time
type pickCenter struct{ x, y float64 }

type lab struct {
	ctx               context.Context
	device            string
	ui                *ntimgui.Context
	glyph             *ntimgui.GlyphBackend
	width, height     int
	activeTab         int
	controls          controls
	sample            *image.RGBA
	session           *cameraSession
	captures          sync.WaitGroup
	status, gpuStatus string
	preview           *ntpicture.Picture
	panelPicture      *ntpicture.Picture
	raster            *ntimgui.RasterBackend
	jobs              chan renderJob
	last              renderJob
	generation        uint64
	gpuFailed         bool
	pointer           pixelMouse
}

func newLab(ctx context.Context, device string) *lab {
	m := &lab{ctx: ctx, device: device, controls: neutral, width: 48, height: 20,
		ui:    ntimgui.New(ntimgui.WithScreenSize(48, 20), ntimgui.WithTheme(ntimgui.HUDTheme())),
		glyph: ntimgui.NewGlyphBackend(48, 20), sample: colorBars(), jobs: make(chan renderJob, 1),
		status: "Color bars", gpuStatus: "Starting WebGPU"}
	if nativeTerminal {
		m.preview = ntpicture.New(ntpicture.Options{AutoMode: true, StableID: true,
			Render: ntpicture.Config{Fit: ntpicture.FitContain, MaxRasterPixels: 960 * 540}})
		m.panelPicture = ntpicture.New(ntpicture.Options{Session: m.preview.Session(), HostGeometry: true, StableID: true,
			Render: ntpicture.Config{Fit: ntpicture.FitFill, MaxRasterPixels: 960 * 540}})
		m.raster = ntimgui.NewRasterBackend(9, 18)
	}
	m.panel()
	return m
}

func colorBars() *image.RGBA {
	bars := []color.RGBA{{210, 210, 210, 255}, {210, 210, 0, 255}, {0, 210, 210, 255}, {0, 210, 0, 255}, {210, 0, 210, 255}, {210, 0, 0, 255}, {0, 0, 210, 255}}
	img := image.NewRGBA(image.Rect(0, 0, 480, 360))
	for y := range 360 {
		for x := range 480 {
			c := bars[x*len(bars)/480]
			if y >= 270 {
				v := uint8(x * 255 / 479)
				c = color.RGBA{v, v, v, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func (m *lab) toggleCamera() {
	if m.session != nil {
		m.stopCamera()
		return
	}
	if m.gpuFailed {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	s := &cameraSession{cancel: cancel, done: make(chan error, 1)}
	m.session = s
	m.status = "Opening camera…"
	m.captures.Go(func() { s.done <- capture(ctx, m.device, s.latest.Store) })
}

func (m *lab) stopCamera() {
	if m.session != nil {
		m.session.cancel()
		m.session = nil
	}
	m.status = "Color bars"
	m.generation++
	clearCanvas()
}

func (m *lab) panel() {
	m.ui.BeginFrame()
	if m.ui.BeginPanel("Camera controls", ntimgui.NewRect(0, 0, m.width, min(m.height, 15)), ntimgui.WithDraggable(false), ntimgui.WithCollapsible(false)) {
		label := "Enable camera [C]"
		if m.session != nil {
			label = "Stop camera [C]"
		}
		if !m.gpuFailed && m.ui.Button(label) {
			m.toggleCamera()
		}
		m.ui.Text("%s", m.status)
		m.ui.Separator()
		m.ui.TabBar("adjustments", &m.activeTab, []string{"Color", "Effects"})
		if m.activeTab == 0 {
			m.ui.SliderFloat("Exposure", &m.controls.exposure, -2, 2, "%+.1f EV")
			m.ui.SliderFloat("Contrast", &m.controls.contrast, 0, 2, "%.2f")
			m.ui.SliderFloat("Saturation", &m.controls.saturation, 0, 2, "%.2f")
			m.ui.Checkbox("Mirror", &m.controls.mirror)
		} else {
			m.ui.SliderFloat("Blur radius", &m.controls.blurRadius, 0, 6, "%.1f px")
			m.ui.SliderFloat("Swirl", &m.controls.swirlDegrees, -360, 360, "%+.0f°")
			m.ui.SliderFloat("Center X", &m.controls.centerX, 0, 100, "%.0f%%")
			m.ui.SliderFloat("Center Y", &m.controls.centerY, 0, 100, "%.0f%%")
		}
		if m.ui.Button("Reset all [R]") {
			m.controls = neutral
		}
		m.ui.Separator()
		status := m.gpuStatus
		if nativeTerminal && m.gpuStatus == "WebGPU active" {
			if m.preview.Mode() == ntpicture.PictureKitty {
				status += " · Kitty raster"
			} else {
				status += " · glyph preview"
			}
		}
		m.ui.Text("%s", status)
	}
	m.ui.EndPanel()
	m.ui.EndFrame()
}

func nextTick() tea.Cmd {
	return tea.Tick(time.Second/12, func(t time.Time) tea.Msg { return tick(t) })
}
func (m *lab) Init() tea.Cmd {
	if nativeTerminal {
		return tea.Batch(nextTick(), m.preview.Init(), m.preview.SetSize(m.width, max(0, m.height-15)), tea.Raw(pixelMouseQuery))
	}
	return nextTick()
}

func (m *lab) submit() {
	src := m.sample
	if s := m.session; s != nil {
		select {
		case err := <-s.done:
			m.stopCamera()
			m.status = cameraMessage(err)
		default:
			if img := s.latest.Load(); img != nil {
				src = img
				m.status = "Camera live"
			}
		}
	}
	job := renderJob{src, m.controls, m.generation}
	if job == m.last || m.gpuFailed {
		return
	}
	select {
	case m.jobs <- job:
		m.last = job
	default:
	}
}

func (m *lab) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	generation := m.generation
	if nativeTerminal {
		cmds = append(cmds, m.preview.Update(msg), m.panelPicture.Update(msg))
		if seq := m.pointer.update(msg); seq != "" {
			cmds = append(cmds, tea.Raw(seq))
		}
		m.ui.SetPixelMouse(m.pointer.cellSize())
	}
	oldStatus, oldGPU := m.status, m.gpuStatus
	oldTab, oldControls := m.activeTab, m.controls
	switch v := msg.(type) {
	case pickCenter:
		if m.activeTab == 1 {
			m.controls.centerX, m.controls.centerY = v.x, v.y
		}
	case tick:
		m.submit()
		cmds = append(cmds, nextTick())
	case rendered:
		if v.generation != m.generation {
			break
		}
		if v.err != nil {
			m.gpuFailed = true
			m.stopCamera()
			m.gpuStatus = "WebGPU unavailable"
			if nativeTerminal {
				m.status = v.err.Error()
			}
			showError(v.err)
		} else {
			m.gpuStatus = "WebGPU active"
			if nativeTerminal {
				cmds = append(cmds, m.preview.SetImageImmutable(v.image))
			} else {
				source := "Color bars"
				if v.live {
					source = "Camera live"
				}
				presentCanvas(v.image, source)
			}
			if m.controls != m.last.controls {
				m.submit()
			}
		}
	case tea.WindowSizeMsg:
		m.width, m.height = max(1, v.Width), max(1, v.Height)
		m.ui.SetScreenSize(m.width, m.height)
		m.glyph.Resize(m.width, min(15, m.height))
		if nativeTerminal {
			cmds = append(cmds, m.preview.SetSize(m.width, max(0, m.height-15)))
		}
		m.last = renderJob{}
	case tea.KeyPressMsg:
		switch v.String() {
		case "q", "Q", "ctrl+c":
			if nativeTerminal {
				return m, tea.Sequence(m.panelPicture.Close(), m.preview.Close(), tea.Quit)
			}
		case "c", "C":
			m.toggleCamera()
		case "r", "R":
			m.controls = neutral
		}
	}
	input := m.ui.ProcessInput(msg)
	m.panel()
	if m.controls != oldControls {
		m.submit()
	}
	if m.activeTab != oldTab || m.controls.centerX != oldControls.centerX || m.controls.centerY != oldControls.centerY {
		updatePicker(m.activeTab == 1, m.controls.centerX, m.controls.centerY)
	}
	if nativeTerminal && generation != m.generation {
		cmds = append(cmds, m.preview.SetImageImmutable(nil))
	}
	if nativeTerminal {
		changed := input || oldTab != m.activeTab || oldControls != m.controls || oldStatus != m.status || oldGPU != m.gpuStatus
		cmds = append(cmds, m.updatePanelImage(changed))
	}
	return m, tea.Batch(cmds...)
}

// The preview owns terminal discovery. Submit the controls with the same cell
// geometry so their raster placement and ntimgui mouse hitboxes line up.
func (m *lab) updatePanelImage(changed bool) tea.Cmd {
	mode := m.preview.Mode()
	cw, ch := m.preview.CellPixelSize()
	rows := min(15, m.height)
	cols, lastRows := m.panelPicture.Size()
	oldCW, oldCH := m.panelPicture.CellPixelSize()
	if mode != ntpicture.PictureKitty {
		if m.panelPicture.Mode() == ntpicture.PictureKitty {
			return m.panelPicture.Submit(ntpicture.Frame{Mode: mode, CellWidth: cw, CellHeight: ch})
		}
		return nil
	}
	if !changed && m.panelPicture.Mode() == mode && cols == m.width && lastRows == rows && cw == oldCW && ch == oldCH {
		return nil
	}
	// Keep ntimgui's bitmap font legible and bound allocations independently
	// of the terminal's reported cell size. FitFill maps it to the placement.
	cellW, cellH := min(24, max(7, cw)), min(48, max(13, ch))
	if m.width > ntpicture.MaxImagePixels/(rows*cellH*cellW) {
		return m.panelPicture.SetImageImmutable(nil)
	}
	m.raster.SetCellPixelSize(cellW, cellH)
	pixels := m.raster.RenderToImage(m.width, rows, m.ui.DrawList)
	return m.panelPicture.Submit(ntpicture.Frame{Image: pixels, Immutable: true, Mode: mode, Cols: m.width, Rows: rows, CellWidth: cw, CellHeight: ch})
}

func (m *lab) View() tea.View {
	var s string
	if nativeTerminal && m.preview.Mode() == ntpicture.PictureKitty {
		s = m.panelPicture.View()
	}
	if s == "" {
		s = m.glyph.RenderToString(m.ui.DrawList)
	}
	if nativeTerminal {
		if preview := m.preview.View(); preview != "" {
			s += "\n" + preview
		}
	}
	v := tea.NewView(s)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeAllMotion
	return v
}

func (m *lab) render(send func(tea.Msg)) {
	var f *filter
	var bounds image.Rectangle
	defer func() {
		if f != nil {
			f.close()
		}
	}()
	for {
		select {
		case <-m.ctx.Done():
			return
		case job := <-m.jobs:
			out := rendered{generation: job.generation, live: job.source != m.sample}
			if f == nil || bounds != job.source.Bounds() {
				if f != nil {
					f.close()
				}
				bounds = job.source.Bounds()
				f, out.err = newFilter(m.ctx, bounds)
			}
			if out.err == nil {
				out.image, out.err = f.apply(m.ctx, job.source, job.controls)
			}
			send(out)
		}
	}
}

func main() {
	device := flag.String("device", "", "camera device (Linux videoN or macOS AVFoundation unique ID)")
	check, pause := false, false
	if nativeTerminal {
		flag.BoolVar(&check, "check-camera", false, "receive two camera frames and exit")
		flag.BoolVar(&pause, "check-pause", false, "pause and play the camera twice, once with a frame held across them, check that each Play starts a new generation and delivers no older frame or picture, and exit")
	}
	flag.Parse()
	if check && pause {
		fmt.Fprintln(os.Stderr, "Use -check-camera or -check-pause, not both.")
		os.Exit(2)
	}
	if check {
		if err := checkCamera(*device); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if pause {
		if err := checkPause(*device); err != nil {
			fmt.Fprintln(os.Stderr, "FAIL:", strings.ReplaceAll(err.Error(), "\n", "; "))
			os.Exit(1)
		}
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := newLab(ctx, *device)
	p := booba.NewProgram(m)
	unbind := bindPicker(p.Send)
	defer unbind()
	done := make(chan struct{})
	go func() { defer close(done); m.render(p.Send) }()
	_, err := p.Run()
	os.Stdout.WriteString(m.pointer.exitSeq())
	m.stopCamera()
	cancel()
	m.captures.Wait()
	<-done
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

// checkCamera exercises the same capture path as the terminal UI without starting a GPU.
func checkCamera(device string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var count int // Capture delivers callbacks serially.
	received := make(chan image.Point, 1)
	err := capture(ctx, device, func(frame *image.RGBA) {
		size := frame.Bounds().Size()
		if size.X < 1 || size.Y < 1 || size.X > 640 || size.Y > 480 {
			return
		}
		if runtime.GOOS == "darwin" && size != image.Pt(640, 480) {
			return
		}
		count++
		if count == 2 {
			received <- size
			cancel()
		}
	})
	if errors.Is(err, context.Canceled) {
		select {
		case size := <-received:
			fmt.Printf("Received two %d×%d RGBA frames from the confined camera worker.\n", size.X, size.Y)
			return nil
		default:
		}
	}
	return err
}
