//go:build darwin && !ios && ntcamera_macos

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

func probeAVFoundation(ctx context.Context, cfg WorkerConfig, args ...string) (avDiscovery, error) {
	var reply avDiscovery
	if err := ctx.Err(); err != nil {
		return reply, err
	}
	config, err := macHelperConfig(cfg, args...)
	if err != nil {
		return reply, err
	}
	helper, err := ntmediabox.StartHelper(config)
	if err != nil {
		return reply, err
	}
	if err := readProbe(ctx, helper, &reply); err != nil {
		return reply, err
	}
	if reply.Error != "" {
		return reply, errors.New(reply.Error)
	}
	return reply, nil
}

// ListDevices discovers video cameras in a signed, confined AVFoundation worker.
// Enumeration does not start capture or request permission.
func ListDevices() ([]Device, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reply, err := probeAVFoundation(ctx, WorkerConfig{}, "--list-devices", "avfoundation")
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
	reply, err := probeAVFoundation(ctx, cfg, "--list-modes", device)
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
