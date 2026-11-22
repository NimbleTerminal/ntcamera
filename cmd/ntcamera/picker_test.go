package main

import (
	"image"
	"io"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"nimbleterminal.dev/ntcamera"
	"nimbleterminal.dev/ntmediabox"
)

func TestChoices(t *testing.T) {
	r := ntcamera.ModeRange{Format: "UYVY", Min: image.Pt(160, 120), Max: image.Pt(1280, 720), Step: image.Pt(16, 8)}
	got := choices("video2", []ntcamera.ModeRange{r, r})
	if got[0] != (ntcamera.Mode{Device: "video2", Format: "UYVY", Width: 640, Height: 480}) {
		t.Fatal(got)
	}
	seen := map[ntcamera.Mode]bool{}
	for _, m := range got {
		if seen[m] || (m.Width-r.Min.X)%r.Step.X != 0 || (m.Height-r.Min.Y)%r.Step.Y != 0 {
			t.Fatal(m)
		}
		seen[m] = true
	}
}
func TestAVFoundationChoices(t *testing.T) {
	id := "camera.unique/ID"
	size := image.Pt(641, 481)
	r := ntcamera.ModeRange{Format: "BGRA", Min: size, Max: size, Step: image.Pt(1, 1)}
	got := choices(id, []ntcamera.ModeRange{r})
	want := ntcamera.Mode{Device: id, Format: "BGRA", Width: size.X, Height: size.Y}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("choices = %v, want %v", got, want)
	}
}

func TestPickerSelectionAndLateProbe(t *testing.T) {
	m := newPicker([]ntcamera.Device{{ID: "video0", Name: "Built-in"}, {ID: "video2", Name: "USB camera"}})
	defer m.close()
	m.key("down")
	if m.selected != 1 || m.session != nil || m.device != "" {
		t.Fatal("browsing started capture")
	}
	m.device = "video2"
	m.probeID = 2
	m.Update(modeList{id: 1, ranges: []ntcamera.ModeRange{{}}})
	if len(m.modes) != 0 {
		t.Fatal("used stale probe")
	}
	m.Update(modeList{id: 2})
	if !strings.Contains(m.View().Content, "No compatible") {
		t.Fatal(m.View())
	}
	m.key("esc")
	if m.device != "" || m.session != nil {
		t.Fatal("did not release device")
	}
	m.Update(tea.WindowSizeMsg{Width: 20, Height: 3})
	if len(strings.Split(m.View().Content, "\n")) > 3 {
		t.Fatal("view overflow")
	}
}

type fakeSession struct {
	gen    uint64
	dead   chan struct{}
	closed bool
}

func (s *fakeSession) Gen() uint64                        { return s.gen }
func (s *fakeSession) Dead() <-chan struct{}              { return s.dead }
func (s *fakeSession) Err() error                         { return io.EOF }
func (s *fakeSession) Close() error                       { s.closed = true; return nil }
func (s *fakeSession) Reconfigure(string, int, int) error { s.gen++; return nil }

func TestPreviewSwitchRetryAndDisconnect(t *testing.T) {
	m := newPicker([]ntcamera.Device{{ID: "video0", Name: "Built-in"}, {ID: "video2", Name: "USB"}})
	defer m.close()
	var session *fakeSession
	var opened []string
	m.connect = func(mode ntcamera.Mode, box *mailbox) (liveSession, error) {
		if session != nil && !session.closed {
			t.Fatal("opened another device before closing previous session")
		}
		session = &fakeSession{gen: 1, dead: make(chan struct{})}
		opened = append(opened, mode.Device)
		return session, nil
	}
	ranges := []ntcamera.ModeRange{
		{Format: "YUYV", Min: image.Pt(640, 480), Max: image.Pt(640, 480), Step: image.Pt(1, 1)},
		{Format: "UYVY", Min: image.Pt(320, 240), Max: image.Pt(320, 240), Step: image.Pt(1, 1)},
	}
	enter := func() {
		// Supply an enumerated result as the asynchronous probe would.
		m.device = m.devices[m.selected].ID
		m.Update(modeList{id: m.probeID, ranges: ranges})
	}
	enter()
	now := time.Now()
	m.inbox.status.Store(&ntmediabox.Status{Gen: 1, State: ntmediabox.Playing})
	m.poll(now)
	if !strings.Contains(m.message, "first frame") {
		t.Fatal(m.message)
	}
	img := image.NewRGBA(image.Rect(0, 0, 8, 6))
	m.inbox.frame.Store(&ntmediabox.Frame{Gen: 1, Seq: 1, Image: img})
	m.poll(now)
	m.inbox.frame.Store(&ntmediabox.Frame{Gen: 1, Seq: 25, Image: img})
	m.poll(now.Add(time.Second))
	if m.message != "Live" || m.size != image.Pt(8, 6) || m.fps != 24 {
		t.Fatal(m.View())
	}
	m.key("right")
	m.inbox.frame.Store(&ntmediabox.Frame{Gen: 1, Seq: 26, Image: img})
	m.poll(now)
	if m.size.X != 0 || session.gen != 2 {
		t.Fatal("old frame displayed after mode change")
	}
	m.inbox.status.Store(&ntmediabox.Status{Gen: 2, State: ntmediabox.Failed, Err: "device busy"})
	m.poll(now)
	if !session.closed || m.message != "device busy" {
		t.Fatal(m.View())
	}
	m.key("enter")
	if session.closed || m.session == nil || m.mode != 1 {
		t.Fatal("retry lost selected mode")
	}
	oldBox := m.inbox
	m.key("esc")
	m.key("down")
	enter()
	oldBox.frame.Store(&ntmediabox.Frame{Gen: 1, Seq: 27, Image: img})
	m.poll(now)
	if m.size.X != 0 || strings.Join(opened, ",") != "video0,video0,video2" {
		t.Fatal(opened)
	}
	close(session.dead)
	m.poll(now)
	if !session.closed || !strings.Contains(m.message, "disconnected") {
		t.Fatal(m.View())
	}
}

func TestPickerFlags(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want options
	}{
		{nil, options{}},
		{[]string{"--list"}, options{list: true}},
		{[]string{"-l"}, options{list: true}},
		{[]string{"--list-modes", "camera 1"}, options{device: "camera 1"}},
		{[]string{"-list-modes=video0"}, options{device: "video0"}},
		{[]string{"--list-modes", "-list"}, options{device: "-list"}},
	} {
		got, err := parseOptions(tc.args)
		if err != nil || got != tc.want {
			t.Errorf("parseOptions(%q) = %+v, %v", tc.args, got, err)
		}
	}
	for _, args := range [][]string{{"--list-modes"}, {"--list-modes="}, {"--", "--list"}, {"--list", "--list-modes", "video0"}} {
		if _, err := parseOptions(args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}
