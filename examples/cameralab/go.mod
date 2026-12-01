module nimbleterminal.dev/ntcamera/examples/cameralab

go 1.26.8

require (
	charm.land/bubbletea/v2 v2.2.0
	github.com/gogpu/gputypes v0.8.0
	github.com/gogpu/wgpu v0.34.5
	nimbleterminal.dev/booba v0.13.1
	nimbleterminal.dev/ntcamera v0.0.0
	nimbleterminal.dev/ntgpuimage v0.6.0
	nimbleterminal.dev/ntimgui v0.3.0
	nimbleterminal.dev/ntmediabox v0.2.0
	nimbleterminal.dev/ntpicture v0.2.0
)

require (
	charm.land/bubbles/v2 v2.2.2 // indirect
	charm.land/lipgloss/v2 v2.1.1 // indirect
	github.com/charmbracelet/colorprofile v0.4.3 // indirect
	github.com/charmbracelet/ultraviolet v0.0.0-20261125122737-8ed499892fb4 // indirect
	github.com/charmbracelet/x/ansi v0.12.0 // indirect
	github.com/charmbracelet/x/term v0.2.2 // indirect
	github.com/charmbracelet/x/termios v0.1.1 // indirect
	github.com/charmbracelet/x/windows v0.2.2 // indirect
	github.com/clipperhouse/displaywidth v0.11.0 // indirect
	github.com/clipperhouse/uax29/v2 v2.7.0 // indirect
	github.com/go-webgpu/goffi v0.6.8 // indirect
	github.com/go-webgpu/webgpu v0.5.5 // indirect
	github.com/gogpu/gpucontext v0.31.3 // indirect
	github.com/gogpu/naga v0.20.4 // indirect
	github.com/lrstanley/bubblezone/v2 v2.0.1 // indirect
	github.com/lucasb-eyer/go-colorful v1.4.1 // indirect
	github.com/mattn/go-runewidth v0.0.31 // indirect
	github.com/muesli/cancelreader v0.2.2 // indirect
	github.com/rivo/uniseg v0.4.8-0.20261110175422-3a370411ca06 // indirect
	github.com/spf13/pflag v1.1.0 // indirect
	github.com/xo/terminfo v1.3.1 // indirect
	golang.org/x/image v0.48.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	nimbleterminal.dev/ntcanvas v0.2.0 // indirect
	nimbleterminal.dev/ntconfine v0.2.1-0.20261201184238-913c67d5c801 // indirect
	nimbleterminal.dev/ntconfine/pkg/confine v0.3.0 // indirect
	nimbleterminal.dev/ntmediabox/pkg/mediabox v0.2.0 // indirect
)

replace nimbleterminal.dev/ntcamera => ../..

replace charm.land/bubbletea/v2 => github.com/neomantra/bubbletea/v2 v2.0.0-20261126145951-23be5791808c

tool nimbleterminal.dev/booba/cmd/booba-assets

replace nimbleterminal.dev/ntconfine/pkg/confine v0.3.0 => nimbleterminal.dev/ntconfine/pkg/confine v0.2.1-0.20261201184238-913c67d5c801
