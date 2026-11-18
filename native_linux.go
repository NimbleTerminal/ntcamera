//go:build linux && !android && (amd64 || arm64)

package ntcamera

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
	"nimbleterminal.dev/ntcamera/internal/v4l2"
	"nimbleterminal.dev/ntmediabox"
)

func startHelper(cfg WorkerConfig, device string, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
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

	path := "/dev/" + device // Start validated the bare name.
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return nil, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFCHR || unix.Major(uint64(stat.Rdev)) != 81 {
		return nil, fmt.Errorf("ntcamera: %s is not a video4linux character device", path)
	}
	client, _, err := ntmediabox.StartMediaHelper(ntmediabox.HelperConfig{
		Policy:     ntmediabox.Policy{ExecPaths: []string{worker}},
		WorkerPath: worker, WorkerArgs: []string{device}, StagePath: cfg.StagePath,
		ExtraFiles: []*os.File{file},
	}, onStatus, onFrame)
	return client, err
}

// ServeWorker runs the dedicated helper on the descriptors from Start.
// device is a protocol identifier for fd 4, never a path opened by the worker.
func ServeWorker(device string) error {
	if !validDevice(device) {
		return errors.New("ntcamera: invalid worker device name")
	}
	const deviceFD = 4
	defer unix.Close(deviceFD)
	// Reassert nonblocking after os/exec has passed the descriptor.
	if err := unix.SetNonblock(deviceFD, true); err != nil {
		return err
	}
	conn := ntmediabox.WorkerConn()
	defer conn.Close()
	return serve(conn, device, v4l2.New(deviceFD))
}
