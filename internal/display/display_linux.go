package display

import (
	"errors"
	"fmt"
	"image"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo-remote/internal/wayland"
)

// Requests and events of wlr-output-management, by opcode.
const (
	managerCreateConfiguration = 0
	managerHead                = 0
	managerDone                = 1

	headName        = 0
	headDescription = 1
	headMode        = 3
	headEnabled     = 4
	headCurrentMode = 5
	headPosition    = 6
	headTransform   = 7
	headScale       = 8
	headFinished    = 9

	modeSize     = 0
	modeRefresh  = 1
	modeFinished = 3

	configEnableHead  = 0
	configDisableHead = 1
	configApply       = 2
	configDestroy     = 4
	configSucceeded   = 0
	configFailed      = 1
	configCancelled   = 2

	configHeadSetMode       = 0
	configHeadSetCustomMode = 1
	configHeadSetPosition   = 2
	configHeadSetTransform  = 3
	configHeadSetScale      = 4

	pointerCreate = 0
	pointerMotion = 0
	pointerFrame  = 4
)

// nudgeEvery is how often apply nudges the pointer while it waits.
const nudgeEvery = 100 * time.Millisecond

// wlrDisplays sets outputs' modes and scales through wlr-output-management,
// on a connection of their own for each call, so each starts from the
// compositor's current state. Outputs are named by their connectors, as
// HDMI-A-1.
type wlrDisplays struct{}

// New returns the backend of this Wayland session's outputs.
func New() (Backend, error) {
	s, err := open()
	if err != nil {
		return nil, err
	}
	s.conn.Close()
	return wlrDisplays{}, nil
}

type head struct {
	id          uint32
	name        string
	description string
	enabled     bool
	x, y        int
	transform   int32
	scale       float64
	modes       []*outputMode
	current     *outputMode
}

type outputMode struct {
	id            uint32
	width, height int
	refresh       int32 // in millihertz, 0 when unknown
}

func (m *outputMode) mode(scale float64) Mode {
	return Mode{Width: m.width, Height: m.height, Scale: scale, Refresh: float64(m.refresh) / 1000}
}

// mode returns the head's current mode with its scale and orientation.
func (h *head) mode() Mode {
	m := h.current.mode(h.scale)
	m.Transform = int(h.transform)
	return m
}

// outputs is the compositor's outputs as a connection first lists them.
type outputs struct {
	conn    *wayland.Conn
	manager uint32
	serial  uint32
	heads   []*head
}

func open() (*outputs, error) {
	conn, err := wayland.Connect()
	if err != nil {
		return nil, err
	}
	g, ok := conn.Find("zwlr_output_manager_v1")
	if !ok {
		conn.Close()
		return nil, errors.New("display: the compositor offers no zwlr_output_manager_v1; following needs a wlroots compositor such as Hyprland or Sway")
	}
	s := &outputs{conn: conn}
	done := false
	s.manager, _ = conn.Bind(g, 4, func(e *wayland.Event) {
		switch e.Opcode {
		case managerHead:
			h := &head{id: e.Uint(), scale: 1}
			s.heads = append(s.heads, h)
			conn.Handle(h.id, func(e *wayland.Event) { s.onHead(h, e) })
		case managerDone:
			s.serial, done = e.Uint(), true
		}
	})
	for !done {
		if err := conn.Roundtrip(); err != nil {
			conn.Close()
			return nil, err
		}
	}
	s.hyprModes()
	return s, nil
}

