//go:build linux && !android

package host

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo-remote/internal/display"
	"github.com/nsgo-dev/nsgo-remote/internal/wayland"
)

// swayTest runs the tests of a turned output on the Sway that WAYLAND_DISPLAY
// names, which may be a headless one.
const swayTest = "NSGO_REMOTE_SWAY"

// gtkChart is a chart by GTK 3, as its Python bindings show it, that notes its
// presses and wheels in a file as fractions of the window.
type gtkChart struct{ presses string }

const gtkChartScript = `import sys, gi
gi.require_version("Gtk", "3.0")
from gi.repository import Gtk, Gdk, GLib
colors = [tuple(int(v) / 255 for v in c.split(",")) for c in sys.argv[2:6]]
x11 = "X11" in type(Gdk.Display.get_default()).__name__
win = Gtk.Window(type=Gtk.WindowType.POPUP if x11 else Gtk.WindowType.TOPLEVEL)
area = Gtk.Grid(row_homogeneous=True, column_homogeneous=True)
def press(w, e):
    a, all = w.get_allocation(), area.get_allocation()
    with open(sys.argv[1], "a") as f:
        f.write("%f %f\n" % ((a.x + e.x) / all.width, (a.y + e.y) / all.height))
for i, c in enumerate(colors):
    box = Gtk.EventBox(expand=True)
    box.override_background_color(Gtk.StateFlags.NORMAL, Gdk.RGBA(*c, 1))
    box.add_events(Gdk.EventMask.SCROLL_MASK)
    box.connect("button-press-event", press)
    box.connect("scroll-event", press)
    area.attach(box, i & 1, i >> 1, 1, 1)
win.add(area)
if x11:
    screen = Gdk.Screen.get_default()
    def fit(*_):
        win.move(0, 0)
        win.resize(screen.get_width(), screen.get_height())
    screen.connect("size-changed", fit)
    win.set_default_size(screen.get_width(), screen.get_height())
    win.show_all()
    fit()
else:
    win.fullscreen()
    win.show_all()
Gtk.main()
`

func newGTKChart(t *testing.T) *gtkChart {
	t.Helper()
	c := &gtkChart{presses: filepath.Join(t.TempDir(), "presses")}
	args := []string{"-c", gtkChartScript, c.presses}
	for _, col := range chartColors {
		args = append(args, fmt.Sprintf("%d,%d,%d", col.R, col.G, col.B))
	}
	cmd := exec.Command("python3", args...)
	cmd.Stderr = t.Output()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	return c
}

func (c *gtkChart) cover(*testing.T, int, int) {}

func (c *gtkChart) pressed(w, h int) (x, y float64, ok bool) {
	data, err := os.ReadFile(c.presses)
	if err != nil {
		return 0, 0, false
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	n, _ := fmt.Sscan(lines[len(lines)-1], &x, &y)
	return x * float64(w), y * float64(h), n == 2
}

// real starts servers on this desktop's own backends.
func (s *system) real(t *testing.T) func() (*exec.Cmd, net.Conn) {
	return func() (*exec.Cmd, net.Conn) { return childEnv(t, "XDG_STATE_HOME="+s.home, childReal+"=1") }
}

// TestPortalTurns runs with the monitor as it is, then as a user may keep it:
// turned, scaled and flipped.
func TestPortalTurns(t *testing.T) {
	s := portalDesktop(t)
	t.Setenv("WAYLAND_DISPLAY", cmp(os.Getenv("WAYLAND_DISPLAY"), "wayland-0"))
	t.Setenv("GDK_BACKEND", "wayland")
	ch := newGTKChart(t)
	start := s.before
	defer func() {
		s.before = start
		if err := s.modes.Set(s.id, start); err != nil {
			t.Error(err)
		}
	}()
	scaled := display.Mode{Width: 1920, Height: 1080, Scale: 2, Refresh: start.Refresh, Transform: 1}
	flipped := start
	flipped.Transform = 6
	for _, own := range []display.Mode{start, scaled, flipped} {
		t.Run(fmt.Sprintf("%dx%d by %d", own.Width, own.Height, own.Transform), func(t *testing.T) {
			if err := s.modes.Set(s.id, own); err != nil {
				t.Skipf("the monitor cannot take %+v: %v", own, err)
			}
			s.before = s.mode(t)
			testTurns(t, s, ch, s.real(t))
		})
	}
}

// TestX11Turns runs once for each way the output may be kept turned.
func TestX11Turns(t *testing.T) {
	s := x11Display(t)
	t.Setenv("GDK_BACKEND", "x11")
	ch := newGTKChart(t)
	start := s.before
	quarter := start
	quarter.Transform ^= 1
	if err := s.modes.Set(s.id, quarter); err != nil {
		t.Skipf("the output cannot turn: %v", err)
	}
	for own := range 8 {
		t.Run(fmt.Sprint(own), func(t *testing.T) {
			s.before = start
			s.before.Transform = own
			if err := s.modes.Set(s.id, s.before); err != nil {
				t.Skipf("the output cannot take the orientation: %v", err)
			}
			s.home = t.TempDir()
			s.journal = filepath.Join(s.home, "nsgo-remote", "display-journal.json")
			testTurns(t, &s.system, ch, s.real(t))
		})
	}
	s.before = start
	if err := s.modes.Set(s.id, start); err != nil {
		t.Error(err)
	}
}

// TestSwayTurns runs once with the output as it is and once for each way it
// may be kept turned.
func TestSwayTurns(t *testing.T) {
	if os.Getenv(swayTest) == "" {
		t.Skipf("set %s=1 to click and turn the output of this Sway session", swayTest)
	}
	t.Setenv("GDK_BACKEND", "wayland")
	modes, err := display.New()
	if err != nil {
		t.Fatal(err)
	}
	all, err := modes.Modes()
	if err != nil || len(all) != 1 {
		t.Fatalf("outputs %v, %v, want one", all, err)
	}
	// A headless Sway has no keyboard, without which its seat has no keymap.
	conn, err := wayland.Connect()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	seat, _ := conn.Find("wl_seat")
	keyboards, ok := conn.Find("zwp_virtual_keyboard_manager_v1")
	if !ok {
		t.Fatal("the compositor offers no virtual keyboards")
	}
	seatID, _ := conn.Bind(seat, 1, nil)
	manager, _ := conn.Bind(keyboards, 1, nil)
	conn.Request(manager, 0, seatID, conn.NewObject(nil)) // create_virtual_keyboard
	if err := conn.Roundtrip(); err != nil {
		t.Fatal(err)
	}
	ch := newGTKChart(t)
	for id, m := range all {
		t.Cleanup(func() { modes.Set(id, m) })
		for own := range 8 {
			t.Run(fmt.Sprint(own), func(t *testing.T) {
				before := m
				before.Transform = own
				if err := modes.Set(id, before); err != nil {
					t.Fatal(err)
				}
				s := &system{modes: modes, id: id, before: before, home: t.TempDir()}
				s.journal = filepath.Join(s.home, "nsgo-remote", "display-journal.json")
				testTurns(t, s, ch, s.real(t))
			})
		}
	}
}
