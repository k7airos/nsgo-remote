package display

import (
	"cmp"
	"image"
	"slices"
)

// rearrange returns the places of displays at boxes once display i has size,
// where it lies: those right of it or below move by as much as it grew or
// shrank, so they stay beside it. Where that leaves some overlapping or apart,
// which desktops refuse or strand windows on, they go side by side in a row.
// Displays that overlapped before, as mirrors do, only move along.
func rearrange(boxes []image.Rectangle, i int, size image.Point) []image.Rectangle {
	out := slices.Clone(boxes)
	old := boxes[i]
	out[i].Max = old.Min.Add(size)
	for j, b := range boxes {
		if j == i {
			continue
		}
		var by image.Point
		if b.Min.X >= old.Max.X {
			by.X = out[i].Max.X - old.Max.X
		}
		if b.Min.Y >= old.Max.Y {
			by.Y = out[i].Max.Y - old.Max.Y
		}
		out[j] = b.Add(by)
	}
	if !sound(boxes) || sound(out) {
		return out
	}
	var origin image.Point
	order := make([]int, len(boxes))
	for j, b := range boxes {
		order[j] = j
		if j == 0 {
			origin = b.Min
		}
		origin = image.Pt(min(origin.X, b.Min.X), min(origin.Y, b.Min.Y))
	}
	slices.SortStableFunc(order, func(a, b int) int {
		return cmp.Or(cmp.Compare(boxes[a].Min.X, boxes[b].Min.X), cmp.Compare(boxes[a].Min.Y, boxes[b].Min.Y))
	})
	for _, j := range order {
		out[j] = image.Rectangle{Min: origin, Max: origin.Add(out[j].Size())}
		origin.X = out[j].Max.X
	}
	return out
}

// moveTo returns boxes, the displays named by ids, moved to places, and
// whether any moved: none does where places names other displays, or leaves
// them overlapping or apart, as after the user plugged one in or out.
func moveTo(boxes []image.Rectangle, ids []string, places map[string]image.Point) ([]image.Rectangle, bool) {
	out := slices.Clone(boxes)
	moved := false
	for i, id := range ids {
		at, ok := places[id]
		if !ok {
			return boxes, false
		}
		moved = moved || at != boxes[i].Min
		out[i] = image.Rectangle{Min: at, Max: at.Add(boxes[i].Size())}
	}
	if !moved || sound(boxes) && !sound(out) {
		return boxes, false
	}
	return out, true
}

// sound reports whether no two boxes overlap and each touches the rest along
// an edge.
func sound(boxes []image.Rectangle) bool {
	touch := func(a, b image.Rectangle) bool {
		w := min(a.Max.X, b.Max.X) - max(a.Min.X, b.Min.X)
		h := min(a.Max.Y, b.Max.Y) - max(a.Min.Y, b.Min.Y)
		return w == 0 && h > 0 || h == 0 && w > 0
	}
	for i, a := range boxes {
		for _, b := range boxes[:i] {
			if a.Overlaps(b) {
				return false
			}
		}
	}
	if len(boxes) == 0 {
		return true
	}
	reached := []int{0}
	for k := 0; k < len(reached); k++ {
		for j := range boxes {
			if !slices.Contains(reached, j) && touch(boxes[reached[k]], boxes[j]) {
				reached = append(reached, j)
			}
		}
	}
	return len(reached) == len(boxes)
}
