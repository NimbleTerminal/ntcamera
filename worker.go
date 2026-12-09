package ntcamera

import (
	"errors"
	"io"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

const cameraKind = "camera-v1"

// capture is called serially by Serve. Frame must return promptly when the
// device has no sample. Release frees streaming buffers and stops acquisition.
type capture interface {
	Start(format string, width, height int) error
	Frame(w, h int) ([]byte, int, int, error)
	Release() error
}

// liveness is a camera that can say, without taking a frame, whether it is
// still capturing. The decoder asks it on ticks that the rate cap skips, so
// a lost camera is noticed within a tick whatever the cap.
type liveness interface {
	alive() error
}

type decoder struct {
	device string
	camera capture
	mode   Mode
	state  ntmediabox.State

	// gate skips frames over the session's rate cap before the camera is
	// asked for them. now is its clock, time.Now when nil.
	gate frameGate
	now  func() time.Time

	// signals receives what the camera says beside the protocol, for a
	// backend in the host's process; nil in a worker process.
	signals *backendSignals
	// commands counts the host's commands handled: each Load, Play, Pause
	// and Unload that Serve calls for an open, play, pause or stop, as the
	// session counts those it sends (backendSignals.sent). The numbers
	// behind a frame carry it, so the session can tell a frame taken
	// before its latest command was handled.
	commands uint64
}

func serve(conn io.ReadWriter, device string, cam capture) error {
	return serveWith(conn, device, cam, captureOptions{})
}

// serveWith is serve for a backend in the host's process, which applies
// the session's capture options itself.
func serveWith(conn io.ReadWriter, device string, cam capture, opts captureOptions) error {
	return ntmediabox.Serve(conn, func(kind string) (ntmediabox.Decoder, error) {
		if kind != cameraKind {
			return nil, errors.New("ntcamera: unknown media kind")
		}
		return &decoder{device: device, camera: cam, gate: frameGate{interval: opts.frameInterval}, signals: opts.signals}, nil
	})
}

// publish tells the session whether the system has interrupted the camera.
// Only a playing camera can be interrupted. Serve asks for a status each
// tick, so the session learns of a change within a tick.
func (d *decoder) publish() {
	if d.signals == nil {
		return
	}
	i := NotInterrupted
	if r, ok := d.camera.(interrupter); ok && d.state == ntmediabox.Playing {
		i = r.interruption()
	}
	d.signals.interruption.Store(int32(i))
}

func (d *decoder) clock() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

func (d *decoder) Load(req ntmediabox.OpenRequest) error {
	d.commands++
	// A raw media open advances the protocol generation, even if rejected.
	// Stop the previous stream so its frames cannot be mislabeled. Session
	// validates reconfiguration on the host before sending an open.
	if err := d.unload(); err != nil {
		return err
	}
	mode, err := parseMode(req, d.device)
	if err != nil {
		return err
	}
	d.mode, d.state = mode, ntmediabox.Paused
	if req.Autoplay {
		return d.play()
	}
	return nil
}

func (d *decoder) Play() error {
	d.commands++
	return d.play()
}

// play starts a paused camera. A failed one stays failed, and Serve keeps
// the failure that stopped it, which a refusal here would replace; a new
// open starts it again.
func (d *decoder) play() error {
	switch d.state {
	case ntmediabox.Playing, ntmediabox.Loading, ntmediabox.Failed:
		return nil
	case ntmediabox.Paused:
		return d.start()
	}
	return errors.New("ntcamera: open a capture mode before playing")
}

// The AVFoundation worker retries authorization on the serial status tick.
// No goroutine or permission callback can start capture after pause or stop.
var errPermissionPending = errors.New("ntcamera: waiting for camera permission")

func (d *decoder) start() error {
	if err := d.camera.Start(d.mode.Format, d.mode.Width, d.mode.Height); err != nil {
		if errors.Is(err, errPermissionPending) {
			d.state = ntmediabox.Loading
			return nil
		}
		d.state = ntmediabox.Failed
		return errors.Join(err, d.camera.Release())
	}
	d.state = ntmediabox.Playing
	d.gate.reset()
	return nil
}

func (d *decoder) Pause() error {
	d.commands++
	if d.state != ntmediabox.Playing && d.state != ntmediabox.Loading {
		return nil
	}
	if err := d.camera.Release(); err != nil {
		d.state = ntmediabox.Failed
		return err
	}
	d.state = ntmediabox.Paused
	d.signals.forget()
	d.publish()
	return nil
}

// Frame asks the camera for a frame only when the rate cap allows one, so a
// frame over the cap is never sampled. Serve has sent a frame before it
// calls Frame again, so a camera may reuse a frame's memory for the next.
func (d *decoder) Frame(w, h int) ([]byte, int, int, error) {
	if d.state != ntmediabox.Playing {
		return nil, 0, 0, nil
	}
	now := d.clock()
	if !d.gate.due(now) {
		if l, ok := d.camera.(liveness); ok {
			if err := l.alive(); err != nil {
				d.state = ntmediabox.Failed
				return nil, 0, 0, errors.Join(err, d.camera.Release())
			}
		}
		return nil, 0, 0, nil
	}
	pix, width, height, err := d.camera.Frame(w, h)
	if err != nil {
		d.state = ntmediabox.Failed
		return nil, 0, 0, errors.Join(err, d.camera.Release())
	}
	if pix != nil {
		d.gate.pass(now)
		d.inform()
	}
	return pix, width, height, nil
}

// inform passes the numbers behind the frame just taken to the session,
// for a backend in the host's process that keeps them. A copy is made, and
// stored, only when they change.
func (d *decoder) inform() {
	r, ok := d.camera.(captureReporter)
	if !ok || d.signals == nil {
		return
	}
	info, ok := r.captureInfo()
	if !ok {
		return
	}
	if last := d.signals.capture.Load(); last == nil || last.info != info || last.commands != d.commands {
		d.signals.capture.Store(&capturedInfo{info: info, commands: d.commands})
	}
}

func (d *decoder) Status() (ntmediabox.Status, error) {
	var err error
	if d.state == ntmediabox.Loading {
		err = d.start()
	}
	d.publish()
	return ntmediabox.Status{State: d.state}, err
}

// Unload is Serve's for a stop.
func (d *decoder) Unload() error {
	d.commands++
	return d.unload()
}

func (d *decoder) unload() error {
	d.mode, d.state = Mode{}, ntmediabox.Idle
	d.signals.forget()
	defer d.publish()
	if err := d.camera.Release(); err != nil {
		d.state = ntmediabox.Failed
		return err
	}
	return nil
}

func (d *decoder) Close() error { return d.unload() }

var errPlaybackOnly = errors.New("ntcamera: live camera does not support this playback control")

func (*decoder) Seek(time.Duration) error         { return errPlaybackOnly }
func (*decoder) SelectTrack(string, string) error { return errPlaybackOnly }
func (*decoder) SetCaptionOverlay(bool) error     { return errPlaybackOnly }
