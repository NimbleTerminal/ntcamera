// Package ntcamera streams RGBA frames from native cameras.
package ntcamera

import (
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"nimbleterminal.dev/ntmediabox"
)

// Mode identifies one native camera and an exact single-plane capture format.
// Linux accepts a bare V4L2 name and YUYV or UYVY. macOS and iOS accept "default"
// or an AVFoundation unique ID with BGRA output. On iOS and iPadOS a camera
// can deliver buffers of another size than the mode's, or with their sides
// swapped; frames are then that size, fitted into the output box.
type Mode struct {
	Device        string
	Format        string
	Width, Height int
}

// WorkerConfig locates the worker and ntconfine-stage. Empty paths resolve
// beside the host executable. The in-process iOS backend ignores these paths.
type WorkerConfig struct {
	WorkerPath string
	StagePath  string
}

// ErrUnsupported indicates that the requested native capture operation is unavailable.
var ErrUnsupported = errors.New("ntcamera: native camera operation unsupported on this platform")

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

// Start opens the native backend, requests the given mode with autoplay and
// subscribes to frames at capture size. Device negotiation failures arrive in
// onStatus. Callbacks run on the client reader goroutine and must not block.
// Close the returned client to release capture resources.
func Start(cfg WorkerConfig, mode Mode, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
	return startClient(startHelper, cfg, mode, image.Pt(mode.Width, mode.Height), captureOptions{}, onStatus, onFrame)
}

// Session controls one native camera. Its device and backend are fixed for its lifetime.
type Session struct {
	client       *ntmediabox.Client
	device       string
	avfoundation bool

	// mu orders the commands that change whether the host wants capture.
	// A command holds it while it is sent, which can wait as long as the
	// backend takes to read, so nothing that only reads the session takes
	// it.
	mu sync.Mutex
	// stopped says the host last called Pause or Stop. It changes only
	// under mu, once the command is sent, and is read without it.
	stopped atomic.Bool
	// mode is the mode last requested, by the start or Reconfigure, and
	// loaded says the backend has it loaded, as far as the session asked:
	// from the start, and from each Reconfigure until Stop. Play after
	// Pause loads it afresh (see Play). Both change only under mu.
	mode   Mode
	loaded bool

	// statusMu guards the last status. It is held only to copy one in or
	// out, never while sending, so State, Failure and Interruption never
	// wait for a command, nor does the client's reader.
	statusMu sync.Mutex
	status   ntmediabox.Status
	reported bool

	// signals is what a backend in this process reports beside the media
	// protocol, such as an interruption.
	signals *backendSignals

	// synthetic is the synthetic camera behind a synthetic session.
	synthetic *SyntheticCamera

	// onFrame is the program's frame callback, or nil, and mirror says to
	// flip each frame first (see deliver). Both are set before the client
	// starts and never change.
	onFrame func(ntmediabox.Frame)
	mirror  bool
	// frames keeps the newest frame for FrameInto.
	frames frameSlot
}

// StartSession selects an exact acquisition mode and bounds the very first output
// frame to output (pixels). An empty point uses capture size. As with Start,
// mode negotiation is asynchronous and callbacks must return promptly.
func StartSession(cfg WorkerConfig, mode Mode, output image.Point, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*Session, error) {
	return StartSessionWithOptions(cfg, mode, SessionOptions{Output: output}, onStatus, onFrame)
}

