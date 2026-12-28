//go:build (linux && !android) || windows

package host

import (
	"fmt"
	"image"
	"image/color"
	"net"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-remote/client"
	"github.com/nsgo-dev/nsgo-remote/internal/display"
)

// chart covers the display shown with a quarter of its own color at each
// corner, and tells where the pointer is.
type chart interface {
	// cover covers a desktop of w × h physical pixels.
	cover(t *testing.T, w, h int)
	// pressed returns where the last press or wheel landed in those pixels, the
	// nearest it can tell, or false before the first.
	pressed(w, h int) (x, y float64, ok bool)
}

// chartColors are the quarters' colors: top left, top right, bottom left and
// bottom right.
var chartColors = [4]color.RGBA{{200, 40, 40, 255}, {40, 180, 60, 255}, {40, 60, 200, 255}, {210, 200, 60, 255}}

// turnView is a phone held upright at 511 × 910.
var turnView = display.Mode{Width: 1022, Height: 1820, Scale: 2}

// chartPresenter keeps the colors of the last picture's corners.
type chartPresenter struct {
	streamPresenter
	cmu     sync.Mutex
	size    image.Point
	corners [4]color.RGBA
}

func (p *chartPresenter) Picture(img image.Image) {
	p.streamPresenter.Picture(img)
	b := img.Bounds()
	p.cmu.Lock()
	defer p.cmu.Unlock()
	p.size = b.Size()
	for i := range p.corners {
		x, y := b.Min.X+24, b.Min.Y+24
		if i&1 != 0 {
			x = b.Max.X - 24
		}
		if i&2 != 0 {
			y = b.Max.Y - 24
		}
		p.corners[i] = color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)
	}
}

// turnSession is a client of a server on the display under test.
type turnSession struct {
	s  *system
	c  *client.Session
	p  *chartPresenter
	ch chart
}

func eventually(t *testing.T, what string, ok func() (bool, any)) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		done, got := ok()
		if done {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s; it was last %v", what, got)
		}
	}
}

// check waits for the display to be turned by transform, then for its picture
// to be upright and presses to land where the picture shows them.
func (s *turnSession) check(t *testing.T, transform int) {
	t.Helper()
	// A display already turned so may still be about to take another mode.
	var last display.Mode
	var since time.Time
	eventually(t, fmt.Sprintf("the display turned by %d", transform), func() (bool, any) {
		if m := s.s.mode(t); m != last {
			last, since = m, time.Now()
		}
		return last.Transform == transform && time.Since(since) > time.Second, last
	})
	w, h := last.Size()
	s.picture(t, w, h)
	// Never along the top: GNOME Shell leaves its top bar's barrier at the
	// edge of the mode before, for as long as a window is full screen.
	for _, at := range []image.Point{{8, 8}, {w - 9, h - 9}, {w - 9, 8}, {8, h - 9}, {w / 3, h / 4}} {
		eventually(t, fmt.Sprintf("the cursor at %v", at), func() (bool, any) {
			// Again each time, as the server may take a moment to see that the
			// display changed.
			s.c.Pointer(at.X, at.Y, 0)
			s.p.mu.Lock()
			defer s.p.mu.Unlock()
			got := image.Pt(s.p.posX, s.p.posY)
			return abs(got.X-at.X) <= 1 && abs(got.Y-at.Y) <= 1 && s.p.posVis, got
		})
		eventually(t, fmt.Sprintf("a press at %v", at), func() (bool, any) {
			// Again each time, as the chart may still be laying itself out.
			s.c.Pointer(at.X, at.Y, client.ButtonLeft)
			s.c.Pointer(at.X, at.Y, 0)
			time.Sleep(50 * time.Millisecond)
			x, y, ok := s.ch.pressed(w, h)
			// The desktop may count in logical pixels, a few physical ones each.
			return ok && abs(int(x)-at.X) <= 3 && abs(int(y)-at.Y) <= 3, fmt.Sprintf("%.1f,%.1f", x, y)
		})
	}
	at := image.Pt(w*3/4, h/3)
	s.c.Pointer(at.X, at.Y, 0)
	eventually(t, fmt.Sprintf("a wheel turned at %v", at), func() (bool, any) {
		s.c.Wheel(0, 120)
		x, y, ok := s.ch.pressed(w, h)
		return ok && abs(int(x)-at.X) <= 3 && abs(int(y)-at.Y) <= 3, fmt.Sprintf("%.1f,%.1f", x, y)
	})
	// And again, as a session's first picture may be captured another way.
	s.picture(t, w, h)
	t.Logf("the display is %+v, its picture %dx%d and upright, and presses and the wheel land", s.s.mode(t), w, h)
}

