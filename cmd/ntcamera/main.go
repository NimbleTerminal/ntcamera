// Command ntcamera lists native cameras and previews a selected video mode.
package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/spf13/pflag"
	"nimbleterminal.dev/ntcamera"
)

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, s)
}

func describe(r ntcamera.ModeRange) string {
	if r.Min == r.Max {
		return fmt.Sprintf("%s %d×%d", r.Format, r.Min.X, r.Min.Y)
	}
	return fmt.Sprintf("%s %d×%d to %d×%d (step %d×%d)", r.Format, r.Min.X, r.Min.Y, r.Max.X, r.Max.Y, r.Step.X, r.Step.Y)
}

// Offer a bounded selection on a stepwise grid, including both extremes.
// The text listing preserves the complete grid for programmatic callers.
func choices(device string, ranges []ntcamera.ModeRange) []ntcamera.Mode {
	var modes []ntcamera.Mode
	seen := map[ntcamera.Mode]bool{}
	for _, r := range ranges {
		for _, target := range []image.Point{{640, 480}, {320, 240}, {1280, 720}, {1920, 1080}, r.Min, r.Max} {
			m, ok := ntcamera.ChooseMode(device, []ntcamera.ModeRange{r}, target)
			if !ok {
				continue
			}
			if !seen[m] {
				modes = append(modes, m)
				seen[m] = true
			}
		}
	}
	// Prefer a modest preview mode even when the driver lists 4K first.
	slices.SortStableFunc(modes, func(a, b ntcamera.Mode) int {
		distance := func(m ntcamera.Mode) int {
			dx, dy := m.Width-640, m.Height-480
			return dx*dx + dy*dy
		}
		return distance(a) - distance(b)
	})
	return modes
}

type options struct {
	list   bool
	device string
}

func parseOptions(args []string) (options, error) {
	var opts options
	flags := pflag.NewFlagSet("ntcamera", pflag.ContinueOnError)
	flags.BoolVarP(&opts.list, "list", "l", false, "list camera names and IDs")
	flags.StringVar(&opts.device, "list-modes", "", "list capture formats and sizes for a camera ID from --list")

	// Accept the original Go flag spellings without rewriting a device ID or
	// anything following the standard end-of-options marker.
	args = slices.Clone(args)
	for i := 0; i < len(args); i++ {
		name, _, assigned := strings.Cut(args[i], "=")
		if name == "--" {
			break
		}
		switch name {
		case "-list", "-list-modes", "-help":
			args[i] = "-" + args[i]
		}
		if !assigned && (name == "-list-modes" || name == "--list-modes") {
			i++
		}
	}
	if err := flags.Parse(args); err != nil {
		return opts, err
	}
	if flags.Changed("list-modes") && opts.device == "" {
		return opts, errors.New("--list-modes needs a camera ID from --list")
	}
	if flags.NArg() != 0 || (opts.list && opts.device != "") {
		return opts, errors.New("use ntcamera, ntcamera --list, or ntcamera --list-modes DEVICE")
	}
	return opts, nil
}

func run() error {
	opts, err := parseOptions(os.Args[1:])
	if errors.Is(err, pflag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	if opts.device != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		ranges, err := ntcamera.ListModes(ctx, ntcamera.WorkerConfig{}, opts.device)
		if err != nil {
			return err
		}
		if len(ranges) == 0 {
			return errors.New("device reported no compatible capture sizes")
		}
		for _, r := range ranges {
			fmt.Println(describe(r))
		}
		return nil
	}
	devices, err := ntcamera.ListDevices()
	if err != nil {
		return err
	}
	if opts.list {
		for _, d := range devices {
			fmt.Printf("%s\t%s\n", d.ID, clean(d.Name))
		}
		return nil
	}
	m := newPicker(devices)
	defer m.close()
	_, err = tea.NewProgram(m).Run()
	return err
}

func main() {
	if err := run(); err != nil {
		if errors.Is(err, ntcamera.ErrUnsupported) {
			err = errors.New("camera discovery requires Linux amd64/arm64 or the macOS development bundle (task picker)")
		}
		fmt.Fprintln(os.Stderr, "ntcamera:", clean(err.Error()))
		os.Exit(1)
	}
}