// SessionOptions shape the frames a session delivers. The zero value
// delivers them as StartSession does.
type SessionOptions struct {
	// Output bounds the very first output frame, as StartSession's output
	// argument does. An empty point uses capture size, or with Upright a
	// square whose side is the capture size's longer side, so a turned
	// frame arrives whole. Pass a square to bound the longer side of an
	// upright frame whichever way it is turned. The default box can shrink
	// a frame on iOS and iPadOS: a camera's buffers larger than its mode's
	// are scaled down to fit, and without Upright so is a buffer with its
	// sides swapped, to the mode's shape. Pass a square as large as the
	// frames you want to keep them whole.
	Output image.Point
	// Upright turns each frame on iOS and iPadOS so that it is upright for
	// the app's interface orientation at the moment the frame was taken,
	// not for gravity. On iOS 27 and later the turn is AVFoundation's
	// rotation coordinator's angle for the camera and the interface
	// orientation, which knows how the camera is mounted. On iOS 16 to 26
	// it comes from a fixed table that assumes cameras mounted as phones
	// long had them, which is wrong for some newer ones, such as the
	// iPhone 17 Pro Max's front camera; no device on those versions has
	// been tried. The coordinator's turn needs the Swift bridge built with
	// the iOS 27 SDK (Xcode 27); one built with an older SDK turns by the
	// table on every version. CaptureInfo's TurnSource says which rule
	// turned a frame.
	// A front or back camera's frame is usually portrait in a portrait
	// interface and landscape in a landscape one, and its size can change
	// when the interface turns. An external camera's frames are left as
	// the camera gives them. Other platforms deliver frames as the camera
	// gives them, which for a desktop camera is upright. Upright does not
	// mirror.
	Upright bool
	// Mirror flips every frame left to right, after Upright turns it, as a
	// mirror shows a face. Set it for a camera whose Device.Position is
	// PositionFront. It applies on every platform.
	Mirror bool
	// MaxFrameRate caps the frames delivered a second, on average. Frames
	// over the cap are dropped, never delayed. Zero delivers every frame
	// the worker samples, at most 30 a second. On iOS and iPadOS, and for
	// the synthetic camera, the backend drops a frame before it converts
	// or copies it, so a program that takes 15 frames a second pays for
	// 15. A worker in another process, on Linux and macOS, still converts
	// and sends every frame, and the host drops those over the cap as they
	// arrive. A camera lost between frames is still noticed within a
	// thirtieth of a second, whatever the cap. A negative, infinite or NaN
	// rate, or one below one frame an hour, is an error.
	MaxFrameRate float64
}

func (o SessionOptions) output(mode Mode) image.Point {
	switch {
	case o.Output != (image.Point{}):
		return o.Output
	case o.Upright:
		side := max(mode.Width, mode.Height)
		return image.Pt(side, side)
	}
	return image.Pt(mode.Width, mode.Height)
}

// captureOptions are what the backend applies while sampling a frame.
type captureOptions struct {
	upright bool
	// frameInterval is the shortest average time between delivered
	// frames, or zero for no cap. A backend in this process skips frames
	// over the cap before sampling them; one in another process cannot be
	// told, and the host drops them instead (see hostPaced).
	frameInterval time.Duration
	// signals receives what a backend in this process can report beside
	// the media protocol. It is nil for Start.
	signals *backendSignals
	// lend says the session has no frame callback, so the client may
	// lend it one picture for every frame (see clientOptions).
	lend bool
}

// clientOptions are the client's options for a backend, with onFrame as
// its frame callback. With lend the client lends one picture for every
// frame, valid only until onFrame returns, and clears it once onFrame is
// done with it, kept or dropped, so no frame stays there between frames.
func (o captureOptions) clientOptions(onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame), onKill func()) ntmediabox.ClientOptions {
	if o.lend && onFrame != nil {
		use := onFrame
		onFrame = func(f ntmediabox.Frame) {
			use(f)
			if f.Image != nil {
				clear(f.Image.Pix)
			}
		}
	}
	return ntmediabox.ClientOptions{OnStatus: onStatus, OnFrame: onFrame, OnKill: onKill, LendFrames: o.lend}
}

// helperFunc starts a backend for mode and returns the host's client.
type helperFunc func(WorkerConfig, Mode, captureOptions, func(ntmediabox.Status), func(ntmediabox.Frame)) (*ntmediabox.Client, error)

// StartSessionWithOptions is StartSession with options for the delivered
// frames. See SessionOptions.
func StartSessionWithOptions(cfg WorkerConfig, mode Mode, opts SessionOptions, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*Session, error) {
	return startSession(startHelper, cfg, mode, opts, onStatus, onFrame)
}

func startSession(helper helperFunc, cfg WorkerConfig, mode Mode, opts SessionOptions, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*Session, error) {
	interval, err := opts.frameInterval()
	if err != nil {
		return nil, err
	}
	s := newSession(mode)
	s.onFrame, s.mirror = onFrame, opts.Mirror
	s.signals.sent.Store(1) // the first open, which startClient sends
	capture := captureOptions{upright: opts.Upright, frameInterval: interval, signals: s.signals, lend: onFrame == nil}
	client, err := startClient(helper, cfg, mode, opts.output(mode), capture, s.observe(onStatus), s.deliver)
	if err != nil {
		return nil, err
	}
	s.client = client
	return s, nil
}

func newSession(mode Mode) *Session {
	return &Session{device: mode.Device, avfoundation: mode.Format == "BGRA", mode: mode, loaded: true, signals: new(backendSignals)}
}

