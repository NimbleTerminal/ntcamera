//go:build darwin && !ios && ntcamera_macos

package ntcamera

import (
	"errors"
	"nimbleterminal.dev/ntmediabox"
)

func startHelper(cfg WorkerConfig, mode Mode, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
	if mode.Format != "BGRA" {
		return nil, errors.New("ntcamera: macOS capture requires BGRA")
	}
	var worker string
	var err error
	if cfg.WorkerPath == "" {
		worker, err = ntmediabox.ResolveSibling("ntcamera-worker")
	} else {
		worker, err = ntmediabox.VerifyBinary(cfg.WorkerPath)
	}
	if err != nil {
		return nil, err
	}
	client, _, err := ntmediabox.StartMediaHelper(ntmediabox.HelperConfig{
		WorkerPath: worker, WorkerArgs: []string{mode.Device}, Dir: "/System/Library",
		Policy: ntmediabox.Policy{ExecPaths: []string{worker}, ReadPaths: []string{"/System/Library", "/usr/lib"}, Camera: true},
	}, onStatus, onFrame)
	return client, err
}
