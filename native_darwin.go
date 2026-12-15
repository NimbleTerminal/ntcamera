//go:build darwin && !ios && ntcamera_macos

package ntcamera

import (
	"errors"

	"nimbleterminal.dev/ntmediabox"
)

// The worker runs in another process and samples every frame; the host
// drops those over a rate cap as they arrive.
func startHelper(cfg WorkerConfig, mode Mode, opts captureOptions, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
	if mode.Format != "BGRA" {
		return nil, errors.New("ntcamera: macOS capture requires BGRA")
	}
	config, err := macHelperConfig(cfg, mode.Device)
	if err != nil {
		return nil, err
	}
	client, _, err := ntmediabox.StartMediaHelperWithOptions(config, opts.clientOptions(onStatus, opts.hostPaced(onFrame), nil))
	return client, err
}

func macHelperConfig(cfg WorkerConfig, args ...string) (ntmediabox.HelperConfig, error) {
	var worker string
	var err error
	if cfg.WorkerPath == "" {
		worker, err = ntmediabox.ResolveSibling("ntcamera-worker")
	} else {
		worker, err = ntmediabox.VerifyBinary(cfg.WorkerPath)
	}
	if err != nil {
		return ntmediabox.HelperConfig{}, err
	}
	return ntmediabox.HelperConfig{
		WorkerPath: worker, WorkerArgs: args, Dir: "/System/Library",
		Policy: ntmediabox.Policy{ExecPaths: []string{worker}, ReadPaths: []string{"/System/Library", "/usr/lib"}, Camera: true},
	}, nil
}
