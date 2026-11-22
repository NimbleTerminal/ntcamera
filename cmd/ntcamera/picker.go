package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"nimbleterminal.dev/ntcamera"
	"nimbleterminal.dev/ntmediabox"
	"nimbleterminal.dev/ntpicture"
)

type tick time.Time
type modeList struct {
	id     uint64
	ranges []ntcamera.ModeRange
	err    error
}

// Callbacks only replace these slots. The event loop owns the session, picture,
// selection, and statistics. Each new helper gets fresh slots.
type mailbox struct {
	status atomic.Pointer[ntmediabox.Status]
	frame  atomic.Pointer[ntmediabox.Frame]
}

type liveSession interface {
	Gen() uint64
	Dead() <-chan struct{}
	Err() error
	Reconfigure(string, int, int) error
	Close() error
}

func connect(mode ntcamera.Mode, box *mailbox) (liveSession, error) {
	session, err := ntcamera.StartSession(ntcamera.WorkerConfig{}, mode, image.Pt(640, 480),
		func(s ntmediabox.Status) { box.status.Store(&s) },
		func(f ntmediabox.Frame) { box.frame.Store(&f) })
	if err != nil {
		return nil, err
	}
	return session, nil
}

type picker struct {
	devices       []ntcamera.Device
	selected      int
	device        string
	modes         []ntcamera.Mode
	mode          int
	viewModes     bool
	modeCursor    int
	width, height int
	message       string
	picture       *ntpicture.Picture

	probeID       uint64
	cancel        context.CancelFunc
	probes        sync.WaitGroup
	session       liveSession
	connect       func(ntcamera.Mode, *mailbox) (liveSession, error)
	inbox         *mailbox
	seq, baseline uint64
	lastRate      time.Time
	fps           float64
	size          image.Point
}

func newPicker(devices []ntcamera.Device) *picker {
	picture := ntpicture.New(ntpicture.Options{
		AutoMode: true, StableID: true,
		Render: ntpicture.Config{Fit: ntpicture.FitContain, MaxRasterPixels: 640 * 480},
	})
	return &picker{devices: devices, width: 80, height: 24, picture: picture, connect: connect}
}
func nextTick() tea.Cmd {
	return tea.Tick(time.Second/15, func(t time.Time) tea.Msg { return tick(t) })
}
func (m *picker) Init() tea.Cmd { return tea.Batch(m.picture.Init(), nextTick()) }

func (m *picker) release() {
	m.probeID++
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	if m.session != nil {
		m.session.Close()
		m.session = nil
	}
	m.inbox = nil
}
func (m *picker) close() {
	m.release()
	m.probes.Wait()
}

func (m *picker) probe() tea.Cmd {
	m.release()
	m.modes = nil
	m.mode = 0
	m.viewModes = false
	m.size = image.Point{}
	m.message = "Reading camera modes…"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	m.cancel = cancel
	id, device := m.probeID, m.device
	result := make(chan modeList, 1)
	m.probes.Go(func() {
		defer cancel()
		r, err := ntcamera.ListModes(ctx, ntcamera.WorkerConfig{}, device)
		result <- modeList{id, r, err}
	})
	return tea.Batch(m.picture.SetImageImmutable(nil), func() tea.Msg { return <-result })
}

func diagnosis(err error) string {
	switch {
	case errors.Is(err, os.ErrPermission):
		return "Permission denied. Check device permissions or ACL."
	case errors.Is(err, os.ErrNotExist):
		return clean(err.Error()) + " · Check the device and installed helpers."
	default:
		return clean(err.Error())
	}
}

func (m *picker) openMode(i int) tea.Cmd {
	mode := m.modes[i]
	var err error
	if m.session == nil {
		box := new(mailbox)
		m.session, err = m.connect(mode, box)
		m.inbox = box
	} else {
		err = m.session.Reconfigure(mode.Format, mode.Width, mode.Height)
	}
	m.mode = i
	m.seq, m.baseline, m.fps = 0, 0, 0
	m.size = image.Point{}
	m.lastRate = time.Time{}
	m.message = "Opening camera…"
	if err != nil {
		m.release()
		m.message = diagnosis(err)
	}
	return m.picture.SetImageImmutable(nil)
}

func (m *picker) poll(now time.Time) tea.Cmd {
	if m.session == nil {
		return nil
	}
	select {
	case <-m.session.Dead():
		err := m.session.Err()
		if err == nil {
			err = io.EOF
		}
		m.release()
		m.size = image.Point{}
		m.message = "Camera disconnected · " + diagnosis(err)
		return m.picture.SetImageImmutable(nil)
	default:
	}
	gen := m.session.Gen()
	if s := m.inbox.status.Swap(nil); s != nil && s.Gen == gen {
		switch s.State {
		case ntmediabox.Loading:
			m.message = "Waiting for camera permission…"
		case ntmediabox.Failed:
			m.message = clean(s.Err)
			m.size = image.Point{}
			// The next Enter retries in a fresh helper, including after unplug.
			m.release()
			return m.picture.SetImageImmutable(nil)
		case ntmediabox.Playing:
			if m.seq == 0 {
				m.message = "Opened · waiting for first frame"
			}
		}
	}
	var cmd tea.Cmd
	if f := m.inbox.frame.Swap(nil); f != nil && f.Gen == gen {
		m.seq = f.Seq
		m.size = f.Image.Bounds().Size()
		m.message = "Live"
		if m.lastRate.IsZero() {
			m.lastRate = now
			m.baseline = m.seq
		}
		cmd = m.picture.SetImageImmutable(f.Image)
	}
	if !m.lastRate.IsZero() && now.Sub(m.lastRate) >= time.Second {
		m.fps = float64(m.seq-m.baseline) / now.Sub(m.lastRate).Seconds()
		m.lastRate, m.baseline = now, m.seq
	}
	return cmd
}

