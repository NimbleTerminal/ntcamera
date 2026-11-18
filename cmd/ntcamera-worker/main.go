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
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "ntcamera-worker requires a device name and inherited helper descriptors")
		os.Exit(2)
	}
	if err := ntcamera.ServeWorker(os.Args[1]); err != nil && !errors.Is(err, io.EOF) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
