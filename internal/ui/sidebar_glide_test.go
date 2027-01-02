// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"fmt"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
)

// The sidebar is built again at every change: rows keep their place by key,
// so a row that moved glides from where it was and a new one drops in.
func TestGlideLayout(t *testing.T) {
	test.NewTempApp(t)
	animationsOff = true // every glide lands at once: only where it started is checked
	defer func() { animationsOff = false }()
	glide := newGlideLayout()
	list := container.New(glide)
	list.Resize(fyne.NewSize(200, 400))
	render := func(keys ...string) map[string]*tapRow {
		rows := map[string]*tapRow{}
		list.RemoveAll()
		glide.begin()
		for _, key := range keys {
			row := newRow(key, nil, styleNav, func() {})
			row.selected = key == "b"
			rows[key] = row
			glide.key(row, key)
			list.Add(row)
		}
		glide.end(list)
		return rows
	}
	render("a", "b", "c")
	height := glide.places["b"].target
	if glide.places["a"].offset != 0 || height <= 0 {
		t.Fatalf("first rendering moved: %+v", glide.places)
	}
	rows := render("new", "a", "b", "c")
	if offset := glide.places["a"].offset; offset != -height {
		t.Errorf("a pushed down starts %v above its new place, want %v", offset, -height)
	}
	if !glide.fresh[rows["new"]] || glide.places["new"].offset >= 0 {
		t.Errorf("a new row drops in: fresh %v, offset %v", glide.fresh[rows["new"]], glide.places["new"].offset)
	}
	if rows["b"].Position().Y != glide.places["b"].target || rows["new"].alpha != 1 {
		t.Errorf("motion off: b at %v (want %v), new row's alpha %v", rows["b"].Position().Y, glide.places["b"].target, rows["new"].alpha)
	}
	if !rows["b"].pill || glide.pill.Position().Y != glide.places["b"].target || !glide.pill.Visible() {
		t.Errorf("the selection's fill is not on b: pill %v at %v", rows["b"].pill, glide.pill.Position())
	}
	render("a", "c")
	if glide.pill.Visible() {
		t.Error("the selection's fill stays with no row selected")
	}
}

// A row that just came into the sidebar fades in; when the sidebar is
// rendered again before the fade ends (a server chosen, then its state
// arriving), the row is no longer new and nothing finished its fade: it
// stayed transparent, the selection's fill drawn alone where it was.
func TestGlideFadeCutShort(t *testing.T) {
	test.NewTempApp(t)
	animationsOff = false
	glide := newGlideLayout()
	list := container.New(glide)
	list.Resize(fyne.NewSize(200, 400))
	kept := map[string]*tapRow{} // the same widget from one rendering to the next, as reuseRow does
	render := func(keys ...string) map[string]*tapRow {
		rows := map[string]*tapRow{}
		list.RemoveAll()
		glide.begin()
		for _, key := range keys {
			row := kept[key]
			if row == nil {
				row = newRow(key, nil, styleNav, func() {})
				kept[key] = row
			}
			rows[key] = row
			glide.key(row, key)
			list.Add(row)
		}
		glide.end(list)
		return rows
	}
	render("a", "b")
	first := render("server project", "a", "b")
	if !glide.fresh[first["server project"]] {
		t.Fatal("the new row is not fading in")
	}
	stopMotion(&glide.anim)
	glide.step(0.3) // its fade under way
	again := render("server project", "a", "b")
	stopMotion(&glide.anim)
	for key, row := range again {
		if row.alpha != 1 {
			t.Errorf("%s: alpha %v after the second rendering", key, row.alpha)
		}
	}
}

// A project unfolding on many chats pushes the rows after it down over them:
// each chat shows once that row is past it, not under its text.
func TestGlideUnfoldClearsRows(t *testing.T) {
	test.NewTempApp(t)
	animationsOff = false
	glide := newGlideLayout()
	list := container.New(glide)
	list.Resize(fyne.NewSize(200, 400))
	render := func(keys ...string) map[string]*tapRow {
		rows := map[string]*tapRow{}
		list.RemoveAll()
		glide.begin()
		for _, key := range keys {
			row := newRow(key, nil, styleNav, func() {})
			rows[key] = row
			glide.key(row, key)
			list.Add(row)
		}
		glide.end(list)
		return rows
	}
	render("project", "after")
	unfolded := []string{"project"}
	for i := range 40 {
		unfolded = append(unfolded, fmt.Sprintf("chat %d", i))
	}
	rows := render(append(unfolded, "after")...)
	stopMotion(&glide.anim)
	for _, p := range []float32{0, 0.25, 0.5, 0.9, 1} {
		glide.step(p)
		shown, top := 0, rows["after"].Position().Y
		for _, key := range unfolded[1:] {
			row := rows[key]
			if row.alpha == 0 {
				continue
			}
			shown++
			if p < 1 && row.Position().Y+row.Size().Height > top {
				t.Fatalf("at %v, %q shows at %v under the row at %v", p, key, row.Position().Y, top)
			}
		}
		if p == 0.5 && shown == 0 || p == 1 && shown != 40 {
			t.Errorf("at %v, %d chats show", p, shown)
		}
	}
}
