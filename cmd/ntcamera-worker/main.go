// Command ntcamera-worker serves one inherited camera under ntconfine-stage.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"nimbleterminal.dev/ntcamera"
)

func main() {
	var err error
	switch {
	case len(os.Args) == 2:
		err = ntcamera.ServeWorker(os.Args[1])
	case len(os.Args) == 3 && os.Args[1] == "--list-devices" && os.Args[2] == "avfoundation":
		err = ntcamera.ServeModeProbe("")
	case len(os.Args) == 3 && os.Args[1] == "--list-modes" && os.Args[2] != "":
		err = ntcamera.ServeModeProbe(os.Args[2])
	case len(os.Args) == 3 && os.Args[1] == "--camera-permission" && (os.Args[2] == "query" || os.Args[2] == "request"):
		err = ntcamera.ServePermissionProbe(os.Args[2] == "request")
	default:
		fmt.Fprintln(os.Stderr, "ntcamera-worker requires a device name and inherited helper descriptors")
		os.Exit(2)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
