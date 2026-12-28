//go:build linux && !android

package display

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo-remote/internal/x11"
	"github.com/nsgo-dev/nsgo-remote/internal/x11/x11test"
)

func TestX11FollowAndRestore(t *testing.T) {
	s := x11test.New(t)
	d := xDisplays{connect: s.Connect}
	modes, err := d.Modes()
	if err != nil {
		t.Fatal(err)
	}
	before := Mode{Width: 1920, Height: 1080, Refresh: 60}
	if len(modes) != 1 || modes["DP-1"] != before {
		t.Fatalf("modes %v", modes)
	}
	state := func() (uint32, int, int) {
		s.Lock()
		defer s.Unlock()
		return s.Outputs[0].Mode, s.Width, s.Height
	}
	path := filepath.Join(t.TempDir(), "journal.json")
	j := NewJournal(path, d)
	// A smaller mode shrinks the screen.
	if err := j.Follow(1280, 720, 2); err != nil {
		t.Fatal(err)
	}
	if mode, w, h := state(); mode != 0x51 || w != 1280 || h != 720 {
		t.Errorf("after following 1280x720 the output's mode is %#x on a %dx%d screen", mode, w, h)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("no journal: %v", err)
	}
	// A larger one grows it.
	if err := j.Follow(2560, 1440, 1); err != nil {
		t.Fatal(err)
	}
	if mode, w, h := state(); mode != 0x52 || w != 2560 || h != 1440 {
		t.Errorf("after following 2560x1440 the output's mode is %#x on a %dx%d screen", mode, w, h)
	}
	// A view the mode already fits best changes nothing.
	if err := j.Follow(2500, 1400, 1); err != nil {
		t.Fatal(err)
	}
	if err := j.Restore(); err != nil {
		t.Fatal(err)
	}
	if mode, w, h := state(); mode != 0x50 || w != 1920 || h != 1080 {
		t.Errorf("after restoring the output's mode is %#x on a %dx%d screen", mode, w, h)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the journal stayed: %v", err)
	}
	if err := d.Set("HDMI-9", before); err == nil {
		t.Error("an unknown output was set")
	}
	if err := d.Set("DP-1", Mode{Width: 800, Height: 600}); err == nil {
		t.Error("a mode the output lacks was set")
	}
}

// A HiDPI client's view follows by its logical size at the desktop's DPI.
func TestX11FollowsLogicalSize(t *testing.T) {
	s := x11test.New(t)
	d := xDisplays{connect: s.Connect}
	conn, err := s.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, c := range []struct {
		resources string
		want      uint32
	}{
		{"", 0x51}, // 1280x720
		{"*customization:\t-color\nXft.dpi:\t192\n", 0x52}, // 2560x1440
		{"Xft.dpi:\t144\n", 0x50},                          // 1920x1080
	} {
		if err := conn.ChangeProperty(conn.Screen.Root, x11.AtomResourceManager, x11.AtomString, 8, []byte(c.resources), false); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Geometry(conn.Screen.Root); err != nil { // the server took the change
			t.Fatal(err)
		}
		if err := d.Follow("", nil, 2560, 1440, 2); err != nil {
			t.Fatal(err)
		}
		s.Lock()
		mode := s.Outputs[0].Mode
		s.Unlock()
		if mode != c.want {
			t.Errorf("with resources %q a 2560x1440@2 view set mode %#x, want %#x", c.resources, mode, c.want)
		}
	}
}

func TestResourceScale(t *testing.T) {
	for resources, want := range map[string]float64{
		"":                                   1,
		"Xft.dpi: 192":                       2,
		"Xft.antialias:\t1\nXft.dpi:\t120\n": 1.25,
		"Xft.dpi:\t0\n":                      1,
		"Xft.dpi:\t75\n":                     1,
		"Xft.dpi:\tNaN\n":                    1,
		"Xft.dpi:\tlarge\n":                  1,
		"Xft.dpi.other:\t192\n":              1,
	} {
		if got := resourceScale(resources); got != want {
			t.Errorf("resources %q give scale %g, want %g", resources, got, want)
		}
	}
}

// An upright view turns the output, moving the one beside it, and the journal
// restores both.
func TestX11Turns(t *testing.T) {
	for _, own := range []uint16{1, 4, 1 | 16} {
		s := x11test.New(t)
		s.Width = 1920 + 1280
		s.Outputs[0].Rotation = own
		s.Outputs = append(s.Outputs, &x11test.Output{ID: 0x41, Name: "DP-2", Modes: []uint32{0x51}, Crtc: 0x31, X: 1920, Mode: 0x51})
		d := xDisplays{connect: s.Connect}
		path := filepath.Join(t.TempDir(), "journal.json")
		j := NewJournal(path, d)
		check := func(what string, rotation uint16, mode uint32, x, w, h int) {
			t.Helper()
			s.Lock()
			defer s.Unlock()
			o, side := s.Outputs[0], s.Outputs[1]
			if o.Rotation != rotation || o.Mode != mode || side.X != x || side.Mode != 0x51 || s.Width != w || s.Height != h {
				t.Errorf("own %d, %s: rotation %d, mode %#x, the other at %d, on a %dx%d screen", own, what, o.Rotation, o.Mode, side.X, s.Width, s.Height)
			}
		}
		turned := own&^15 | own&15<<1
		for range 2 {
			if err := j.FollowDisplay("DP-1", 1080, 1920, 1); err != nil {
				t.Fatal(err)
			}
			check("upright", turned, 0x50, 1080, 1080+1280, 1920)
			if err := j.FollowDisplay("DP-1", 1280, 720, 1); err != nil {
				t.Fatal(err)
			}
			check("wide", own, 0x51, 1280, 2560, 720)
		}
		if err := j.FollowDisplay("DP-1", 1440, 2560, 1); err != nil {
			t.Fatal(err)
		}
		check("large", turned, 0x52, 1440, 1440+1280, 2560)
		if err := NewJournal(path, d).Restore(); err != nil {
			t.Fatal(err)
		}
		check("restored", own, 0x50, 1920, 3200, 1080)
	}
}

// A CRTC that takes no rotation keeps its orientation.
func TestX11CannotTurn(t *testing.T) {
	s := x11test.New(t)
	s.Outputs[0].Rotations = 1
	s.Outputs[0].Modes = []uint32{0x50}
	d := xDisplays{connect: s.Connect}
	if !d.Fixed("") {
		t.Error("an output of one mode that cannot turn is not fixed")
	}
	if err := d.Follow("", nil, 1080, 1920, 1); err != nil || s.Outputs[0].Rotation > 1 {
		t.Errorf("following turned it: %v", err)
	}
	s.Outputs[0].Rotations = 0
	if d.Fixed("") {
		t.Error("an output that turns is fixed")
	}
}

func TestXTransform(t *testing.T) {
	for _, r := range []uint16{1, 2, 4, 8, 17, 18, 34, 56} {
		if got := xRotation(xTransform(r)); got != r {
			t.Errorf("rotation %d comes back as %d", r, got)
		}
	}
}
