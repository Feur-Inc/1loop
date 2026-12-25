// SPDX-License-Identifier: MPL-2.0
package common

import (
	"image/color"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
)

// 1loop: what leaves the visible tree keeps its node for a while, then is let
// go of, with its siblings and its parent.
func TestNodesRestForAWhile(t *testing.T) {
	first, second := canvas.NewRectangle(color.Black), canvas.NewRectangle(color.Black)
	box := &fyne.Container{Objects: []fyne.CanvasObject{first, second}}
	tree := &renderCacheTree{root: &RenderCacheNode{obj: box}}
	c := &Canvas{}
	walk := func() map[fyne.CanvasObject]*RenderCacheNode {
		seen := map[fyne.CanvasObject]*RenderCacheNode{}
		c.walkTree(tree, func(node *RenderCacheNode, _ fyne.Position) { seen[node.obj] = node }, nil)
		return seen
	}
	resting := func() int { return len(tree.resting) + len(tree.rested) }

	was := walk()
	if len(was) != 3 || resting() != 0 {
		t.Fatalf("%d nodes, %d resting", len(was), resting())
	}
	for _, hide := range [][]*canvas.Rectangle{{first}, {second}, {first, second}} {
		for _, rect := range hide {
			rect.Hidden = true
		}
		now := walk()
		if len(now) != 3-len(hide) || resting() != len(hide) {
			t.Fatalf("%d hidden: %d nodes, %d resting", len(hide), len(now), resting())
		}
		for _, node := range tree.resting {
			if node.parent != nil || node.nextSibling != nil {
				t.Error("a resting node holds the tree it left")
			}
		}
		tree.age()
		for _, rect := range hide {
			rect.Hidden = false
		}
		again := walk()
		for obj, node := range was {
			if again[obj] != node {
				t.Error("shown again, an object has another node")
			}
		}
		if resting() != 0 {
			t.Errorf("%d nodes rest while all show", resting())
		}
	}

	box.Objects = nil
	walk()
	if tree.root.firstChild != nil || resting() != 2 {
		t.Errorf("an emptied container keeps its children: %d resting", resting())
	}
	tree.age()
	tree.age()
	if resting() != 0 {
		t.Errorf("%d nodes rest for good", resting())
	}
}
