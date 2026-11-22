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

type decoder struct {
	device string
	camera capture
	mode   Mode
	state  ntmediabox.State
}

func serve(conn io.ReadWriter, device string, cam capture) error {
	return ntmediabox.Serve(conn, func(kind string) (ntmediabox.Decoder, error) {
		if kind != cameraKind {
			return nil, errors.New("ntcamera: unknown media kind")
		}
		return &decoder{device: device, camera: cam}, nil
	})
}

func (d *decoder) Load(req ntmediabox.OpenRequest) error {
	// A raw media open advances the protocol generation, even if rejected.
	// Stop the previous stream so its frames cannot be mislabeled. Session
	// validates reconfiguration on the host before sending an open.
	if err := d.Unload(); err != nil {
		return err
	}
	mode, err := parseMode(req, d.device)
	if err != nil {
		return err
	}
	d.mode, d.state = mode, ntmediabox.Paused
	if req.Autoplay {
		return d.Play()
	}
	return nil
}

func (d *decoder) Play() error {
	if d.state == ntmediabox.Playing || d.state == ntmediabox.Loading {
		return nil
	}
	if d.state != ntmediabox.Paused {
		return errors.New("ntcamera: open a capture mode before playing")
	}
	return d.start()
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
	return nil
}

func (d *decoder) Pause() error {
	if d.state != ntmediabox.Playing && d.state != ntmediabox.Loading {
		return nil
	}
	if err := d.camera.Release(); err != nil {
		d.state = ntmediabox.Failed
		return err
	}
	d.state = ntmediabox.Paused
	return nil
}

func (d *decoder) Frame(w, h int) ([]byte, int, int, error) {
	if d.state != ntmediabox.Playing {
		return nil, 0, 0, nil
	}
	pix, width, height, err := d.camera.Frame(w, h)
	if err != nil {
		d.state = ntmediabox.Failed
		return nil, 0, 0, errors.Join(err, d.camera.Release())
	}
	return pix, width, height, nil
}

func (d *decoder) Status() (ntmediabox.Status, error) {
	var err error
	if d.state == ntmediabox.Loading {
		err = d.start()
	}
	return ntmediabox.Status{State: d.state}, err
}

func (d *decoder) Unload() error {
	d.mode, d.state = Mode{}, ntmediabox.Idle
	if err := d.camera.Release(); err != nil {
		d.state = ntmediabox.Failed
		return err
	}
	return nil
}

func (d *decoder) Close() error { return d.Unload() }

var errPlaybackOnly = errors.New("ntcamera: live camera does not support this playback control")

func (*decoder) Seek(time.Duration) error         { return errPlaybackOnly }
func (*decoder) SelectTrack(string, string) error { return errPlaybackOnly }
func (*decoder) SetCaptionOverlay(bool) error     { return errPlaybackOnly }