// observe wraps the caller's status callback so the session sees each report.
func (s *Session) observe(onStatus func(ntmediabox.Status)) func(ntmediabox.Status) {
	return func(status ntmediabox.Status) {
		s.statusMu.Lock()
		s.status, s.reported = status, true
		s.statusMu.Unlock()
		if onStatus != nil {
			onStatus(status)
		}
	}
}

// Reconfigure selects another mode on the same camera, preserving the output
// box. It never turns the camera on: after Pause or Stop the new mode loads
// paused and Play starts it. Invalid requests return locally and leave the
// stream running. If the driver rejects a valid request, capture stops and
// onStatus reports Failed. Submit a supported mode to recover. Each
// request starts a new generation. The session delivers no frame of an
// older one that arrives once Reconfigure has returned; discard statuses
// from older generations, and frames too where a callback that began just
// before must not count (see Play).
func (s *Session) Reconfigure(format string, width, height int) error {
	if (format == "BGRA") != s.avfoundation {
		return errors.New("ntcamera: format belongs to another backend")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	mode := Mode{s.device, format, width, height}
	req, err := mode.OpenRequest(!s.stopped.Load())
	if err != nil {
		return err
	}
	if err := s.client.OpenMedia(req); err != nil {
		return err
	}
	s.mode, s.loaded = mode, true
	s.sent()
	s.frames.drop(s.client.Gen())
	return nil
}

// The failure reasons a host can test for with errors.Is. Each one's text is
// also the prefix that names it in a worker's status message.
var (
	ErrPermissionDenied  = errors.New("ntcamera: camera permission denied")
	ErrPermissionTimeout = errors.New("ntcamera: camera permission request timed out")
	ErrDeviceUnavailable = errors.New("ntcamera: camera unavailable")
)

type statusError struct {
	text   string
	reason error
}

func (e *statusError) Error() string { return e.text }
func (e *statusError) Unwrap() error { return e.reason }

// StatusError returns the failure a status reports, or nil when its state is
// not Failed. The error's text is the worker's message. Use errors.Is to test
// it against ErrPermissionDenied, ErrPermissionTimeout and
// ErrDeviceUnavailable. The worker's word is all there is to go on.
func StatusError(status ntmediabox.Status) error {
	if status.State != ntmediabox.Failed {
		return nil
	}
	if status.Err == "" {
		return errors.New("ntcamera: capture failed")
	}
	for _, reason := range []error{ErrPermissionDenied, ErrPermissionTimeout, ErrDeviceUnavailable} {
		if strings.HasPrefix(status.Err, reason.Error()) {
			return &statusError{status.Err, reason}
		}
	}
	return errors.New(status.Err)
}

// State returns what the worker last reported for the latest request:
// Playing while capturing, Paused or Idle while off, Loading while waiting
// for camera permission, and Failed. It is Loading from each new request
// until the worker answers it, because the camera may be live in between.
// After the worker exits it is Failed, or Idle following Close. It never
// waits for a command under way, so call it from a frame loop.
func (s *Session) State() ntmediabox.State {
	select {
	case <-s.client.Dead():
		if s.client.Err() != nil {
			return ntmediabox.Failed
		}
		return ntmediabox.Idle
	default:
	}
	status, ok := s.latest()
	if !ok {
		return ntmediabox.Loading
	}
	return status.State
}

// Failure returns why State is Failed, or nil. See StatusError. Like
// State, it never waits for a command under way.
func (s *Session) Failure() error {
	select {
	case <-s.client.Dead():
		return s.client.Err()
	default:
	}
	status, ok := s.latest()
	if !ok {
		return nil
	}
	return StatusError(status)
}

// latest returns the worker's last status for the latest request, and
// false until the worker has answered it.
func (s *Session) latest() (ntmediabox.Status, bool) {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if !s.reported || s.status.Gen != s.client.Gen() {
		return ntmediabox.Status{}, false
	}
	return s.status, true
}

// Gen identifies the latest request. The start, each Reconfigure and Stop,
// and each Play that turns the camera on again start a new generation;
// Pause and a Play on a playing session keep it. Frames and statuses carry
// the generation they belong to. Compare a frame's Gen with Gen when the
// frame is used: a program that saves Gen once and keeps only frames of
// that generation drops every frame after its first Pause and Play.
func (s *Session) Gen() uint64 { return s.client.Gen() }

// Dead closes when the helper connection ends.
func (s *Session) Dead() <-chan struct{} { return s.client.Dead() }

// Err returns the reason for a terminated connection.
func (s *Session) Err() error { return s.client.Err() }

// Close releases the device and reaps the worker. A frame the synthetic
// camera holds (SyntheticCamera.HoldFrame) is let go as the connection
// ends, so Close does not wait for it.
func (s *Session) Close() error {
	s.frames.close()
	return s.client.Close()
}

// Pause releases the streaming resources and keeps the selected mode. From
// its return until Play, FrameInto returns no frame and the session hands
// none to the frame callback, save one it had begun to deliver before
// Pause returned: it checks each frame as the frame arrives, just before
// it calls the callback.
func (s *Session) Pause() error { return s.command(true, s.client.Pause) }

// Play turns the camera on again after Pause, or after Stop and a
// Reconfigure. It loads the selected mode afresh with the camera on, as
// Reconfigure to that mode would, so it starts a new generation, and State
// reads Loading until the backend answers. A frame the backend took before
// it handled the Pause, still on its way when Play returns, carries the
// generation before: FrameInto never returns it, and the session does not
// hand it to the frame callback, save one it had begun to deliver before
// Pause returned (see Pause). A callback that compares each frame's Gen
// with Gen drops that one too. The backend handles the request as it
// handles Reconfigure's, so a worker built before this needs nothing new.
// So, as Reconfigure does, Play after Pause also starts a camera that had
// failed before the Pause.
//
// Otherwise Play keeps the generation and sends the backend a play. On a
// playing session it does nothing. After Stop with no Reconfigure there is
// no mode loaded to start, and the backend reports Failed. After a failure
// with no Pause the mode is still loaded, but the backend leaves a failed
// camera off and keeps its failure, so the session stays Failed and
// Failure still says why; Pause and Play, or Reconfigure, start it again.
// A worker built before this refuses the play instead, and its refusal
// ("open a capture mode before playing") replaces the failure, which then
// matches none of ErrPermissionDenied, ErrPermissionTimeout and
// ErrDeviceUnavailable.
func (s *Session) Play() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.stopped.Load() || !s.loaded {
		return s.commandLocked(false, s.client.Play)
	}
	req, err := s.mode.OpenRequest(true)
	if err != nil {
		return err
	}
	if err := s.client.OpenMedia(req); err != nil {
		return err
	}
	s.sent()
	// Frames of the run before are refused before the session takes
	// frames again.
	s.frames.drop(s.client.Gen())
	s.restarted()
	s.stopped.Store(false)
	return nil
}

