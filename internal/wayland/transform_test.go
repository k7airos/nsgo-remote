//go:build linux

package wayland

import "testing"

// wlrPoint is wlroots' apply_output_transform: where a point of the panel lies
// on the desktop, both in units of their sides.
func wlrPoint(transform int32, x, y float64) (float64, float64) {
	switch transform {
	case 1:
		return 1 - y, x
	case 2:
		return 1 - x, 1 - y
	case 3:
		return y, 1 - x
	case 4:
		return 1 - x, y
	case 5:
		return y, x
	case 6:
		return x, 1 - y
	case 7:
		return 1 - y, 1 - x
	}
	return x, y
}

func TestUpright(t *testing.T) {
	const w, h, stride = 70, 40, 70*4 + 12
	b := &Buffer{Width: w, Height: h, Stride: stride, Data: make([]byte, stride*h)}
	for y := range h {
		for x := range w {
			b.Data[y*stride+x*4], b.Data[y*stride+x*4+1] = byte(x), byte(y)
		}
	}
	for transform := range int32(8) {
		out, uw, uh := b.Upright(nil, transform)
		if wantW := []int{w, h}[transform%2]; uw != wantW || uw*uh != w*h || len(out) != w*h*4 {
			t.Fatalf("transform %d: %dx%d", transform, uw, uh)
		}
		for y := range h {
			for x := range w {
				fx, fy := wlrPoint(transform, (float64(x)+0.5)/w, (float64(y)+0.5)/h)
				o := (int(fy*float64(uh))*uw + int(fx*float64(uw))) * 4
				if int(out[o]) != x || int(out[o+1]) != y {
					t.Fatalf("transform %d: %d,%d of the panel is not where wlroots shows it", transform, x, y)
				}
			}
		}
	}
}