// picture draws the chart on the w × h desktop and waits for its picture to be
// upright and to stay so.
func (s *turnSession) picture(t *testing.T, w, h int) {
	t.Helper()
	var since time.Time
	s.ch.cover(t, w, h)
	eventually(t, fmt.Sprintf("an upright picture of %dx%d", w, h), func() (bool, any) {
		s.p.cmu.Lock()
		defer s.p.cmu.Unlock()
		ok := s.p.size == image.Pt(w&^1, h&^1)
		for i, c := range s.p.corners {
			want := chartColors[i]
			d := func(a, b uint8) int { return max(int(a)-int(b), int(b)-int(a)) }
			ok = ok && d(c.R, want.R) <= 24 && d(c.G, want.G) <= 24 && d(c.B, want.B) <= 24
		}
		if !ok {
			since = time.Time{}
		} else if since.IsZero() {
			since = time.Now()
		}
		return ok && time.Since(since) > 300*time.Millisecond, fmt.Sprintf("%v %v", s.p.size, s.p.corners)
	})
}

func abs(v int) int { return max(v, -v) }

// testTurns follows an upright view, a wide one and an upright one again on a
// real display, checking the picture and the pointer on each, and has the
// session's end, then a new server after a killed one, restore the display.
func testTurns(t *testing.T, s *system, ch chart, serve func() (*exec.Cmd, net.Conn)) {
	own := s.before.Transform
	turned := own + 1
	if own%2 != 0 {
		turned = own &^ 3
	}
	upright, wide := turned, own
	w, h := s.before.Size()
	if w < h {
		upright, wide = own, turned
		w, h = h, w
	}
	wideView := display.Mode{Width: w, Height: h, Scale: max(s.before.Scale, 1)}
	open := func() (*exec.Cmd, *turnSession) {
		cmd, stream := serve()
		p := &chartPresenter{}
		c, err := client.Connect(stream, client.Config{
			Decoders: realDecoders{}, Presenter: p, Width: turnView.Width, Height: turnView.Height, Scale: turnView.Scale,
		})
		if err != nil {
			t.Fatal(err)
		}
		return cmd, &turnSession{s: s, c: c, p: p, ch: ch}
	}
	restored := func() {
		t.Helper()
		eventually(t, "the display to be restored", func() (bool, any) {
			m := s.mode(t)
			return m == s.before && !exists(s.journal), m
		})
	}

	cmd, sess := open()
	sess.check(t, upright)
	if !exists(s.journal) {
		t.Fatal("the display turned without a journal")
	}
	sess.c.Resize(wideView.Width, wideView.Height, wideView.Scale)
	sess.check(t, wide)
	sess.c.Resize(turnView.Width, turnView.Height, turnView.Scale)
	sess.check(t, upright)
	sess.c.Close()
	if err := cmd.Wait(); err != nil {
		t.Errorf("serve: %v", err)
	}
	restored()

	cmd, sess = open()
	sess.check(t, upright)
	cmd.Process.Kill()
	cmd.Wait()
	if m := s.mode(t); m.Transform != upright || !exists(s.journal) {
		t.Fatalf("the killed server left %+v, journal %v", m, exists(s.journal))
	}
	_, stream := serve()
	restored()
	stream.Close()
}
