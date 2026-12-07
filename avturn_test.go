package ntcamera

import (
	"fmt"
	"math"
	"testing"
)

func angle(degrees int) avAngle { return avAngle{degrees: degrees, read: true} }

// A coordinator angle counts as a quarter turn when it is within ten
// degrees of one, whatever its sign, up to ten full turns. One further off
// or larger, one that is not a finite number, and one not read count as
// none.
func TestAVAngleQuarter(t *testing.T) {
	for _, c := range []struct {
		a    avAngle
		q    int
		read bool
	}{
		{angle(0), 0, true}, {angle(90), 1, true}, {angle(180), 2, true}, {angle(270), 3, true},
		{angle(360), 0, true}, {angle(450), 1, true}, {angle(-90), 3, true}, {angle(-270), 1, true},
		{angle(89), 1, true}, {angle(80), 1, true}, {angle(100), 1, true}, {angle(359), 0, true}, {angle(-5), 0, true},
		{angle(3600), 0, true}, {angle(-3510), 1, true},
		{angle(79), 0, false}, {angle(101), 0, false}, {angle(45), 0, false}, {angle(135), 0, false}, {angle(-45), 0, false},
		// More than ten full turns is no angle a coordinator gives, such as
		// the billion degrees the bridge holds a larger one to.
		{angle(3690), 0, false}, {angle(1_000_000_000), 0, false}, {angle(math.MinInt), 0, false}, {angle(math.MaxInt), 0, false},
		{angle(avRotationNotFinite), 0, false},
		{avAngle{}, 0, false},
		{avAngleOf(avAngleNone), 0, false},
	} {
		q, read := c.a.quarter()
		if q != c.q || read != c.read {
			t.Errorf("%+v: %d quarter turns, read %v; want %d, %v", c.a, q, read, c.q, c.read)
		}
	}
}

// turnStep is one upright frame: the interface orientation and the angles
// the bridge read with it, and the turns and source expected.
type turnStep struct {
	orientation       interfaceOrientation
	horizon, relative avAngle
	turns             int
	source            turnSource
}

func checkTurns(t *testing.T, name string, f *avFrames, steps []turnStep) {
	t.Helper()
	for i, s := range steps {
		turns, source, deliver := f.quarterTurns(avLayout{orientation: s.orientation, horizon: s.horizon, relative: s.relative})
		if !deliver || turns != s.turns || source != s.source {
			t.Errorf("%s, frame %d (%+v): %d turns from %d, deliver %v; want %d from %d", name, i, s, turns, source, deliver, s.turns, s.source)
		}
	}
}

// On iOS 27 and later the coordinator's angle for the interface orientation
// is the turn, for any camera however it is mounted. A front camera whose
// buffer is already upright in portrait, which the table would turn a
// quarter turn, is not turned; a camera mounted as the table expects is
// turned as before.
func TestAVTurnsFromTheInterfaceAngle(t *testing.T) {
	for _, position := range []Position{PositionFront, PositionBack} {
		upright := &avFrames{upright: true, position: position}
		checkTurns(t, fmt.Sprintf("%v camera upright in portrait", position), upright, []turnStep{
			{interfacePortrait, angle(0), angle(0), 0, turnInterfaceAngle},
			{interfaceLandscapeRight, angle(270), angle(270), 3, turnInterfaceAngle},
			{interfaceLandscapeLeft, angle(90), angle(90), 1, turnInterfaceAngle},
			{interfacePortraitUpsideDown, angle(180), angle(180), 2, turnInterfaceAngle},
			// It follows the interface, not gravity: a portrait interface
			// on a device held sideways keeps the portrait turn.
			{interfacePortrait, angle(90), angle(0), 0, turnInterfaceAngle},
			// An unknown interface is asked for as portrait.
			{interfaceUnknown, angle(0), angle(0), 0, turnInterfaceAngle},
		})
	}
	classic := &avFrames{upright: true, position: PositionFront}
	checkTurns(t, "front camera mounted as the table expects", classic, []turnStep{
		{interfacePortrait, angle(90), angle(90), uprightTurns(PositionFront, interfacePortrait), turnInterfaceAngle},
		{interfaceLandscapeRight, angle(180), angle(180), uprightTurns(PositionFront, interfaceLandscapeRight), turnInterfaceAngle},
		{interfaceLandscapeLeft, angle(0), angle(0), uprightTurns(PositionFront, interfaceLandscapeLeft), turnInterfaceAngle},
		{interfacePortrait, angle(91), angle(89), 1, turnInterfaceAngle},
	})
}

