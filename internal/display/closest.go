package display

import (
	"math"
	"slices"
)

// scaleWeight weighs a scale's distance from the client's against the
// size's: a wrong scale costs about as much as a size 8% off in both
// directions, so the same pixels at the client's scale win, but a scale
// never buys a much worse size.
const scaleWeight = 0.25

// A display turned from its own orientation costs turnCost, so that it turns
// only for a view of clearly another shape: a wide display for one at least a
// seventh taller than wide, or a quarter where it has a single mode. Once
// turned it costs turnedCost, so that a window resized about there does not
// turn the display back and forth; it goes back for one closer to square than
// about half as much. A larger cost would never turn a 5:4 monitor.
const (
	turnCost   = 0.8
	turnedCost = 0.4
)

// sideways reports whether a transform turns a display on its side.
func sideways(transform int) bool { return transform%2 != 0 }

// quarter returns the transform a quarter turn from a display's own. One on
// its side goes back to how its panel lies rather than upside down, and a
// mirrored one stays mirrored.
func quarter(own int) int {
	if sideways(own) {
		return own &^ 3
	}
	return own + 1
}

// oriented returns modes at a display's own transform, then, with turn, those
// a quarter turn changes the shape of, each with what refs holds for it.
func oriented[R any](modes []Mode, refs []R, own int, turn bool) ([]Mode, []R) {
	var out []Mode
	var outRefs []R
	for _, t := range []int{own, quarter(own)} {
		for i, m := range modes {
			if t != own && (!turn || m.Width == m.Height) {
				continue
			}
			m.Transform = t
			out, outRefs = append(out, m), append(outRefs, refs[i])
		}
	}
	return out, outRefs
}

// ownTransform returns the transform display id had before it followed a view,
// or its current one.
func ownTransform(own map[string]Mode, id string, current int) int {
	if m, ok := own[id]; ok {
		return m.Transform
	}
	return current
}

// orUnturned runs follow, which may turn a display and reports whether it
// tried to, and again keeping it unturned where the system refused the turn.
func orUnturned(follow func(turn bool) (turned bool, err error)) error {
	turned, err := follow(true)
	if err != nil && turned {
		_, err = follow(false)
	}
	return err
}

// Closest returns the index in modes of the mode closest to a view of
// width × height physical pixels at scale, or -1 without modes. It weighs
// how far each side is off, and the aspect ratio's distance twice over,
// since a view fits a picture of another shape only with bars; then the
// scale, when scale is above zero. Of modes
// as close, it keeps current, then takes the highest refresh rate, so a
// view that already fits changes nothing. Modes turned from the display's own
// transform have to be clearly closer than those that are not.
func Closest(modes []Mode, current Mode, own, width, height int, scale float64) int {
	return closest(modes, current, own, width, height, func(m Mode) float64 { return cost(m, width, height, scale) })
}

// ClosestLogical is Closest for systems that may set a mode at a scale other
// than the client's: it compares each mode with the pixels the view has at
// that mode's scale, so the desktop keeps the view's logical size where no
// mode has its pixels, and the client's scale wins only among sizes about as
// close. Without a scale of the client's, it is Closest.
func ClosestLogical(modes []Mode, current Mode, own, width, height int, scale float64) int {
	return closest(modes, current, own, width, height, func(m Mode) float64 {
		w, h := scaledTarget(width, height, scale, orOne(m.Scale))
		return cost(m, w, h, scale)
	})
}

// ClosestAt is ClosestLogical for a display whose own scale stays whatever
// its mode, so scales play no part beyond the view's size.
func ClosestAt(modes []Mode, current Mode, own, width, height int, clientScale, displayScale float64) int {
	width, height = scaledTarget(width, height, clientScale, displayScale)
	return Closest(modes, current, own, width, height, 0)
}

// scaledTarget converts a view's physical pixels at clientScale to those of
// the same logical size at displayScale.
func scaledTarget(width, height int, clientScale, displayScale float64) (int, int) {
	if width <= 0 || height <= 0 || clientScale <= 0 || displayScale <= 0 {
		return width, height
	}
	targetW := max(1, int(math.Round(float64(width)*displayScale/clientScale)))
	targetH := max(1, int(math.Round(float64(height)*displayScale/clientScale)))
	return targetW, targetH
}

// followScales returns the scales to try each mode at for a view at scale on
// a display at current: the view's, for sharpness, the display's own, and 1,
// without which a display that went to the view's scale would lose the modes
// that only fit at 1. A view at 1 has no pixels for a finer desktop.
func followScales(current, scale float64) []float64 {
	switch {
	case scale <= 0:
		return []float64{current}
	case scale <= 1:
		return []float64{1, scale}
	}
	return []float64{current, scale, 1}
}

func closest(modes []Mode, current Mode, own, width, height int, cost func(Mode) float64) int {
	if width <= 0 || height <= 0 {
		return -1
	}
	turn := turnCost
	if sideways(current.Transform) != sideways(own) {
		turn = turnedCost
	}
	best, bestCost := -1, math.Inf(1)
	for i, m := range modes {
		if m.Width <= 0 || m.Height <= 0 {
			continue
		}
		c := cost(m)
		if sideways(m.Transform) != sideways(own) {
			c += turn
		}
		switch {
		case best < 0 || c < bestCost-1e-9:
		case c > bestCost+1e-9, modes[best] == current:
			continue
		case m != current && m.Refresh <= modes[best].Refresh:
			continue
		}
		best, bestCost = i, c
	}
	return best
}

func cost(m Mode, width, height int, scale float64) float64 {
	w, h := m.Size()
	dw := math.Log(float64(w) / float64(width))
	dh := math.Log(float64(h) / float64(height))
	c := math.Abs(dw) + math.Abs(dh) + 2*math.Abs(dw-dh)
	if scale > 0 {
		c += scaleWeight * math.Abs(math.Log(orOne(m.Scale)/scale))
	}
	return c
}

func orOne(scale float64) float64 {
	if scale <= 0 {
		return 1
	}
	return scale
}

// Fits reports whether the mode Closest picks has exactly width × height
// pixels, so the view shows it without bars.
func Fits(modes []Mode, current Mode, width, height int, scale float64) bool {
	i := Closest(modes, current, current.Transform, width, height, scale)
	if i < 0 {
		return false
	}
	w, h := modes[i].Size()
	return w == width && h == height
}

// sameSize reports whether modes hold no two sizes or scales, so that no view
// changes a display that has only them.
func sameSize(modes []Mode) bool {
	return !slices.ContainsFunc(modes, func(m Mode) bool {
		w, h := m.Size()
		w0, h0 := modes[0].Size()
		return w != w0 || h != h0 || m.Scale != modes[0].Scale
	})
}

// WholeScale returns the scale nearest scale, of those wl_fixed holds, that
// divides width × height into whole logical pixels, or 1.
func WholeScale(width, height int, scale float64) float64 {
	if scale <= 1 {
		return 1
	}
	target := int(math.Round(scale * 256))
	for d := 0; d <= target-256; d++ {
		for _, n := range []int{target - d, target + d} {
			if s := float64(n) / 256; n >= 256 && whole(width, s) && whole(height, s) {
				return s
			}
		}
	}
	return 1
}

func whole(pixels int, scale float64) bool {
	v := float64(pixels) / scale
	return math.Abs(v-math.Round(v)) < 1e-3
}