func (m *picker) back() tea.Cmd {
	m.release()
	m.device, m.message = "", ""
	m.viewModes = false
	m.modes = nil
	return m.picture.SetImageImmutable(nil)
}

func (m *picker) key(key string) tea.Cmd {
	switch key {
	case "q", "ctrl+c":
		m.release()
		return tea.Sequence(m.picture.Close(), tea.Quit)
	case "esc":
		if m.viewModes {
			m.viewModes = false
			return nil
		}
		return m.back()
	case "r":
		if m.device != "" {
			return m.probe()
		}
		id := ""
		if len(m.devices) > 0 {
			id = m.devices[m.selected].ID
		}
		devices, err := ntcamera.ListDevices()
		if err != nil {
			m.message = diagnosis(err)
			return nil
		}
		m.devices, m.message, m.selected = devices, "", 0
		for i, d := range devices {
			if d.ID == id {
				m.selected = i
				break
			}
		}
	case "up", "k", "down", "j":
		step := 1
		if key == "up" || key == "k" {
			step = -1
		}
		if m.viewModes {
			m.modeCursor = min(len(m.modes)-1, max(0, m.modeCursor+step))
		} else if m.device == "" && len(m.devices) > 0 {
			m.selected = min(len(m.devices)-1, max(0, m.selected+step))
		}
	case "enter":
		if m.viewModes {
			m.viewModes = false
			return m.openMode(m.modeCursor)
		}
		if m.device != "" {
			if len(m.modes) > 0 {
				return m.openMode(m.mode)
			}
			return m.probe()
		}
		if len(m.devices) > 0 {
			m.device = m.devices[m.selected].ID
			return m.probe()
		}
	case "m":
		if len(m.modes) > 0 {
			m.viewModes = !m.viewModes
			m.modeCursor = m.mode
		}
	case "left", "right":
		if !m.viewModes && len(m.modes) > 1 {
			step := 1
			if key == "left" {
				step = -1
			}
			return m.openMode((m.mode + step + len(m.modes)) % len(m.modes))
		}
	}
	return nil
}

func (m *picker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	cmds := []tea.Cmd{m.picture.Update(msg)}
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = max(1, v.Width), max(1, v.Height)
		cmds = append(cmds, m.picture.SetSize(m.width, max(0, m.height-4)))
	case tea.KeyPressMsg:
		showingModes := m.viewModes
		cmds = append(cmds, m.key(v.String()))
		if showingModes != m.viewModes {
			cmds = append(cmds, m.picture.SetVisible(!m.viewModes))
		}
	case modeList:
		if v.id != m.probeID {
			break
		}
		if v.err != nil {
			m.message = diagnosis(v.err)
			break
		}
		m.modes = choices(m.device, v.ranges)
		if len(m.modes) == 0 {
			m.message = "No compatible capture sizes"
			break
		}
		cmds = append(cmds, m.openMode(0))
	case tick:
		cmds = append(cmds, m.poll(time.Time(v)), nextTick())
	}
	return m, tea.Batch(cmds...)
}

func (m *picker) View() tea.View {
	var lines []string
	var preview string
	switch {
	case m.device == "":
		lines = []string{"Cameras", "↑↓ select   Enter preview   r rescan   q quit"}
		if len(m.devices) == 0 {
			lines = append(lines, "No video devices found. Connect a camera and press r.")
		}
		lines = append(lines, m.menu(len(m.devices), m.selected, func(i int) string {
			d := m.devices[i]
			return d.Name + " (" + d.ID + ")"
		})...)
		if m.message != "" {
			lines = append(lines, m.message)
		}
	case m.viewModes:
		lines = []string{"Capture modes · " + m.device, "↑↓ select   Enter apply   Esc back"}
		lines = append(lines, m.menu(len(m.modes), m.modeCursor, func(i int) string { return modeName(m.modes[i]) })...)
	default:
		title := m.devices[m.selected].Name + " (" + m.device + ")"
		if len(m.modes) > 0 {
			title += " · " + modeName(m.modes[m.mode])
		}
		status := m.message
		if m.size.X > 0 {
			status += fmt.Sprintf(" · preview %d×%d · %.1f fps", m.size.X, m.size.Y, m.fps)
		}
		lines = []string{title, status, "←→ mode   m modes   Enter retry   r reprobe   Esc devices   q quit"}
		preview = m.picture.View()
	}
	for i, line := range lines {
		lines[i] = ansi.Truncate(clean(line), m.width, "…")
	}
	content := strings.Join(lines[:min(len(lines), m.height)], "\n")
	if preview != "" && m.height > 4 {
		content += "\n" + preview
	}
	v := tea.NewView(content)
	v.AltScreen = true
	return v
}
func modeName(m ntcamera.Mode) string { return fmt.Sprintf("%s %d×%d", m.Format, m.Width, m.Height) }
func (m *picker) menu(count, index int, label func(int) string) []string {
	rows := max(1, m.height-3)
	first := max(0, index-rows+1)
	var lines []string
	for i := first; i < min(count, first+rows); i++ {
		prefix := "  "
		if i == index {
			prefix = "› "
		}
		lines = append(lines, prefix+label(i))
	}
	return lines
}
