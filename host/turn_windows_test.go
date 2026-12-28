//go:build windows

package host

import (
	"fmt"
	"net"
	"os/exec"
	"testing"
	"unsafe"
)

// winChart is a chart of four windows the test paints, which let the pointer
// through, so that a press is where the cursor is.
type winChart struct{}

func (winChart) cover(t *testing.T, w, h int) {
	t.Helper()
	for i, c := range chartColors {
		paintRect(t, (i&1)*w/2, (i>>1)*h/2, w/2, h/2, func(int) uint32 {
			return uint32(c.B)<<16 | uint32(c.G)<<8 | uint32(c.R)
		})
	}
}

func (winChart) pressed(int, int) (x, y float64, ok bool) {
	var p point
	r, _, _ := getCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	return float64(p.X), float64(p.Y), r != 0
}

// TestWindowsTurns runs once for each way the display may be kept turned.
func TestWindowsTurns(t *testing.T) {
	s := windowsPC(t)
	start := s.before
	defer func() {
		s.before = start
		if err := s.modes.Set(s.id, start); err != nil {
			t.Error(err)
		}
	}()
	for own := range 4 {
		t.Run(fmt.Sprint(own), func(t *testing.T) {
			kept := start
			kept.Transform = own
			if err := s.modes.Set(s.id, kept); err != nil {
				t.Skipf("the display cannot take the orientation: %v", err)
			}
			s.before = s.mode(t)
			testTurns(t, s, winChart{}, func() (*exec.Cmd, net.Conn) {
				return childEnv(t, "LOCALAPPDATA="+s.home, childReal+"=1")
			})
		})
	}
}