func (s *outputs) onHead(h *head, e *wayland.Event) {
	switch e.Opcode {
	case headName:
		h.name = e.String()
	case headDescription:
		h.description = e.String()
	case headMode:
		m := &outputMode{id: e.Uint()}
		h.modes = append(h.modes, m)
		s.conn.Handle(m.id, func(e *wayland.Event) {
			switch e.Opcode {
			case modeSize:
				m.width, m.height = int(e.Int()), int(e.Int())
			case modeRefresh:
				m.refresh = e.Int()
			case modeFinished:
				h.modes = slices.DeleteFunc(h.modes, func(o *outputMode) bool { return o == m })
			}
		})
	case headEnabled:
		h.enabled = e.Int() != 0
	case headCurrentMode:
		id := e.Uint()
		for _, m := range h.modes {
			if m.id == id {
				h.current = m
			}
		}
	case headPosition:
		h.x, h.y = int(e.Int()), int(e.Int())
	case headTransform:
		h.transform = e.Int()
	case headScale:
		h.scale = e.Fixed()
	case headFinished:
		s.heads = slices.DeleteFunc(s.heads, func(o *head) bool { return o == h })
	}
}

// primary returns the enabled output the server shows and follows.
func (s *outputs) primary() *head {
	var enabled []*head
	var list []wayland.Output
	for _, h := range s.heads {
		if h.enabled && h.current != nil {
			enabled = append(enabled, h)
			list = append(list, wayland.Output{Name: h.name, X: h.x, Y: h.y})
		}
	}
	if i := wayland.Primary(list); i >= 0 {
		return enabled[i]
	}
	return nil
}

func (wlrDisplays) Modes() (map[string]Mode, error) {
	s, err := open()
	if err != nil {
		return nil, err
	}
	defer s.conn.Close()
	modes := map[string]Mode{}
	for _, h := range s.heads {
		if h.enabled && h.current != nil {
			modes[h.name] = h.mode()
		}
	}
	return modes, nil
}

// List returns the enabled outputs, the primary one first, with their
// bounds in the layout's logical pixels.
func List() ([]Info, error) {
	s, err := open()
	if err != nil {
		return nil, err
	}
	defer s.conn.Close()
	primary := s.primary()
	var list []Info
	for _, h := range s.heads {
		if !h.enabled || h.current == nil {
			continue
		}
		w, hgt := h.mode().Size()
		scale := h.scale
		if scale <= 0 {
			scale = 1
		}
		d := Info{
			ID: h.name, Name: displayName(h), Primary: h == primary,
			Bounds: Rect{float64(h.x), float64(h.y), float64(w) / scale, float64(hgt) / scale},
			Width:  w, Height: hgt, Scale: scale,
		}
		if d.Primary {
			list = append([]Info{d}, list...)
		} else {
			list = append(list, d)
		}
	}
	return list, nil
}

// displayName is the output's make and model from its description, which
// ends with its connector in parentheses, or its connector.
func displayName(h *head) string {
	name := strings.TrimSpace(strings.TrimSuffix(h.description, "("+h.name+")"))
	if name == "" {
		return h.name
	}
	return name
}

// output returns the enabled output name, the primary one for "".
func (s *outputs) output(name string) *head {
	if name == "" {
		return s.primary()
	}
	for _, h := range s.heads {
		if h.enabled && h.current != nil && h.name == name {
			return h
		}
	}
	return nil
}

// Follow sets output name's mode, scale and orientation, the primary output's
// for "".
func (wlrDisplays) Follow(name string, own map[string]Mode, width, height int, scale float64) error {
	return orUnturned(func(turn bool) (turned bool, err error) {
		err = retry(func(s *outputs) error {
			h := s.output(name)
			if h == nil {
				return fmt.Errorf("display: no output %q is enabled", name)
			}
			transform := ownTransform(own, h.name, int(h.transform))
			mode, ref := wlrFollow(h, transform, turn, width, height, scale)
			if ref == nil {
				return nil
			}
			turned = mode.Transform != transform
			return s.apply(h, ref, mode)
		})
		return turned, err
	})
}

