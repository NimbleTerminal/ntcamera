//go:build (darwin && !ios && ntcamera_macos) || (ios && cgo && ntcamera_avfoundation)

package ntcamera

import (
	"context"
	"errors"
	"image"
	"strings"
	"time"
	"unicode"

	"nimbleterminal.dev/ntmediabox"
)

type avDiscovery struct {
	Devices []Device
	Sizes   []image.Point
	Error   string
}

// ListDevices discovers video cameras through AVFoundation.
// Enumeration does not start capture or request permission.
func ListDevices() ([]Device, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reply, err := probeAVFoundation(ctx, WorkerConfig{}, "")
	if err != nil {
		return nil, err
	}
	for i, d := range reply.Devices {
		if _, err := (Mode{d.ID, "BGRA", 1, 1}).OpenRequest(false); err != nil {
			return nil, err
		}
		if strings.IndexFunc(d.ID, unicode.IsControl) >= 0 {
			return nil, errors.New("ntcamera: invalid camera ID from worker")
		}
		reply.Devices[i].Name = strings.Map(func(r rune) rune {
			if !unicode.IsPrint(r) {
				return ' '
			}
			return r
		}, d.Name)
	}
	return reply.Devices, nil
}

// ListModes reports the selected AVFoundation device's discrete output dimensions.
func ListModes(ctx context.Context, cfg WorkerConfig, device string) ([]ModeRange, error) {
	if _, err := (Mode{device, "BGRA", 1, 1}).OpenRequest(false); err != nil {
		return nil, err
	}
	reply, err := probeAVFoundation(ctx, cfg, device)
	if err != nil {
		return nil, err
	}
	modes := make([]ModeRange, 0, len(reply.Sizes))
	for _, size := range reply.Sizes {
		if size.X < 1 || size.Y < 1 || size.X > ntmediabox.MaxFrameSide || size.Y > ntmediabox.MaxFrameSide {
			continue
		}
		modes = append(modes, ModeRange{Format: "BGRA", Min: size, Max: size, Step: image.Pt(1, 1)})
	}
	return modes, nil
}
