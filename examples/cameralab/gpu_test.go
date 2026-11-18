package main

import (
	"context"
	"image"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"nimbleterminal.dev/ntpicture"
)

func TestLabUpdate(t *testing.T) {
	m := newLab(context.Background(), "")
	m.activeTab = 1

	// Control changes submit a render job immediately without waiting for tick.
	m.Update(pickCenter{x: 25, y: 75})
	select {
	case job := <-m.jobs:
		if job.controls.centerX != 25 || job.controls.centerY != 75 {
			t.Fatalf("unexpected queued controls: %+v", job.controls)
		}
	default:
		t.Fatal("expected immediate render job after control update")
	}

	// Uppercase hotkeys match the [R] and [C] labels.
	m.Update(tea.KeyPressMsg{Text: "R", Code: 'R'})
	if m.controls != neutral {
		t.Fatalf("uppercase R did not reset controls: %+v", m.controls)
	}
	<-m.jobs

	m.Update(tea.KeyPressMsg{Text: "C", Code: 'C'})
	if m.session == nil {
		t.Fatal("uppercase C did not start camera session")
	}
	m.stopCamera()
	m.captures.Wait()

	// Short native terminals suppress the preview instead of overflowing alt-screen.
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 15})
	m.Update(rendered{generation: m.generation, image: image.NewNRGBA(image.Rect(0, 0, 16, 16))})
	if nativeTerminal && m.preview.View() != "" {
		t.Fatalf("expected empty preview at height 15, got %q", m.preview.View())
	}
	if lines := strings.Count(m.View().Content, "\n") + 1; lines > 15 {
		t.Fatalf("view has %d lines, want <= 15", lines)
	}
}

func TestNativePanelFollowsPreviewMode(t *testing.T) {
	if !nativeTerminal {
		t.Skip("native terminal rendering")
	}
	t.Setenv("NT_KITTY", "0")
	m := newLab(context.Background(), "")
	defer m.preview.Close()
	defer m.panelPicture.Close()
	size := tea.WindowSizeMsg{Width: 48, Height: 20}
	m.Update(size)
	if m.panelPicture.Status().Generation != 0 {
		t.Fatal("submitted raster controls in glyph mode")
	}
	m.Update(ntpicture.KittyCapabilityMsg{Capability: ntpicture.KittyCapabilitySupported})
	if m.preview.Mode() != ntpicture.PictureKitty || m.panelPicture.Mode() != ntpicture.PictureKitty {
		t.Fatal("both preview and controls should switch to raster")
	}
	if w, h := m.panelPicture.Size(); w != 48 || h != 15 {
		t.Fatalf("raster controls occupy %dx%d cells", w, h)
	}
	gen := m.panelPicture.Status().Generation
	m.Update(rendered{image: image.NewNRGBA(image.Rect(0, 0, 4, 4))})
	m.Update(rendered{image: image.NewNRGBA(image.Rect(0, 0, 4, 4))})
	if m.panelPicture.Status().Generation != gen+1 {
		t.Fatal("only the change to the GPU status should redraw the controls")
	}
}

// Opt in on a host with a WebGPU adapter. Exercise the actual shader, including
// upload, bind group order, uniform packing, readback, and orientation.
func TestCameraGrade(t *testing.T) {
	if os.Getenv("NTCAMERA_TEST_GPU") == "" {
		t.Skip("set NTCAMERA_TEST_GPU to use a GPU")
	}
	src := colorBars()
	ctx := context.Background()
	f, err := newFilter(ctx, src.Bounds())
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	t.Logf("GPU adapter: %+v", f.r.AdapterInfo())
	tests := []struct {
		name    string
		c       controls
		x, y    int
		r, g, b int
	}{
		{"neutral", neutral, 80, 30, 210, 210, 0},
		{"desaturate", controls{contrast: 1}, 80, 30, 195, 195, 195},
		{"contrast", controls{contrast: 0, saturation: 1}, 80, 30, 128, 128, 128},
		{"exposure", controls{exposure: -1, contrast: 1, saturation: 1}, 80, 30, 153, 153, 0},
		{"mirror", controls{contrast: 1, saturation: 1, mirror: true}, 80, 30, 210, 0, 0},
		{"blur across edge", controls{contrast: 1, saturation: 1, blurRadius: 6}, 68, 30, 210, 210, 144},
		{"swirl positive", controls{contrast: 1, saturation: 1, swirlDegrees: 180, centerX: 50, centerY: 50}, 240, 100, 210, 0, 210},
		{"swirl negative", controls{contrast: 1, saturation: 1, swirlDegrees: -180, centerX: 50, centerY: 50}, 240, 100, 0, 210, 210},
		{"swirl outside radius", controls{contrast: 1, saturation: 1, swirlDegrees: 360, centerX: 50, centerY: 50}, 80, 30, 210, 210, 0},
		{"swirl at upper left", controls{contrast: 1, saturation: 1, swirlDegrees: 180, centerX: 25, centerY: 25}, 120, 10, 0, 210, 210},
		{"mirrored off-center swirl", controls{contrast: 1, saturation: 1, swirlDegrees: 180, centerX: 25, centerY: 25, mirror: true}, 120, 10, 0, 0, 210},
		{"swirl with color grade", controls{contrast: 1, swirlDegrees: 180, centerX: 50, centerY: 50}, 240, 100, 60, 60, 60},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			img, err := f.apply(ctx, src, tc.c)
			if err != nil {
				t.Fatal(err)
			}
			v := img.NRGBAAt(tc.x, tc.y)
			for _, pair := range [][2]int{{int(v.R), tc.r}, {int(v.G), tc.g}, {int(v.B), tc.b}, {int(v.A), 255}} {
				if pair[0] < pair[1]-1 || pair[0] > pair[1]+1 {
					t.Fatalf("got %v, want RGB(%d, %d, %d)", v, tc.r, tc.g, tc.b)
				}
			}
		})
	}
}
