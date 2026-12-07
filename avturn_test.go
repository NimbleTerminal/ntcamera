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
// is the turn, for any camera however it is mounted. The fixtures are the
// angles for portrait, landscape right (port on the right), landscape left
// and upside down: for cameras mounted as phones long had them they equal
// the table's turns; for a camera whose buffer is upright in portrait they
// are a quarter turn less, so the front camera's buffer is not turned in
// portrait, where the table would turn it.
func TestAVTurnsFromTheInterfaceAngle(t *testing.T) {
	orientations := []interfaceOrientation{interfacePortrait, interfaceLandscapeRight, interfaceLandscapeLeft, interfacePortraitUpsideDown}
	for _, c := range []struct {
		name         string
		position     Position
		angles       [4]int
		conventional bool
	}{
		{"conventional front camera", PositionFront, [4]int{90, 180, 0, 270}, true},
		{"conventional back camera", PositionBack, [4]int{90, 0, 180, 270}, true},
		{"front camera upright in portrait", PositionFront, [4]int{0, 90, 270, 180}, false},
		{"back camera upright in portrait", PositionBack, [4]int{0, 270, 90, 180}, false},
	} {
		f := &avFrames{upright: true, position: c.position}
		var steps []turnStep
		for i, o := range orientations {
			if table := uprightTurns(c.position, o); c.conventional && c.angles[i] != 90*table {
				t.Fatalf("%s, interface %d: fixture %d degrees, table %d quarter turns", c.name, o, c.angles[i], table)
			}
			steps = append(steps, turnStep{o, angle(c.angles[i]), angle(c.angles[i]), c.angles[i] / 90, turnInterfaceAngle})
		}
		// It follows the interface, not gravity: a portrait interface on
		// a device held port-right keeps the portrait angle's turn.
		steps = append(steps, turnStep{interfacePortrait, angle(c.angles[1]), angle(c.angles[0]), c.angles[0] / 90, turnInterfaceAngle})
		// An angle a little off a quarter turn counts as that turn.
		steps = append(steps, turnStep{interfacePortrait, avAngle{}, angle(c.angles[0] + 7), c.angles[0] / 90, turnInterfaceAngle})
		checkTurns(t, c.name, f, steps)
		if !c.conventional {
			if table := uprightTurns(c.position, interfacePortrait); table == c.angles[0]/90 {
				t.Fatalf("%s: the table agrees in portrait", c.name)
			}
		}
	}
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
		if turns != 0 || source != turnNone || deliver != c.deliver {
			t.Errorf("%+v, %+v: %d turns from %d, deliver %v; want none, deliver %v", c.f, c.l, turns, source, deliver, c.deliver)
		}
	}
}

// The case seen on a phone: a front camera whose buffer comes already
// upright in portrait. With the coordinator's angle for the interface, on
// iOS 27 and later, the frame is the buffer as it came; the table, before
// iOS 27, still turns it a quarter turn, which shows the picture on its
// side.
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
		// Before iOS 27 the table turns it, whatever the horizon angle.
		{"iOS 26", angle(0), avAngle{}, 0, 16, 9, func(x, y int) (int, int) { return y, 16 - 1 - x }},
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

// On iOS 17 to 26 the coordinator gives only its horizon-level angle,
// which follows gravity, not the interface: the turn is the table's,
// whatever that angle says, on the first frame or any later one. A back
// camera in a portrait-only app started with the device held sideways
// (horizon 0) keeps the table's portrait turn for every frame.
func TestAVTurnsBeforeIOS27AreTheTable(t *testing.T) {
	for _, position := range []Position{PositionFront, PositionBack} {
		f := &avFrames{upright: true, position: position}
		var steps []turnStep
		for _, o := range []interfaceOrientation{interfacePortrait, interfaceLandscapeRight, interfaceLandscapeLeft, interfacePortraitUpsideDown, interfaceUnknown} {
			for _, h := range []avAngle{angle(0), angle(90), angle(180), angle(270), angle(45), angle(avRotationNotFinite), {}} {
				steps = append(steps, turnStep{o, h, avAngle{}, uprightTurns(position, o), turnTable})
			}
		}
		checkTurns(t, fmt.Sprintf("%v camera, iOS 17 to 26", position), f, steps)
	}
	// On iOS 27 an interface angle that is not usable falls back to the
	// table the same way.
	unusable := &avFrames{upright: true, position: PositionFront}
	checkTurns(t, "unusable interface angle", unusable, []turnStep{
		{interfacePortrait, angle(0), angle(45), 1, turnTable},
		{interfacePortrait, angle(0), angle(avRotationNotFinite), 1, turnTable},
		{interfaceLandscapeLeft, angle(0), angle(1_000_000_000), 0, turnTable},
	})
	portraitOnly := &avFrames{upright: true, position: PositionBack}
	checkTurns(t, "portrait-only app started held sideways", portraitOnly, []turnStep{
		{interfacePortrait, angle(0), avAngle{}, 1, turnTable},
		{interfacePortrait, angle(90), avAngle{}, 1, turnTable},
		{interfacePortrait, angle(0), avAngle{}, 1, turnTable},
	})
}
