// Package ntcamera streams frames from a camera through a confined media helper.
package ntcamera

import (
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"nimbleterminal.dev/ntmediabox"
)

// Mode identifies one native camera and an exact single-plane capture format.
// Linux accepts a bare V4L2 name and YUYV or UYVY. macOS accepts "default"
// or an AVFoundation unique ID with BGRA output.
type Mode struct {
	Device        string
	Format        string
	Width, Height int
}

// WorkerConfig locates the worker and ntconfine-stage. Empty paths resolve
// beside the host executable, following the ntmediabox deployment convention.
type WorkerConfig struct {
	WorkerPath string
	StagePath  string
}

// ErrUnsupported indicates that this build has no confined native camera backend.
var ErrUnsupported = errors.New("ntcamera: confined capture unsupported on this platform")

func validDevice(device string) bool {
	index, ok := strings.CutPrefix(device, "video")
	if !ok || len(index) == 0 || len(index) > 10 || (len(index) > 1 && index[0] == '0') {
		return false
	}
	for _, digit := range index {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

// OpenRequest builds the camera-v1 protocol payload. Reopen the same device
// with another mode via Client.OpenMedia to reconfigure its hardware in the
// current worker; call Client.Resize as well when increasing output dimensions
// beyond the initial Start mode.
func (m Mode) OpenRequest(autoplay bool) (ntmediabox.OpenRequest, error) {
	device := m.Device
	if m.Format == "BGRA" {
		if device == "" || len(device) > ntmediabox.MaxNameBytes || !utf8.ValidString(device) || strings.ContainsRune(device, 0) {
			return ntmediabox.OpenRequest{}, errors.New("ntcamera: invalid AVFoundation device ID")
		}
		device = "avf-" + base64.RawURLEncoding.EncodeToString([]byte(device))
	} else {
		if !validDevice(device) {
			return ntmediabox.OpenRequest{}, errors.New("ntcamera: expected a bare videoN device name")
		}
		if m.Format != "YUYV" && m.Format != "UYVY" {
			return ntmediabox.OpenRequest{}, errors.New("ntcamera: expected YUYV or UYVY")
		}
	}
	if m.Width < 1 || (m.Format != "BGRA" && m.Width%2 != 0) || m.Height < 1 || m.Width > ntmediabox.MaxFrameSide || m.Height > ntmediabox.MaxFrameSide {
		return ntmediabox.OpenRequest{}, errors.New("ntcamera: invalid capture dimensions")
	}
	name := fmt.Sprintf("%s.%s.%dx%d", device, m.Format, m.Width, m.Height)
	if len(name) > ntmediabox.MaxNameBytes {
		return ntmediabox.OpenRequest{}, errors.New("ntcamera: device ID exceeds media protocol limit")
	}
	return ntmediabox.OpenRequest{Name: name, Autoplay: autoplay}, nil
}

func parseMode(req ntmediabox.OpenRequest, device string) (Mode, error) {
	_, rest, _ := strings.Cut(req.Name, ".")
	format, size, _ := strings.Cut(rest, ".")
	w, h, _ := strings.Cut(size, "x")
	width, errW := strconv.Atoi(w)
	height, errH := strconv.Atoi(h)
	mode := Mode{device, format, width, height}
	canonical, err := mode.OpenRequest(req.Autoplay)
	if errW != nil || errH != nil || err != nil || canonical.Name != req.Name {
		return Mode{}, errors.New("ntcamera: invalid mode for authorized camera")
	}
	if len(req.Captions) != 0 || req.CaptionOverlay || req.Loop || req.Limits != (ntmediabox.Limits{}) {
		return Mode{}, errors.New("ntcamera: unsupported media options")
	}
	return mode, nil
}

// Start launches a confined worker, requests the given mode with autoplay and
// subscribes to frames at capture size. Device negotiation failures arrive in
// onStatus. Callbacks run on the client reader goroutine and must not block.
// Close the returned client to terminate and reap the helper.
func Start(cfg WorkerConfig, mode Mode, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
	return startClient(cfg, mode, image.Pt(mode.Width, mode.Height), onStatus, onFrame)
}

// Session controls one native camera. Its device and backend are fixed for its lifetime.
type Session struct {
	client       *ntmediabox.Client
	device       string
	avfoundation bool

	// mu orders the commands that change whether the host wants capture.
	mu      sync.Mutex
	stopped bool // the host last called Pause or Stop
}

// StartSession selects an exact acquisition mode and bounds the very first output
// frame to output (pixels). An empty point uses capture size. As with Start,
// mode negotiation is asynchronous and callbacks must return promptly.
func StartSession(cfg WorkerConfig, mode Mode, output image.Point, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*Session, error) {
	if output == (image.Point{}) {
		output = image.Pt(mode.Width, mode.Height)
	}
	s := newSession(mode)
	client, err := startClient(cfg, mode, output, s.observe(onStatus), onFrame)
	if err != nil {
		return nil, err
	}
	s.client = client
	return s, nil
}

func newSession(mode Mode) *Session {
	return &Session{device: mode.Device, avfoundation: mode.Format == "BGRA"}
}

// observe wraps the caller's status callback so the session sees each report.
func (s *Session) observe(onStatus func(ntmediabox.Status)) func(ntmediabox.Status) {
	return func(status ntmediabox.Status) {
		if onStatus != nil {
			onStatus(status)
		}
	}
}

// Reconfigure selects another mode on the same camera, preserving the output
// box. It never turns the camera on: after Pause or Stop the new mode loads
// paused and Play starts it. Invalid requests return locally and leave the
// stream running. If the driver rejects a valid request, capture stops and
// onStatus reports Failed. Submit a supported mode to recover. Discard
// callbacks from older generations.
func (s *Session) Reconfigure(format string, width, height int) error {
	if (format == "BGRA") != s.avfoundation {
		return errors.New("ntcamera: format belongs to another backend")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	req, err := (Mode{s.device, format, width, height}).OpenRequest(!s.stopped)
	if err != nil {
		return err
	}
	return s.client.OpenMedia(req)
}

// Gen identifies the latest requested configuration.
func (s *Session) Gen() uint64 { return s.client.Gen() }

// Dead closes when the helper connection ends.
func (s *Session) Dead() <-chan struct{} { return s.client.Dead() }

// Err returns the reason for a terminated connection.
func (s *Session) Err() error { return s.client.Err() }

// Close releases the device and reaps the worker.
func (s *Session) Close() error { return s.client.Close() }

// Pause releases the streaming resources and keeps the selected mode.
func (s *Session) Pause() error { return s.command(true, s.client.Pause) }

// Play resumes the selected mode.
func (s *Session) Play() error { return s.command(false, s.client.Play) }

// Stop unloads the mode while retaining the authorized device. Reconfigure
// selects a mode again and Play starts it.
func (s *Session) Stop() error { return s.command(true, s.client.Stop) }

func (s *Session) command(stopped bool, send func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := send()
	if err == nil {
		s.stopped = stopped
	}
	return err
}

// Resize changes the bounding box for delivered frames.
func (s *Session) Resize(w, h int) error { return s.client.Resize(w, h) }

func startClient(cfg WorkerConfig, mode Mode, output image.Point, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
	req, err := mode.OpenRequest(true)
	if err != nil {
		return nil, err
	}
	if output.X < 1 || output.Y < 1 || output.X > ntmediabox.MaxFrameSide || output.Y > ntmediabox.MaxFrameSide {
		return nil, errors.New("ntcamera: invalid output dimensions")
	}
	client, err := startHelper(cfg, mode, onStatus, onFrame)
	if err != nil {
		return nil, err
	}
	if err = initializeClient(client, output, req); err != nil {
		client.Close()
		return nil, err
	}
	return client, nil
}

func initializeClient(client *ntmediabox.Client, output image.Point, req ntmediabox.OpenRequest) error {
	if err := client.Handshake(cameraKind); err != nil {
		return err
	}
	if err := client.Resize(output.X, output.Y); err != nil {
		return err
	}
	return client.OpenMedia(req)
}
