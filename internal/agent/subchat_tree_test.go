// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"slices"
	"testing"
)

// The tree of chats both engines use: levels, who is under whom, who works,
// a deleted parent and a loop of links.
func TestSubchatTree(t *testing.T) {
	nodes := map[string]SubchatNode{
		"root": {ID: "root"},
		"a":    {ID: "a", Link: &SubchatLink{Parent: "root"}},
		"b":    {ID: "b", Link: &SubchatLink{Parent: "root"}},
		"a1":   {ID: "a1", Link: &SubchatLink{Parent: "a"}, Working: true},
		"lost": {ID: "lost", Link: &SubchatLink{Parent: "gone"}},
		"x":    {ID: "x", Link: &SubchatLink{Parent: "y"}},
		"y":    {ID: "y", Link: &SubchatLink{Parent: "x"}, Working: true},
	}
	tree := SubchatTree[string]{Chats: []string{"y", "x", "lost", "a1", "b", "a", "root"}, Node: func(id string) SubchatNode { return nodes[id] }}
	if got := tree.Subchats("root"); !slices.Equal(got, []string{"b", "a"}) {
		t.Errorf("subchats, the newest first: %q", got)
	}
	if got := tree.With("root"); !slices.Equal(got, []string{"root", "a", "b", "a1"}) {
		t.Errorf("the tree of root: %q", got)
	}
	for id, want := range map[string]struct {
		parent  string
		depth   int
		working bool
	}{"root": {"", 0, true}, "a": {"root", 1, true}, "b": {"root", 1, false}, "a1": {"a", 2, false}, "lost": {"", 0, false}} {
		if tree.Parent(id) != want.parent || tree.Depth(id) != want.depth || tree.Working(id) != want.working {
			t.Errorf("%s: parent %q, level %d, working %v", id, tree.Parent(id), tree.Depth(id), tree.Working(id))
		}
	}
	if got := tree.Under("x"); !slices.Equal(got, []string{"y"}) || !tree.Working("x") || tree.Depth("x") <= MaxSubchatDepth {
		t.Errorf("a loop of links: %q", got)
	}
}
