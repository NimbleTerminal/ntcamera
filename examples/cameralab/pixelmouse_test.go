package main

import (
	"context"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

func report(v ansi.ModeSetting) tea.ModeReportMsg {
	return tea.ModeReportMsg{Mode: ansi.ModeMouseExtSgrPixel, Value: v}
}

const turnOn = ansi.SetModeMouseExtSgrPixel + ansi.RequestModeMouseExtSgrPixel

func TestPixelMouseTurnsOnOnlyWhenTheTerminalConfirms(t *testing.T) {
	var p pixelMouse
	if seq := p.update(report(ansi.ModeReset)); seq != "" {
		t.Fatalf("asked for pixel reports before the cell size was known: %q", seq)
	}
	if seq := p.update(uv.CellSizeEvent{Width: 10, Height: 20}); seq != turnOn {
		t.Fatalf("after the cell size, sent %q, want %q", seq, turnOn)
	}
	if w, h := p.cellSize(); w != 0 || h != 0 {
		t.Fatal("read reports as pixels before the terminal confirmed the mode")
	}
	if seq := p.update(uv.CellSizeEvent{Width: 10, Height: 20}); seq != "" {
		t.Fatalf("asked again while a request was pending: %q", seq)
	}
	if seq := p.update(report(ansi.ModeSet)); seq != "" {
		t.Fatalf("confirmed mode sent %q", seq)
	}
	if w, h := p.cellSize(); w != 10 || h != 20 {
		t.Fatalf("cell size %dx%d after confirmation, want 10x20", w, h)
	}
	p.update(uv.CellSizeEvent{Width: 18, Height: 36})
	if w, h := p.cellSize(); w != 18 || h != 36 {
		t.Fatalf("cell size %dx%d after the font changed, want 18x36", w, h)
	}
	if p.exitSeq() != ansi.ResetModeMouseExtSgrPixel {
		t.Fatal("exit does not turn the mode off")
	}
}

func TestPixelMouseStaysOffWhereUnrecognized(t *testing.T) {
	var p pixelMouse
	p.update(report(ansi.ModeNotRecognized))
	if seq := p.update(uv.CellSizeEvent{Width: 10, Height: 20}); seq != "" {
		t.Fatalf("asked an unrecognizing terminal for pixel reports: %q", seq)
	}
	if seq := p.update(tea.WindowSizeMsg{Width: 80, Height: 24}); seq != "" {
		t.Fatalf("asked an unrecognizing terminal for its cell size: %q", seq)
	}
	if p.exitSeq() != "" {
		t.Fatal("exit sends a reset the terminal does not need")
	}
}

func TestPixelMouseGivesUpWhenTheTerminalDoesNotFollow(t *testing.T) {
	var p pixelMouse
	p.update(uv.CellSizeEvent{Width: 10, Height: 20})
	if seq := p.update(report(ansi.ModeReset)); seq != turnOn {
		t.Fatalf("sent %q, want %q", seq, turnOn)
	}
	if seq := p.update(report(ansi.ModeReset)); seq != "" {
		t.Fatalf("asked again after the terminal ignored the mode: %q", seq)
	}
	if w, h := p.cellSize(); w != 0 || h != 0 {
		t.Fatal("reads reports as pixels though the mode is off")
	}
}

func TestPixelMouseAsksForTheCellSizeOnResize(t *testing.T) {
	var p pixelMouse
	p.update(report(ansi.ModeReset))
	if seq := p.update(tea.WindowSizeMsg{Width: 80, Height: 24}); seq != ansi.WindowOp(16) {
		t.Fatalf("resize sent %q, want a cell size request", seq)
	}
}

func TestLabReadsPixelMouseReports(t *testing.T) {
	if !nativeTerminal {
		t.Skip("native terminal input")
	}
	m := newLab(context.Background(), "")
	defer m.preview.Close()
	defer m.panelPicture.Close()
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 20})
	m.Update(report(ansi.ModeReset))
	m.Update(uv.CellSizeEvent{Width: 10, Height: 20})
	m.Update(tea.MouseMotionMsg{X: 95, Y: 37})
	if m.ui.Input.MouseX != 95 || m.ui.Input.MouseY != 37 {
		t.Fatalf("before confirmation, motion at cell (95,37) read as (%d,%d)", m.ui.Input.MouseX, m.ui.Input.MouseY)
	}
	m.Update(report(ansi.ModeSet))
	m.Update(tea.MouseMotionMsg{X: 95, Y: 37})
	if m.ui.Input.MouseX != 9 || m.ui.Input.MouseY != 1 || m.ui.Input.MousePixelX != 95 {
		t.Fatalf("pixel (95,37) read as cell (%d,%d), pixel x %d", m.ui.Input.MouseX, m.ui.Input.MouseY, m.ui.Input.MousePixelX)
	}
}
