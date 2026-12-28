//go:build linux && !android

package display

import (
	"errors"
	"fmt"
	"image"
	"math"
	"math/bits"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo-remote/internal/x11"
)

// xDisplays sets X11 outputs' modes through RANDR, on a connection of its
// own for each call, so each starts from the server's current state.
// Outputs are named as RANDR names them, as DP-1. X11 has no scale of an
// output's own, so modes carry none.
type xDisplays struct {
	connect func() (*x11.Conn, error)
}

// NewX11 returns the backend of this X11 display's outputs.
func NewX11() (Backend, error) {
	d := xDisplays{connect: x11.Connect}
	conn, err := d.open()
	if err != nil {
		return nil, err
	}
	conn.Close()
	return d, nil
}

func (d xDisplays) open() (*x11.Conn, error) {
	conn, err := d.connect()
	if err != nil {
		return nil, err
	}
	if _, err := conn.Init(x11.RandR); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func (d xDisplays) Modes() (map[string]Mode, error) {
	conn, err := d.open()
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	res, heads, err := conn.Heads()
	if err != nil {
		return nil, err
	}
	modes := map[string]Mode{}
	for _, h := range heads {
		if m, ok := res.Modes[h.Crtc.Mode]; ok {
			modes[h.Output.Name] = xCurrent(m, h)
		}
	}
	return modes, nil
}

func xMode(m x11.ModeInfo) Mode { return Mode{Width: m.Width, Height: m.Height, Refresh: m.Refresh} }

// xCurrent returns the mode m head h shows, with its orientation.
func xCurrent(m x11.ModeInfo, h x11.Head) Mode {
	mode := xMode(m)
	mode.Transform = xTransform(h.Crtc.Rotation)
	return mode
}

// RANDR's rotations are bits, the first four a count of quarter turns and the
// next two the reflections in x and y. A Transform holds the count and, from 4
// up, the reflections.
const (
	xTurns       = 0xF
	xReflections = 4
)

func xTransform(rotation uint16) int {
	turns := bits.TrailingZeros16(rotation & xTurns)
	if turns > 3 {
		turns = 0
	}
	return turns | int(rotation>>xReflections)&3<<2
}

func xRotation(transform int) uint16 {
	return 1<<(transform&3) | uint16(transform>>2&3)<<xReflections
}

// Follow sets the named output's mode and orientation, or the primary's for "",
// closest to the view's logical size at the desktop's scale.
func (d xDisplays) Follow(name string, own map[string]Mode, width, height int, scale float64) error {
	return orUnturned(func(turn bool) (turned bool, err error) {
		err = d.retry(func(conn *x11.Conn, res *x11.Resources, heads []x11.Head) error {
			i := xHead(heads, name)
			if i < 0 {
				return errors.New("display: no output shows the screen")
			}
			h := heads[i]
			current := xCurrent(res.Modes[h.Crtc.Mode], h)
			transform := ownTransform(own, h.Output.Name, current.Transform)
			modes, ids := xOriented(res, heads, h, transform, turn)
			j := ClosestAt(modes, current, transform, width, height, scale, xScale(conn))
			if j < 0 || ids[j] == h.Crtc.Mode && modes[j].Transform == current.Transform {
				return nil
			}
			turned = modes[j].Transform != transform
			return apply(conn, res, heads, i, res.Modes[ids[j]], modes[j].Transform)
		})
		return turned, err
	})
}

// xOriented returns the modes every output of h's CRTC has at orientation own,
// and those a quarter turn from it where turn is set and the CRTC can turn.
func xOriented(res *x11.Resources, heads []x11.Head, h x11.Head, own int, turn bool) ([]Mode, []uint32) {
	modes, ids := xModes(res, h)
	for _, o := range heads {
		if o.Crtc.ID != h.Crtc.ID || o.Output.ID == h.Output.ID {
			continue
		}
		for i := len(ids) - 1; i >= 0; i-- {
			if !slices.Contains(o.Output.Modes, ids[i]) {
				modes, ids = slices.Delete(modes, i, i+1), slices.Delete(ids, i, i+1)
			}
		}
	}
	to := xRotation(quarter(own))
	return oriented(modes, ids, own, turn && h.Crtc.Rotations&to == to)
}

func (d xDisplays) Fixed(name string) (fixed bool) {
	d.retry(func(conn *x11.Conn, res *x11.Resources, heads []x11.Head) error {
		if i := xHead(heads, name); i >= 0 {
			modes, _ := xOriented(res, heads, heads[i], xTransform(heads[i].Crtc.Rotation), true)
			fixed = sameSize(modes)
		}
		return nil
	})
	return fixed
}

// xHead returns the index of the named output, or the primary one for "".
func xHead(heads []x11.Head, name string) int {
	if name == "" {
		return x11.PrimaryHead(heads)
	}
	return slices.IndexFunc(heads, func(h x11.Head) bool { return h.Output.Name == name })
}

// xModes returns the modes h's output has, and their IDs.
func xModes(res *x11.Resources, h x11.Head) (modes []Mode, ids []uint32) {
	for _, id := range h.Output.Modes {
		if m, ok := res.Modes[id]; ok {
			modes = append(modes, xMode(m))
			ids = append(ids, id)
		}
	}
	return modes, ids
}

// maxResources bounds the resource database read for the desktop's scale.
const maxResources = 1 << 20

// xScale returns the scale the desktop draws at: Xft.dpi of the X resources
// over 96, which desktops set for a HiDPI screen and toolkits read, or 1
// without a plausible one. The screen's own size in millimeters is no
// source, as servers make it up.
func xScale(conn *x11.Conn) float64 {
	p, err := conn.GetProperty(conn.Screen.Root, x11.AtomResourceManager, false, maxResources)
	if err != nil || p.Format != 8 {
		return 1
	}
	return resourceScale(string(p.Value))
}

func resourceScale(resources string) float64 {
	for line := range strings.Lines(resources) {
		name, value, _ := strings.Cut(line, ":")
		if strings.TrimSpace(name) != "Xft.dpi" {
			continue
		}
		if dpi, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil && dpi >= 96 && dpi <= 8*96 {
			return dpi / 96
		}
		break
	}
	return 1
}

func (d xDisplays) Set(name string, mode Mode) error {
	return d.retry(func(conn *x11.Conn, res *x11.Resources, heads []x11.Head) error {
		for i, h := range heads {
			if h.Output.Name != name {
				continue
			}
			if xCurrent(res.Modes[h.Crtc.Mode], h) == mode {
				return nil
			}
			for _, id := range h.Output.Modes {
				m := res.Modes[id]
				if m.Width == mode.Width && m.Height == mode.Height && math.Abs(m.Refresh-mode.Refresh) < 0.01 {
					return apply(conn, res, heads, i, m, mode.Transform)
				}
			}
			return fmt.Errorf("display: output %s offers no mode %dx%d@%g", name, mode.Width, mode.Height, mode.Refresh)
		}
		return fmt.Errorf("display: no output %s shows the screen", name)
	})
}

// retry runs f on the outputs as listed now, again when another client's
// change made them stale.
func (d xDisplays) retry(f func(*x11.Conn, *x11.Resources, []x11.Head) error) error {
	conn, err := d.open()
	if err != nil {
		return err
	}
	defer conn.Close()
	for range 3 {
		res, heads, err := conn.Heads()
		if err != nil {
			return err
		}
		if err = f(conn, res, heads); !errors.Is(err, x11.ErrConfigChanged) {
			return err
		}
	}
	return x11.ErrConfigChanged
}

// apply sets head i's CRTC to mode turned by transform, moving the other CRTCs
// as its size needs and resizing the screen to hold every one.
func apply(conn *x11.Conn, res *x11.Resources, heads []x11.Head, i int, mode x11.ModeInfo, transform int) error {
	crtcs := xCrtcs(heads)
	k := slices.IndexFunc(crtcs, func(c x11.Crtc) bool { return c.ID == heads[i].Crtc.ID })
	w, h := Mode{Width: mode.Width, Height: mode.Height, Transform: transform}.Size()
	boxes := rearrange(xBoxes(crtcs), k, image.Pt(w, h))
	to := slices.Clone(crtcs)
	to[k].Mode, to[k].Rotation = mode.ID, xRotation(transform)
	return configure(conn, res, crtcs, xPlaced(to, boxes))
}

// xCrtcs returns the heads' CRTCs, each once where outputs share one.
func xCrtcs(heads []x11.Head) (crtcs []x11.Crtc) {
	for _, h := range heads {
		if !slices.ContainsFunc(crtcs, func(c x11.Crtc) bool { return c.ID == h.Crtc.ID }) {
			crtcs = append(crtcs, *h.Crtc)
		}
	}
	return crtcs
}

func xBoxes(crtcs []x11.Crtc) []image.Rectangle {
	boxes := make([]image.Rectangle, len(crtcs))
	for i, c := range crtcs {
		boxes[i] = image.Rect(c.Area.X, c.Area.Y, c.Area.X+c.Area.Width, c.Area.Y+c.Area.Height)
	}
	return boxes
}

// xPlaced returns crtcs at boxes.
func xPlaced(crtcs []x11.Crtc, boxes []image.Rectangle) []x11.Crtc {
	out := slices.Clone(crtcs)
	for i, b := range boxes {
		out[i].Area = x11.Area{X: b.Min.X, Y: b.Min.Y, Width: b.Dx(), Height: b.Dy()}
	}
	return out
}

// configure sets the CRTCs, as they are in from, to those of to, and the
// screen's size to hold them.
func configure(conn *x11.Conn, res *x11.Resources, from, to []x11.Crtc) error {
	screen, err := conn.Geometry(conn.Screen.Root)
	if err != nil {
		return err
	}
	size := extent(to)
	conn.GrabServer()
	defer conn.UngrabServer()
	err = reconfigure(conn, res, from, to, size, screen)
	if err != nil && !errors.Is(err, x11.ErrConfigChanged) {
		// Leave the outputs as they were rather than off.
		if now, err := conn.Geometry(conn.Screen.Root); err == nil {
			reconfigure(conn, res, to, from, image.Pt(screen.Width, screen.Height), now)
		}
	}
	return err
}

// extent returns the size of the screen that holds crtcs.
func extent(crtcs []x11.Crtc) (size image.Point) {
	for _, c := range crtcs {
		size.X, size.Y = max(size.X, c.Area.X+c.Area.Width), max(size.Y, c.Area.Y+c.Area.Height)
	}
	return size
}

// reconfigure sets the CRTCs of to that differ from from's, resizing the
// screen from screen to size as xrandr does: those that change go off before
// it shrinks, as one that sticks out of it may not stay on.
func reconfigure(conn *x11.Conn, res *x11.Resources, from, to []x11.Crtc, size image.Point, screen x11.Area) error {
	changed := func(i int) bool {
		return from[i].Area != to[i].Area || from[i].Mode != to[i].Mode || from[i].Rotation != to[i].Rotation
	}
	if size.X < screen.Width || size.Y < screen.Height {
		for i, c := range from {
			if !changed(i) {
				continue
			}
			if err := conn.SetCrtc(c.ID, res.ConfigTime, 0, 0, 0, 1, nil); err != nil {
				return err
			}
		}
	}
	if size.X != screen.Width || size.Y != screen.Height {
		// Keep the screen's dots per inch.
		sc := conn.Screen
		mmW, mmH := size.X*254/960, size.Y*254/960
		if sc.Width > 0 && sc.Height > 0 && sc.WidthMM > 0 && sc.HeightMM > 0 {
			mmW, mmH = size.X*sc.WidthMM/sc.Width, size.Y*sc.HeightMM/sc.Height
		}
		if err := conn.SetScreenSize(size.X, size.Y, mmW, mmH); err != nil {
			return fmt.Errorf("display: resizing the screen to %dx%d: %w", size.X, size.Y, err)
		}
	}
	for i, c := range to {
		if !changed(i) {
			continue
		}
		if err := conn.SetCrtc(c.ID, res.ConfigTime, c.Area.X, c.Area.Y, c.Mode, c.Rotation, c.Outputs); err != nil {
			return err
		}
	}
	return nil
}

func (d xDisplays) Places() (map[string]image.Point, error) {
	places := map[string]image.Point{}
	return places, d.retry(func(conn *x11.Conn, res *x11.Resources, heads []x11.Head) error {
		clear(places)
		for _, h := range heads {
			places[h.Output.Name] = image.Pt(h.Crtc.Area.X, h.Crtc.Area.Y)
		}
		return nil
	})
}

func (d xDisplays) Arrange(places map[string]image.Point) error {
	return d.retry(func(conn *x11.Conn, res *x11.Resources, heads []x11.Head) error {
		crtcs := xCrtcs(heads)
		ids := make([]string, len(crtcs))
		for i, c := range crtcs {
			ids[i] = heads[slices.IndexFunc(heads, func(h x11.Head) bool { return h.Crtc.ID == c.ID })].Output.Name
		}
		boxes, moved := moveTo(xBoxes(crtcs), ids, places)
		if !moved {
			return nil
		}
		return configure(conn, res, crtcs, xPlaced(crtcs, boxes))
	})
}
