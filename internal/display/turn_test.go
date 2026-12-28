package display

import (
	"image"
	"slices"
	"testing"
)

func TestQuarter(t *testing.T) {
	for own, want := range map[int]int{0: 1, 1: 0, 2: 3, 3: 0, 4: 5, 5: 4, 6: 7, 7: 4} {
		if got := quarter(own); got != want {
			t.Errorf("a quarter turn from %d is %d, want %d", own, got, want)
		}
	}
}

// follows returns the mode of list, at the scales of a display that stays at
// 1, that a view follows with.
func follows(list []Mode, current Mode, own, width, height int) Mode {
	modes, _ := oriented(list, list, own, true)
	return modes[ClosestAt(modes, current, own, width, height, 1, 1)]
}

func TestTurns(t *testing.T) {
	var many []Mode
	for _, m := range qemuModes {
		many = append(many, Mode{Width: m.width, Height: m.height, Scale: 1, Refresh: m.refresh})
	}
	for name, list := range map[string][]Mode{
		"many modes": many,
		"16:9":       {{Width: 1920, Height: 1080}},
		"16:10":      {{Width: 1280, Height: 800}},
		"5:4":        {{Width: 1280, Height: 1024}},
	} {
		// own 0 is a display as its panel lies, 1 one kept on its side, and 6
		// a flipped one.
		for _, own := range []int{0, 1, 6} {
			current := list[0]
			current.Transform = own
			turned := func(long, short int) bool {
				w, h := long, short // a view shaped as the display's own
				if sideways(own) {
					w, h = h, w
				}
				current = follows(list, current, own, w, h)
				return current.Transform != own
			}
			for _, view := range []struct {
				long, short int
				want        bool
			}{
				{1280, 800, false},
				{900, 900, false},
				{820, 900, false}, // not clearly of the other shape
				{511, 910, true},
				{790, 940, true},
				{900, 900, false},
				{768, 1024, true}, // a tablet
				{1024, 768, false},
			} {
				if got := turned(view.long, view.short); got != view.want {
					t.Errorf("%s at %d: a view of %dx%d leaves it turned %v, want %v", name, own, view.long, view.short, got, view.want)
				}
			}
		}
	}
	// A window made slowly taller, then wider again, turns the display once
	// each way, at shapes well apart.
	for name, list := range map[string][]Mode{"many modes": many, "16:9": {{Width: 1920, Height: 1080}}} {
		current := list[0]
		var at []int
		turn := func(h int) {
			was := current.Transform
			if current = follows(list, current, 0, 800, h); current.Transform != was {
				at = append(at, h)
			}
		}
		for h := 500; h <= 1600; h += 4 {
			turn(h)
		}
		for h := 1600; h >= 500; h -= 4 {
			turn(h)
		}
		t.Logf("%s: a window 800 wide turns the display and back at heights %v", name, at)
		if len(at) != 2 || at[0] < 880 || at[0] > 1040 || at[1] < 820 || at[1] > at[0]-40 {
			t.Errorf("%s: a window 800 wide turns the display at heights %v", name, at)
		}
	}
	// A view the display fits follows as it did without turning.
	for w := 640; w <= 2600; w += 40 {
		h := w * 5 / 8
		if got, want := follows(many, many[1], 0, w, h), many[ClosestAt(many, many[1], 0, w, h, 1, 1)]; got != want {
			t.Errorf("a %dx%d view follows %+v, want %+v", w, h, got, want)
		}
	}
}

func TestFixedTurns(t *testing.T) {
	one := []Mode{{Width: 1920, Height: 1080, Refresh: 60}, {Width: 1920, Height: 1080, Refresh: 50}}
	for _, c := range []struct {
		modes []Mode
		turn  bool
		want  bool
	}{
		{one, false, true},
		{one, true, false},
		{[]Mode{{Width: 1024, Height: 1024}}, true, true},
	} {
		if modes, _ := oriented(c.modes, c.modes, 0, c.turn); sameSize(modes) != c.want {
			t.Errorf("%+v, turning %v, is fixed %v", c.modes, c.turn, !c.want)
		}
	}
}

func TestRearrange(t *testing.T) {
	for _, c := range []struct {
		name  string
		boxes []image.Rectangle
		size  image.Point
		want  []image.Point
	}{
		{"alone", []image.Rectangle{image.Rect(0, 0, 1920, 1080)}, image.Pt(1080, 1920), []image.Point{{}}},
		{"right and below", []image.Rectangle{
			image.Rect(0, 0, 1920, 1080), image.Rect(1920, 0, 3200, 1024), image.Rect(0, 1080, 800, 1680),
		}, image.Pt(1080, 1920), []image.Point{{}, {X: 1080}, {Y: 1920}}},
		{"left", []image.Rectangle{image.Rect(1280, 0, 3200, 1080), image.Rect(0, 0, 1280, 1024)},
			image.Pt(1080, 1920), []image.Point{{X: 1280}, {}}},
		// The lower two would overlap.
		{"a square", []image.Rectangle{
			image.Rect(0, 0, 1920, 1080), image.Rect(1920, 0, 3840, 1080), image.Rect(0, 1080, 1920, 2160), image.Rect(1920, 1080, 3840, 2160),
		}, image.Pt(1080, 1920), []image.Point{{}, {X: 3000}, {X: 1080}, {X: 4920}}},
		// The left one touches only the part that goes.
		{"apart", []image.Rectangle{image.Rect(1280, 0, 2280, 2000), image.Rect(0, 1500, 1280, 2500)},
			image.Pt(2000, 1000), []image.Point{{X: 1280}, {}}},
		{"mirrored", []image.Rectangle{image.Rect(0, 0, 1920, 1080), image.Rect(0, 0, 1280, 720)},
			image.Pt(1080, 1920), []image.Point{{}, {}}},
	} {
		got := rearrange(c.boxes, 0, c.size)
		for i, p := range c.want {
			if got[i].Min != p {
				t.Errorf("%s: display %d is at %v, want %v", c.name, i, got[i].Min, p)
			}
		}
		if got[0].Size() != c.size || sound(c.boxes) && !sound(got) {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestMoveTo(t *testing.T) {
	boxes := []image.Rectangle{image.Rect(0, 0, 100, 50), image.Rect(100, 0, 200, 50)}
	ids := []string{"a", "b"}
	for _, c := range []struct {
		places map[string]image.Point
		moved  bool
	}{
		{map[string]image.Point{"a": {}, "b": {X: 100}}, false},
		{map[string]image.Point{"a": {X: 100}, "b": {}}, true},
		{map[string]image.Point{"a": {}, "b": {X: 50}}, false}, // overlapping
		{map[string]image.Point{"a": {}, "c": {X: 50}}, false}, // unplugged
	} {
		got, moved := moveTo(boxes, ids, c.places)
		if moved != c.moved || !moved && !slices.Equal(got, boxes) || moved && got[0].Min != c.places["a"] {
			t.Errorf("moving to %v: %v, %v", c.places, got, moved)
		}
	}
}
