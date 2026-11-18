// Package ntcamera streams frames from a camera through a confined media helper.
package ntcamera

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"nimbleterminal.dev/ntmediabox"
)

// Mode identifies one native camera and an exact single-plane capture format.
// Device is a bare V4L2 name such as "video0". Format is "YUYV" or "UYVY".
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
// with another mode to reconfigure its hardware in the current worker.
func (m Mode) OpenRequest(autoplay bool) (ntmediabox.OpenRequest, error) {
	if !validDevice(m.Device) {
		return ntmediabox.OpenRequest{}, errors.New("ntcamera: expected a bare videoN device name")
	}
	if m.Format != "YUYV" && m.Format != "UYVY" {
		return ntmediabox.OpenRequest{}, errors.New("ntcamera: expected YUYV or UYVY")
	}
	if m.Width < 2 || m.Width%2 != 0 || m.Height < 1 || m.Width > ntmediabox.MaxFrameSide || m.Height > ntmediabox.MaxFrameSide {
		return ntmediabox.OpenRequest{}, errors.New("ntcamera: invalid capture dimensions")
	}
	name := fmt.Sprintf("%s.%s.%dx%d", m.Device, m.Format, m.Width, m.Height)
	return ntmediabox.OpenRequest{Name: name, Autoplay: autoplay}, nil
}

func parseMode(req ntmediabox.OpenRequest, device string) (Mode, error) {
	dev, rest, _ := strings.Cut(req.Name, ".")
	format, size, _ := strings.Cut(rest, ".")
	w, h, _ := strings.Cut(size, "x")
	width, errW := strconv.Atoi(w)
	height, errH := strconv.Atoi(h)
	mode := Mode{dev, format, width, height}
	canonical, err := mode.OpenRequest(req.Autoplay)
	if errW != nil || errH != nil || err != nil || dev != device || canonical.Name != req.Name {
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
	req, err := mode.OpenRequest(true)
	if err != nil {
		return nil, err
	}
	client, err := startHelper(cfg, mode.Device, onStatus, onFrame)
	if err != nil {
		return nil, err
	}
	if err = client.Handshake(cameraKind); err == nil {
		err = client.Resize(mode.Width, mode.Height)
	}
	if err == nil {
		err = client.OpenMedia(req)
	}
	if err != nil {
		client.Close()
		return nil, err
	}
	return client, nil
}