// On iOS 17 to 26 the coordinator gives only the horizon-level angle,
// which follows gravity. At the first upright frame after a start, the
// difference between it and the table is taken as the camera's mounting,
// and kept: later frames turn by the table for their interface plus that
// difference, so a portrait interface on a device held sideways keeps its
// turn.
func TestAVTurnsFromTheHorizonAngleAtTheStart(t *testing.T) {
	// A front camera whose buffer is upright in portrait: the coordinator
	// says 0 where the table says one quarter turn.
	f := &avFrames{upright: true, position: PositionFront}
	checkTurns(t, "front camera upright in portrait, iOS 26", f, []turnStep{
		{interfacePortrait, angle(0), avAngle{}, 0, turnHorizonAngle},
		// Held sideways with the interface locked: the angle moves, the
		// turn does not.
		{interfacePortrait, angle(270), avAngle{}, 0, turnHorizonAngle},
		// The interface turns: the table's turn for it, less one.
		{interfaceLandscapeRight, angle(90), avAngle{}, (uprightTurns(PositionFront, interfaceLandscapeRight) + 3) % 4, turnHorizonAngle},
		{interfaceLandscapeLeft, avAngle{}, avAngle{}, (uprightTurns(PositionFront, interfaceLandscapeLeft) + 3) % 4, turnHorizonAngle},
	})
	// A camera mounted as the table expects keeps the table's turns,
	// including in a locked portrait interface held sideways.
	classic := &avFrames{upright: true, position: PositionBack}
	checkTurns(t, "back camera as the table expects, iOS 26", classic, []turnStep{
		{interfacePortrait, angle(90), avAngle{}, 1, turnHorizonAngle},
		{interfacePortrait, angle(0), avAngle{}, 1, turnHorizonAngle},
		{interfaceLandscapeLeft, angle(180), avAngle{}, 2, turnHorizonAngle},
	})
	// Until an angle is read, the table; the first one read is the one kept.
	late := &avFrames{upright: true, position: PositionFront}
	checkTurns(t, "angle read late", late, []turnStep{
		{interfacePortrait, avAngle{}, avAngle{}, 1, turnTable},
		{interfacePortrait, angle(avRotationNotFinite), avAngle{}, 1, turnTable},
		{interfacePortrait, angle(45), avAngle{}, 1, turnTable},
		{interfacePortrait, angle(0), avAngle{}, 0, turnHorizonAngle},
		{interfacePortrait, angle(90), avAngle{}, 0, turnHorizonAngle},
	})
	// A new start learns afresh.
	late.restart()
	checkTurns(t, "after a restart", late, []turnStep{
		{interfacePortrait, angle(90), avAngle{}, 1, turnHorizonAngle},
	})
	// An interface angle, where there is one, is used before the kept
	// difference, and an unusable one falls back to it.
	both := &avFrames{upright: true, position: PositionFront}
	checkTurns(t, "both angles", both, []turnStep{
		{interfacePortrait, angle(0), angle(avRotationNotFinite), 0, turnHorizonAngle},
		{interfacePortrait, angle(0), angle(90), 1, turnInterfaceAngle},
		{interfacePortrait, angle(0), angle(44), 0, turnHorizonAngle},
	})
}

// Where there is no coordinator, before iOS 17 or outside an app, the
// table alone gives the turn, as before.
func TestAVTurnsFromTheTableWithoutACoordinator(t *testing.T) {
	for _, position := range []Position{PositionFront, PositionBack} {
		f := &avFrames{upright: true, position: position}
		var steps []turnStep
		for _, o := range []interfaceOrientation{interfacePortrait, interfaceLandscapeRight, interfaceLandscapeLeft, interfacePortraitUpsideDown, interfaceUnknown} {
			steps = append(steps, turnStep{o, avAngle{}, avAngle{}, uprightTurns(position, o), turnTable})
		}
		checkTurns(t, fmt.Sprintf("%v camera without a coordinator", position), f, steps)
	}
}

// Frames that are not upright, and frames from a camera that does not turn
// with the screen, are not turned whatever the angles say. Upright frames
// from a built-in camera wait for the interface orientation.
func TestAVTurnsNotForTheInterface(t *testing.T) {
	for _, c := range []struct {
		f       avFrames
		l       avLayout
		deliver bool
	}{
		{avFrames{position: PositionFront}, avLayout{orientation: interfacePortrait, horizon: angle(90), relative: angle(90)}, true},
		{avFrames{upright: true, position: PositionExternal}, avLayout{orientation: interfacePortrait, horizon: angle(90), relative: angle(90)}, true},
		{avFrames{upright: true, position: PositionUnknown}, avLayout{orientation: interfacePending}, true},
		{avFrames{upright: true, position: PositionFront}, avLayout{orientation: interfacePending, horizon: angle(90), relative: angle(90)}, false},
		{avFrames{upright: true, position: PositionBack}, avLayout{orientation: interfacePending}, false},
	} {
		turns, source, deliver := c.f.quarterTurns(c.l)
		if turns != 0 || source != turnNone || deliver != c.deliver || c.f.latched {
			t.Errorf("%+v, %+v: %d turns from %d, deliver %v, latched %v; want none, deliver %v", c.f, c.l, turns, source, deliver, c.f.latched, c.deliver)
		}
	}
}

// The case seen on a phone: a front camera whose buffer comes already
// upright in portrait. With the coordinator's angles the frame is the
// buffer as it came; the table alone, before iOS 17, still turns it a
// quarter turn, which shows the picture on its side.
func TestAVFrameFromABufferAlreadyUpright(t *testing.T) {
	buf, l := bgraBuffer(9, 16, 4, 5)
	l.orientation = interfacePortrait
	for _, c := range []struct {
		name              string
		horizon, relative avAngle
		rotation          int
		w, h              int
		from              func(x, y int) (int, int)
	}{
		{"iOS 27", angle(0), angle(0), 0, 9, 16, same},
		{"iOS 26", angle(0), avAngle{}, 0, 9, 16, same},
		// A connection that turned the buffer a quarter turn itself is
		// turned back by three.
		{"iOS 27, connection turned", angle(0), angle(0), 90, 16, 9, func(x, y int) (int, int) { return 9 - 1 - y, x }},
		{"no coordinator", avAngle{}, avAngle{}, 0, 16, 9, func(x, y int) (int, int) { return y, 16 - 1 - x }},
	} {
		f := &avFrames{width: 1280, height: 720, upright: true, position: PositionFront}
		l := l
		l.horizon, l.relative, l.rotation = c.horizon, c.relative, c.rotation
		r := &reader{t: t, buf: buf}
		pix, w, h, err := f.frame(l, r.read, 64, 64)
		if err != nil || w != c.w || h != c.h {
			t.Fatalf("%s: %dx%d, %v; want %dx%d", c.name, w, h, err, c.w, c.h)
		}
		checkPicture(t, pix, w, h, 5, c.from)
	}
}
