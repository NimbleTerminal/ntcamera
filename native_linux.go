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

func startHelper(cfg WorkerConfig, mode Mode, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
	device := mode.Device
	if !validDevice(device) || (mode.Format != "YUYV" && mode.Format != "UYVY") {
		return nil, errors.New("ntcamera: Linux capture requires videoN and YUYV or UYVY")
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

	path := "/dev/" + device // Start validated the bare name.
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	if err := checkVideoDevice(fd, path); err != nil {
		return nil, err
	}
	client, _, err := ntmediabox.StartMediaHelper(ntmediabox.HelperConfig{
		Policy:     ntmediabox.Policy{ExecPaths: []string{worker}},
		WorkerPath: worker, WorkerArgs: []string{device}, StagePath: cfg.StagePath,
		ExtraFiles: []*os.File{file},
	}, onStatus, onFrame)
	return client, err
}

func checkVideoDevice(fd int, name string) error {
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFCHR || unix.Major(uint64(stat.Rdev)) != 81 {
		return fmt.Errorf("ntcamera: %s is not a video4linux character device", name)
	}
	return nil
}

// ServeWorker runs the dedicated helper on the descriptors from Start.
// device is a protocol identifier for fd 4, never a path opened by the worker.
func ServeWorker(device string) error {
	if !validDevice(device) {
		return errors.New("ntcamera: invalid worker device name")
	}
	const (
		connFD   = 3
		deviceFD = 4
	)
	var stat unix.Stat_t
	if err := unix.Fstat(connFD, &stat); err != nil {
		return err
	}
	if kind := stat.Mode & unix.S_IFMT; kind != unix.S_IFSOCK && kind != unix.S_IFIFO {
		return errors.New("ntcamera: fd 3 is not a helper connection")
	}
	if err := checkVideoDevice(deviceFD, "fd 4"); err != nil {
		return err
	}
	defer unix.Close(deviceFD)
	// Reassert nonblocking after os/exec has passed the descriptor.
	if err := unix.SetNonblock(deviceFD, true); err != nil {
		return err
	}
	conn := ntmediabox.WorkerConn()
	defer conn.Close()
	return serve(conn, device, v4l2.New(deviceFD))
}
