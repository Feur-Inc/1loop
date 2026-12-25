package common

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/internal"
	"fyne.io/fyne/v2/internal/async"
	"fyne.io/fyne/v2/internal/build"
)

type deduplicatedObjectQueue struct {
	queue *async.CanvasObjectQueue
	dedup async.Map[fyne.CanvasObject, struct{}]
}

// In adds an object to the queue if it is not already present.
func (q *deduplicatedObjectQueue) In(obj fyne.CanvasObject) {
	_, exists := q.dedup.Load(obj)
	if exists {
		return
	}

	q.queue.In(obj)
	q.dedup.Store(obj, struct{}{})
}

// Out removes and returns the next object from the queue.
// It assumes that the whole queue is drained and defers clearing
// the deduplication map until it is empty.
func (q *deduplicatedObjectQueue) Out() fyne.CanvasObject {
	if q.queue.Len() == 0 {
		q.dedup.Clear()
		return nil
	}

	out := q.queue.Out()
	if !build.MigratedToFyneDo() {
		q.dedup.Delete(out)
	}
	return out
}

// Len returns the number of elements in the queue.
func (q *deduplicatedObjectQueue) Len() uint64 {
	return q.queue.Len()
}

type renderCacheTree struct {
	root *RenderCacheNode
	// 1loop: the nodes of objects that left the visible tree, by object,
	// so an object shown again gets its node (and known minimum size)
	// back instead of a new one that makes its parent lay out again. They
	// go after a minute or two (age): an object has all that made it, a
	// single row of a chat closed long ago kept its whole view.
	resting, rested map[fyne.CanvasObject]*RenderCacheNode
}

// age lets go of the nodes that rested since before the last call.
func (t *renderCacheTree) age() { t.resting, t.rested = nil, t.resting }

// rest keeps a node whose object is no longer visible.
func (t *renderCacheTree) rest(node *RenderCacheNode) {
	if t.resting == nil || len(t.resting) > 8192 {
		t.resting = make(map[fyne.CanvasObject]*RenderCacheNode)
	}
	node.parent, node.nextSibling = nil, nil
	t.resting[node.obj] = node
}

// restFrom rests node and those after it.
func (t *renderCacheTree) restFrom(node *RenderCacheNode) {
	for node != nil {
		next := node.nextSibling
		t.rest(node)
		node = next
	}
}

// wake returns the node an object had when last visible, or a new one.
func (t *renderCacheTree) wake(obj fyne.CanvasObject, parent *RenderCacheNode) *RenderCacheNode {
	for _, resting := range [...]map[fyne.CanvasObject]*RenderCacheNode{t.resting, t.rested} {
		if node, ok := resting[obj]; ok {
			delete(t.resting, obj)
			delete(t.rested, obj)
			node.parent = parent
			return node
		}
	}
	return &RenderCacheNode{parent: parent, obj: obj}
}

// RenderCacheNode represents a node in a render cache tree.
type RenderCacheNode struct {
	// structural data
	firstChild  *RenderCacheNode
	nextSibling *RenderCacheNode
	obj         fyne.CanvasObject
	parent      *RenderCacheNode
	// cache data
	minSize fyne.Size
	// Painted is what the last frame painted for this node (1loop: glfw/scene.go).
	Painted Painted
}

// Painted is what a frame painted for an object: where, and a hash of all
// that decides its pixels. (1loop)
type Painted struct {
	Pos   fyne.Position // the area it may reach, within its clip
	Size  fyne.Size
	Look  uint64
	Frame uint64 // the frame that painted it
	Index int    // its place among what that frame painted
}

// NewRenderCacheNode makes a node outside a tree, for tests (1loop).
func NewRenderCacheNode(obj fyne.CanvasObject) *RenderCacheNode {
	return &RenderCacheNode{obj: obj}
}

// Obj returns the node object.
func (r *RenderCacheNode) Obj() fyne.CanvasObject {
	return r.obj
}

type overlayStack struct {
	internal.OverlayStack

	renderCaches []*renderCacheTree
}

func (o *overlayStack) Add(overlay fyne.CanvasObject) {
	if overlay == nil {
		return
	}

	o.renderCaches = append(o.renderCaches, &renderCacheTree{root: &RenderCacheNode{obj: overlay}})
	o.OverlayStack.Add(overlay)
}

func (o *overlayStack) Remove(overlay fyne.CanvasObject) {
	if overlay == nil || len(o.List()) == 0 {
		return
	}

	o.OverlayStack.Remove(overlay)
	overlayCount := len(o.List())

	for i := overlayCount; i < len(o.renderCaches); i++ {
		o.renderCaches[i] = nil // release memory reference to removed element
	}

	o.renderCaches = o.renderCaches[:overlayCount]
}
