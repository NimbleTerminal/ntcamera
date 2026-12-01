//go:build darwin && !ios && ntcamera_macos

package ntcamera

import (
	"context"
	"errors"

	"nimbleterminal.dev/ntmediabox"
)

func probeAVFoundation(ctx context.Context, cfg WorkerConfig, device string) (avDiscovery, error) {
	var reply avDiscovery
	if err := ctx.Err(); err != nil {
		return reply, err
	}
	args := []string{"--list-modes", device}
	if device == "" {
		args = []string{"--list-devices", "avfoundation"}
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
