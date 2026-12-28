//go:build unix

package display

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"math"
	"math/bits"
	"os/exec"
	"slices"
	"strconv"
)

// kscreenDisplays sets KDE's outputs through kscreen-doctor, KScreen's
// command line, since KWin keeps its output management protocol to its own
// programs. Outputs are named by connector, as HDMI-A-1; their scale stays,
// as KDE's portal takes pointer positions in logical units.
type kscreenDisplays struct {
	run func(args ...string) ([]byte, error)
}

// NewKScreen returns the backend of KDE's outputs.
func NewKScreen() (Backend, error) {
	k := kscreenDisplays{run: func(args ...string) ([]byte, error) {
		cmd := exec.Command("kscreen-doctor", args...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil && stderr.Len() > 0 {
			err = fmt.Errorf("%w: %s", err, bytes.TrimSpace(stderr.Bytes()))
		}
		return out, err
	}}
	if _, err := k.outputs(); err != nil {
		return nil, err
	}
	return k, nil
}

type kscreenOutput struct {
	Name          string        `json:"name"`
	Enabled       bool          `json:"enabled"`
	Connected     bool          `json:"connected"`
	Primary       bool          `json:"primary"`
	Priority      int           `json:"priority"`
	Scale         float64       `json:"scale"`
	Rotation      int           `json:"rotation"`
	CurrentModeID string        `json:"currentModeId"`
	Modes         []kscreenMode `json:"modes"`
	Pos           struct {
		X, Y int
	} `json:"pos"`
}

type kscreenMode struct {
	ID          string  `json:"id"`
	RefreshRate float64 `json:"refreshRate"`
	Size        struct {
		Width, Height int
	} `json:"size"`
}

func (m kscreenMode) mode(scale float64) Mode {
	return Mode{Width: m.Size.Width, Height: m.Size.Height, Scale: scale, Refresh: m.RefreshRate}
}

// kscreenRotations are kscreen-doctor's names of KScreen's rotations, each the
// bit of its index, which is Mode's Transform.
var kscreenRotations = []string{"none", "left", "inverted", "right", "flipped", "flipped90", "flipped180", "flipped270"}

func (o *kscreenOutput) transform() int {
	if o.Rotation <= 0 {
		return 0
	}
	return bits.TrailingZeros(uint(o.Rotation))
}

// currentMode returns the output's mode with its scale and orientation.
func (o *kscreenOutput) currentMode() Mode {
	m := o.current().mode(o.Scale)
	m.Transform = o.transform()
	return m
}

// size returns the size of the output's desktop in the layout's logical units
// at mode m.
func (o *kscreenOutput) size(m Mode) image.Point {
	w, h := m.Size()
	return image.Pt(int(math.Round(float64(w)/orOne(m.Scale))), int(math.Round(float64(h)/orOne(m.Scale))))
}

func (o *kscreenOutput) current() *kscreenMode {
	for i := range o.Modes {
		if o.Modes[i].ID == o.CurrentModeID {
			return &o.Modes[i]
		}
	}
	return nil
}

// outputs returns the enabled outputs with a current mode.
func (k kscreenDisplays) outputs() ([]*kscreenOutput, error) {
	out, err := k.run("--json")
	if err != nil {
		return nil, fmt.Errorf("display: running kscreen-doctor: %w", err)
	}
	// kscreen-doctor may log before its JSON.
	if i := bytes.IndexByte(out, '{'); i > 0 {
		out = out[i:]
	}
	var cfg struct {
		Outputs []*kscreenOutput `json:"outputs"`
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		return nil, fmt.Errorf("display: reading kscreen-doctor's outputs: %w", err)
	}
	var list []*kscreenOutput
	for _, o := range cfg.Outputs {
		if o.Enabled && o.Connected && o.current() != nil {
			list = append(list, o)
		}
	}
	return list, nil
}

func (k kscreenDisplays) Modes() (map[string]Mode, error) {
	list, err := k.outputs()
	if err != nil {
		return nil, err
	}
	modes := map[string]Mode{}
	for _, o := range list {
		modes[o.Name] = o.currentMode()
	}
	return modes, nil
}

// primary returns the output first in KDE's priority, else the one at the
// layout's origin, else the first.
func primary(list []*kscreenOutput) *kscreenOutput {
	var pick *kscreenOutput
	for _, o := range list {
		switch {
		case o.Primary || o.Priority == 1:
			return o
		case pick == nil || o.Pos.X == 0 && o.Pos.Y == 0 && (pick.Pos.X != 0 || pick.Pos.Y != 0):
			pick = o
		}
	}
	return pick
}

// Follow sets output name's mode and orientation, the primary output's for "",
// at its own scale.
func (k kscreenDisplays) Follow(name string, own map[string]Mode, width, height int, scale float64) error {
	return orUnturned(func(turn bool) (bool, error) {
		list, err := k.outputs()
		if err != nil {
			return false, err
		}
		o, err := pickOutput(list, name)
		if err != nil {
			return false, err
		}
		current := o.currentMode()
		transform := ownTransform(own, o.Name, current.Transform)
		modes, ids := o.modes()
		modes, ids = oriented(modes, ids, transform, turn)
		i := ClosestAt(modes, current, transform, width, height, scale, o.Scale)
		if i < 0 || modes[i] == current {
			return false, nil
		}
		return modes[i].Transform != transform, k.set(list, o, ids[i], modes[i])
	})
}

func (k kscreenDisplays) Fixed(name string) bool {
	list, err := k.outputs()
	if err != nil {
		return false
	}
	o, err := pickOutput(list, name)
	if err != nil {
		return false
	}
	modes, ids := o.modes()
	modes, _ = oriented(modes, ids, o.transform(), true)
	return sameSize(modes)
}

// pickOutput returns output name of list, the primary one for "".
func pickOutput(list []*kscreenOutput, name string) (*kscreenOutput, error) {
	o := primary(list)
	if name != "" {
		o = nil
		for _, c := range list {
			if c.Name == name {
				o = c
			}
		}
	}
	if o == nil {
		return nil, fmt.Errorf("display: no output %q is enabled", name)
	}
	return o, nil
}

// modes returns the output's modes at its scale, and their IDs.
func (o *kscreenOutput) modes() (modes []Mode, ids []string) {
	for _, m := range o.Modes {
		modes = append(modes, m.mode(o.Scale))
		ids = append(ids, m.ID)
	}
	return modes, ids
}

func (k kscreenDisplays) Set(name string, mode Mode) error {
	list, err := k.outputs()
	if err != nil {
		return err
	}
	for _, o := range list {
		if o.Name != name {
			continue
		}
		var ref *kscreenMode
		for i := range o.Modes {
			m := &o.Modes[i]
			if m.Size.Width == mode.Width && m.Size.Height == mode.Height &&
				(ref == nil || math.Abs(m.RefreshRate-mode.Refresh) < math.Abs(ref.RefreshRate-mode.Refresh)) {
				ref = m
			}
		}
		if ref == nil {
			return fmt.Errorf("display: %s has no mode %dx%d", name, mode.Width, mode.Height)
		}
		if mode.Scale <= 0 {
			mode.Scale = o.Scale
		}
		if ref.ID == o.CurrentModeID && math.Abs(mode.Scale-o.Scale) <= 1e-3 && mode.Transform == o.transform() {
			return nil
		}
		return k.set(list, o, ref.ID, mode)
	}
	return fmt.Errorf("display: no output %s is enabled", name)
}

// set sets o, one of list, to mode id and to mode's scale and orientation
// where they differ, moving the other outputs as its size needs, which KWin
// leaves to its clients.
func (k kscreenDisplays) set(list []*kscreenOutput, o *kscreenOutput, id string, mode Mode) error {
	args := []string{"output." + o.Name + ".mode." + id}
	if mode.Scale > 0 && math.Abs(mode.Scale-o.Scale) > 1e-3 {
		args = append(args, "output."+o.Name+".scale."+strconv.FormatFloat(mode.Scale, 'f', -1, 64))
	}
	if mode.Transform != o.transform() {
		if mode.Transform < 0 || mode.Transform >= len(kscreenRotations) {
			return fmt.Errorf("display: KScreen has no rotation %d", mode.Transform)
		}
		args = append(args, "output."+o.Name+".rotation."+kscreenRotations[mode.Transform])
	}
	old := kscreenBoxes(list)
	args = append(args, kscreenMoves(list, old, rearrange(old, slices.Index(list, o), o.size(mode)))...)
	if _, err := k.run(args...); err != nil {
		return fmt.Errorf("display: setting %s's mode: %w", o.Name, err)
	}
	return nil
}

func kscreenBoxes(list []*kscreenOutput) []image.Rectangle {
	boxes := make([]image.Rectangle, len(list))
	for i, o := range list {
		at := image.Pt(o.Pos.X, o.Pos.Y)
		boxes[i] = image.Rectangle{Min: at, Max: at.Add(o.size(o.currentMode()))}
	}
	return boxes
}

// kscreenMoves returns the arguments moving list's outputs from old to boxes.
func kscreenMoves(list []*kscreenOutput, old, boxes []image.Rectangle) (args []string) {
	for i, o := range list {
		if p := boxes[i].Min; p != old[i].Min {
			args = append(args, fmt.Sprintf("output.%s.position.%d,%d", o.Name, p.X, p.Y))
		}
	}
	return args
}

func (k kscreenDisplays) Places() (map[string]image.Point, error) {
	list, err := k.outputs()
	if err != nil {
		return nil, err
	}
	places := map[string]image.Point{}
	for _, o := range list {
		places[o.Name] = image.Pt(o.Pos.X, o.Pos.Y)
	}
	return places, nil
}

func (k kscreenDisplays) Arrange(places map[string]image.Point) error {
	list, err := k.outputs()
	if err != nil {
		return err
	}
	ids := make([]string, len(list))
	for i, o := range list {
		ids[i] = o.Name
	}
	old := kscreenBoxes(list)
	boxes, moved := moveTo(old, ids, places)
	if !moved {
		return nil
	}
	if _, err := k.run(kscreenMoves(list, old, boxes)...); err != nil {
		return fmt.Errorf("display: moving the outputs: %w", err)
	}
	return nil
}

// Scale returns the primary output's scale, which KDE's portal divides
// pointer positions by.
func (k kscreenDisplays) Scale() (float64, error) {
	list, err := k.outputs()
	if err != nil {
		return 0, err
	}
	if o := primary(list); o != nil && o.Scale > 0 {
		return o.Scale, nil
	}
	return 1, nil
}
