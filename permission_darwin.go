//go:build darwin && !ios && ntcamera_macos

package ntcamera

import (
	"context"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

// CameraPermission asks the signed worker beside the host executable, as
// ListDevices does, for the camera permission macOS gives the app. It never
// prompts and never starts capture.
func CameraPermission() (Permission, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return probePermission(ctx, WorkerConfig{}, "query")
}

// RequestPermission has the signed worker beside the host executable show
// the camera prompt if the user has not been asked, and waits for the
// answer or for ctx. It never starts capture. When ctx is done, before or
// while waiting, it ends the worker and returns the permission as it
// stands, read without asking, with ctx's error: while the prompt is
// unanswered that is PermissionNotAsked. The prompt stays up and the
// user's answer still counts.
func RequestPermission(ctx context.Context) (Permission, error) {
	if ctx.Err() == nil {
		p, err := probePermission(ctx, WorkerConfig{}, "request")
		if ctx.Err() == nil {
			return p, err
		}
	}
	p, _ := CameraPermission()
	return p, ctx.Err()
}

func probePermission(ctx context.Context, cfg WorkerConfig, mode string) (Permission, error) {
	config, err := macHelperConfig(cfg, "--camera-permission", mode)
	if err != nil {
		return PermissionUnknown, err
	}
	helper, err := ntmediabox.StartHelper(config)
	if err != nil {
		return PermissionUnknown, err
	}
	var reply permissionReply
	if err := readProbe(ctx, helper, &reply); err != nil {
		return PermissionUnknown, err
	}
	return reply.permission()
}