// wlrFollow returns the mode h follows the view with, or no outputMode to
// stay as it is. A mode of exactly the view's pixels, which Fits promises in
// place of a virtual display, comes first, then the closest logical size. The
// output may turn from its transform own where turn is set.
func wlrFollow(h *head, own int, turn bool, width, height int, scale float64) (Mode, *outputMode) {
	current := h.mode()
	modes, refs := candidates(h.modes, h.scale, scale)
	modes, refs = oriented(modes, refs, own, turn)
	i := Closest(modes, current, own, width, height, scale)
	if i < 0 {
		return Mode{}, nil
	}
	if w, hgt := modes[i].Size(); w != width || hgt != height {
		scales := followScales(h.scale, scale)
		modes, refs = candidates(h.modes, scales[0], scales[1:]...)
		modes, refs = oriented(modes, refs, own, turn)
		i = ClosestLogical(modes, current, own, width, height, scale)
	}
	if i < 0 || modes[i] == current {
		return Mode{}, nil
	}
	return modes[i], refs[i]
}

// candidates returns each of an output's modes at the first of scales, and
// at each other one that divides the mode into whole logical pixels, which
// Hyprland requires.
func candidates(list []*outputMode, first float64, others ...float64) ([]Mode, []*outputMode) {
	var modes []Mode
	var refs []*outputMode
	add := func(m *outputMode, s float64) {
		mode := m.mode(s)
		if !slices.Contains(modes, mode) {
			modes = append(modes, mode)
			refs = append(refs, m)
		}
	}
	for _, m := range list {
		add(m, first)
		for _, s := range others {
			if s > 0 && whole(m.width, s) && whole(m.height, s) {
				add(m, s)
			}
		}
	}
	return modes, refs
}

func (wlrDisplays) Set(name string, mode Mode) error {
	return retry(func(s *outputs) error {
		for _, h := range s.heads {
			if h.name != name {
				continue
			}
			var ref *outputMode
			for _, m := range h.modes {
				if m.width == mode.Width && m.height == mode.Height && math.Abs(float64(m.refresh)/1000-mode.Refresh) < 1e-3 {
					ref = m
					break
				}
			}
			return s.apply(h, ref, mode)
		}
		return fmt.Errorf("display: no output %s", name)
	})
}

// errCancelled reports a configuration the compositor's own change made
// stale.
var errCancelled = errors.New("display: the compositor cancelled the configuration")

// retry runs f on the outputs as listed now, again when a change of the
// compositor's cancels it.
func retry(f func(*outputs) error) error {
	var err error
	for range 3 {
		var s *outputs
		if s, err = open(); err != nil {
			return err
		}
		err = f(s)
		s.conn.Close()
		if !errors.Is(err, errCancelled) {
			return err
		}
	}
	return err
}

// boxes returns the enabled outputs and their places in the layout.
func (s *outputs) boxes() (heads []*head, boxes []image.Rectangle) {
	for _, h := range s.heads {
		if h.enabled && h.current != nil {
			at := image.Pt(h.x, h.y)
			heads, boxes = append(heads, h), append(boxes, image.Rectangle{Min: at, Max: at.Add(wlrSize(h.mode()))})
		}
	}
	return heads, boxes
}

// wlrSize returns the size of the desktop a mode shows in logical pixels.
func wlrSize(m Mode) image.Point {
	w, h := m.Size()
	return image.Pt(int(float64(w)/orOne(m.Scale)), int(float64(h)/orOne(m.Scale)))
}

// arranges reports whether outputs beside one that changes are the server's to
// move. Hyprland's are its own, which places them by its configuration.
func arranges() bool {
	_, err := hyprSocket()
	return err != nil
}

func (wlrDisplays) Places() (map[string]image.Point, error) {
	if !arranges() {
		return nil, nil
	}
	s, err := open()
	if err != nil {
		return nil, err
	}
	defer s.conn.Close()
	heads, boxes := s.boxes()
	places := map[string]image.Point{}
	for i, h := range heads {
		places[h.name] = boxes[i].Min
	}
	return places, nil
}

func (wlrDisplays) Arrange(places map[string]image.Point) error {
	return retry(func(s *outputs) error {
		heads, old := s.boxes()
		ids := make([]string, len(heads))
		for i, h := range heads {
			ids[i] = h.name
		}
		boxes, moved := moveTo(old, ids, places)
		if !moved {
			return nil
		}
		return s.configure(nil, nil, Mode{}, moves(heads, old, boxes))
	})
}

