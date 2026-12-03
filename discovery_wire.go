package ntcamera

import (
	"errors"
	"image"
	"strings"
	"unicode"
)

// avDiscovery is the AVFoundation bridge's discovery reply, on macOS from
// the worker and on iOS from the app's own Swift code.
type avDiscovery struct {
	Devices []avDevice
	Sizes   []image.Point
	Error   string
}

// avDevice is one listed camera. Position is "front", "back", "external" or
// empty.
type avDevice struct {
	ID, Name, Position string
}

// avDevices checks a device listing and makes its names printable.
func avDevices(reply avDiscovery) ([]Device, error) {
	devices := make([]Device, 0, len(reply.Devices))
	for _, d := range reply.Devices {
		if _, err := (Mode{d.ID, "BGRA", 1, 1}).OpenRequest(false); err != nil {
			return nil, err
		}
		if strings.IndexFunc(d.ID, unicode.IsControl) >= 0 {
			return nil, errors.New("ntcamera: invalid camera ID from worker")
		}
		name := strings.Map(func(r rune) rune {
			if !unicode.IsPrint(r) {
				return ' '
			}
			return r
		}, d.Name)
		position := PositionUnknown
		switch d.Position {
		case "front":
			position = PositionFront
		case "back":
			position = PositionBack
		case "external":
			position = PositionExternal
		}
		devices = append(devices, Device{ID: d.ID, Name: name, Position: position})
	}
	return devices, nil
}

// err returns the reply's error. The bridge reports one only for a selected
// camera that is not there, so it matches ErrDeviceUnavailable and keeps
// the bridge's text.
func (r avDiscovery) err() error {
	if r.Error == "" {
		return nil
	}
	return &statusError{text: r.Error, reason: ErrDeviceUnavailable}
}