// Stop unloads the mode while retaining the authorized device, and starts
// a new generation. Reconfigure selects a mode again and Play starts it.
// From its return the session delivers no frame, as after Pause.
func (s *Session) Stop() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.commandLocked(true, s.client.Stop)
	if err == nil {
		s.loaded = false
	}
	return err
}

func (s *Session) command(stopped bool, send func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commandLocked(stopped, send)
}

// commandLocked sends a command that turns the camera off, or on with the
// generation kept, with mu held.
func (s *Session) commandLocked(stopped bool, send func() error) error {
	err := send()
	if err == nil {
		was := s.stopped.Swap(stopped)
		s.sent()
		if was && !stopped {
			s.restarted()
		}
		// A frame kept for FrameInto belongs to the run that ended.
		if stopped {
			s.frames.drop(s.client.Gen())
		}
	}
	return err
}

// restarted tells a rate gate on the host that Play turned a paused
// session on again, so it lets the first frame through.
func (s *Session) restarted() {
	if s.signals != nil {
		s.signals.restarts.Add(1)
	}
}

// sent counts a command sent that the backend counts as handled, so
// CaptureInfo ignores the numbers behind frames from before it.
func (s *Session) sent() {
	if s.signals != nil {
		s.signals.sent.Add(1)
	}
}

// Resize changes the bounding box for delivered frames.
func (s *Session) Resize(w, h int) error { return s.client.Resize(w, h) }

func startClient(helper helperFunc, cfg WorkerConfig, mode Mode, output image.Point, opts captureOptions, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
	req, err := mode.OpenRequest(true)
	if err != nil {
		return nil, err
	}
	if output.X < 1 || output.Y < 1 || output.X > ntmediabox.MaxFrameSide || output.Y > ntmediabox.MaxFrameSide {
		return nil, errors.New("ntcamera: invalid output dimensions")
	}
	client, err := helper(cfg, mode, opts, onStatus, onFrame)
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