// moves returns the new places of the heads that boxes moves from old.
func moves(heads []*head, old, boxes []image.Rectangle) map[*head]image.Point {
	to := map[*head]image.Point{}
	for i, h := range heads {
		if boxes[i].Min != old[i].Min {
			to[h] = boxes[i].Min
		}
	}
	return to
}

// apply sets target's mode to ref, or to a custom one of mode's size and
// refresh without ref, and its scale and orientation to mode's, moving the
// other outputs as its size needs.
func (s *outputs) apply(target *head, ref *outputMode, mode Mode) error {
	var to map[*head]image.Point
	if heads, old := s.boxes(); arranges() && slices.Contains(heads, target) {
		if mode.Scale <= 0 {
			mode.Scale = target.scale
		}
		to = moves(heads, old, rearrange(old, slices.Index(heads, target), wlrSize(mode)))
	}
	if err := s.configure(target, ref, mode, to); err != nil {
		return fmt.Errorf("display: setting %s to %dx%d@%g turned by %d: %w", target.name, mode.Width, mode.Height, mode.Scale, mode.Transform, err)
	}
	return nil
}

// configure applies target's mode, unless it is nil, and the places to moves
// outputs to, keeping all else as it is.
func (s *outputs) configure(target *head, ref *outputMode, mode Mode, to map[*head]image.Point) error {
	result := -1
	config := s.conn.NewObject(func(e *wayland.Event) { result = int(e.Opcode) })
	s.conn.Request(s.manager, managerCreateConfiguration, config, s.serial)
	for _, h := range s.heads {
		if h != target && !h.enabled {
			s.conn.Request(config, configDisableHead, h.id)
			continue
		}
		ch := s.conn.NewObject(nil)
		s.conn.Request(config, configEnableHead, ch, h.id)
		if p, ok := to[h]; ok {
			s.conn.Request(ch, configHeadSetPosition, int32(p.X), int32(p.Y))
		}
		if h != target {
			continue
		}
		if ref != nil {
			s.conn.Request(ch, configHeadSetMode, ref.id)
		} else {
			s.conn.Request(ch, configHeadSetCustomMode, int32(mode.Width), int32(mode.Height), int32(math.Round(mode.Refresh*1000)))
		}
		if mode.Scale > 0 {
			s.conn.Request(ch, configHeadSetScale, wayland.Fixed(mode.Scale))
		}
		if int32(mode.Transform) != h.transform {
			s.conn.Request(ch, configHeadSetTransform, int32(mode.Transform))
		}
	}
	s.conn.Request(config, configApply)
	stop := s.nudge()
	for result < 0 {
		if err := s.conn.Dispatch(); err != nil {
			stop()
			return err
		}
	}
	stop()
	s.conn.Request(config, configDestroy)
	switch result {
	case configSucceeded:
		return s.conn.Roundtrip()
	case configCancelled:
		return errCancelled
	}
	return errors.New("display: the compositor refused the configuration")
}

// nudge moves the pointer a pixel and back until stop is called. Hyprland
// applies a configuration, and reports it applied, only as it next draws
// a frame, which a still screen may not for a minute; the pointer's move
// draws one.
func (s *outputs) nudge() (stop func()) {
	g, ok := s.conn.Find("zwlr_virtual_pointer_manager_v1")
	if !ok {
		return func() {}
	}
	manager, _ := s.conn.Bind(g, 1, nil)
	pointer := s.conn.NewObject(nil)
	s.conn.Request(manager, pointerCreate, uint32(0), pointer)
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		start := time.Now()
		for t := time.NewTicker(nudgeEvery); ; {
			select {
			case <-done:
				t.Stop()
				return
			case <-t.C:
			}
			ms := uint32(time.Since(start).Milliseconds())
			for _, d := range []wayland.Fixed{1, -1} {
				s.conn.Request(pointer, pointerMotion, ms, d, wayland.Fixed(0))
				s.conn.Request(pointer, pointerFrame)
			}
		}
	}()
	return func() { close(done); <-finished }
}
