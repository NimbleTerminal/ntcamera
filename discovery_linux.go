//go:build linux && !android && (amd64 || arm64)

package ntcamera

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"nimbleterminal.dev/ntcamera/internal/v4l2"
	"nimbleterminal.dev/ntmediabox"
)

// ListDevices reads Linux video node names without opening a camera. Some
// nodes expose metadata or output only. ListModes checks capture capabilities.
func ListDevices() ([]Device, error) {
	return listDevices("/dev", "/sys/class/video4linux")
}

func listDevices(dev, sys string) ([]Device, error) {
	entries, err := os.ReadDir(dev)
	if err != nil {
		return nil, err
	}
	var devices []Device
	for _, entry := range entries {
		id := entry.Name()
		if !validDevice(id) || entry.Type()&os.ModeCharDevice == 0 {
			continue
		}
		data, _ := os.ReadFile(filepath.Join(sys, id, "name"))
		name := strings.TrimSpace(strings.Map(func(r rune) rune {
			if !unicode.IsPrint(r) {
				return ' '
			}
			return r
		}, string(data)))
		if name == "" {
			name = id
		}
		devices = append(devices, Device{ID: id, Name: name})
	}
	sort.Slice(devices, func(i, j int) bool {
		a, b := devices[i].ID, devices[j].ID
		if len(a) != len(b) {
			return len(a) < len(b)
		}
		return a < b
	})
	return devices, nil
}

func writeModes(out io.Writer, cam *v4l2.Device) error {
	modes, err := cam.Modes()
	reply := modeReply{Modes: modes}
	if err != nil {
		reply.Error = err.Error()
	}
	return json.NewEncoder(out).Encode(reply)
}

// ListModes queries a selected device in a short-lived confined worker. It
// returns only packed formats and dimensions supported by ntcamera, without
// starting acquisition. The driver makes the final decision when starting.
func ListModes(ctx context.Context, cfg WorkerConfig, device string) ([]ModeRange, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	config, file, err := cameraHelperConfig(cfg, device)
	if err != nil {
		return nil, err
	}
	config.WorkerArgs = []string{"--list-modes", device}
	helper, err := ntmediabox.StartHelper(config)
	file.Close()
	if err != nil {
		return nil, err
	}
	var reply modeReply
	if err := readProbe(ctx, helper, &reply); err != nil {
		return nil, err
	}
	if reply.Error != "" {
		return nil, fmt.Errorf("ntcamera: %s: %.256s", device, reply.Error)
	}
	if len(reply.Modes) > 512 {
		return nil, errors.New("ntcamera: too many modes")
	}
	for _, r := range reply.Modes {
		if !validRange(r) || r.Format == "BGRA" {
			return nil, errors.New("ntcamera: invalid mode range from worker")
		}
	}
	return reply.Modes, nil
}
