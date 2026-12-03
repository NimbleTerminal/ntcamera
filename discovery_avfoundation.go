//go:build (darwin && !ios && ntcamera_macos) || (ios && cgo && ntcamera_avfoundation)

package ntcamera

import (
	"context"
	"image"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

// ListDevices discovers video cameras through AVFoundation, with where each
// one points. Enumeration does not start capture or request permission.
func ListDevices() ([]Device, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reply, err := probeAVFoundation(ctx, WorkerConfig{}, "")
	if err != nil {
		return nil, err
	}
	return avDevices(reply)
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
