// SPDX-License-Identifier: MPL-2.0

package agent

// The tree of the chats and their subchats, one for the desktop and the
// server (#522): each gives its chats and what its own type says of one,
// and calls it on its own thread or under its own lock.

import (
	"context"
	"fmt"
	"slices"
)

// SubchatNode is what the tree reads of a chat.
type SubchatNode struct {
	ID      string
	Link    *SubchatLink // nil for a chat the user started
	Folder  string       // where it works,
	Machine string       // on this SSH machine, "" for this computer
	Working bool         // it runs, or waits for its turn to
}

// SubchatTree are an engine's chats, the newest first.
type SubchatTree[C comparable] struct {
	Chats []C
	Node  func(C) SubchatNode
	// Worktree says whether a folder of this computer is a worktree 1loop
	// lists.
	Worktree func(folder string) bool
}

func (tree SubchatTree[C]) find(id string) (chat C, ok bool) {
	for _, chat := range tree.Chats {
		if tree.Node(chat).ID == id {
			return chat, true
		}
	}
	return chat, false
}

// Subchats are a chat's own, the newest first.
func (tree SubchatTree[C]) Subchats(parent C) []C {
	id := tree.Node(parent).ID
	var out []C
	for _, chat := range tree.Chats {
		if link := tree.Node(chat).Link; link != nil && link.Parent == id {
			out = append(out, chat)
		}
	}
	return out
}

// Parent is a subchat's parent, the zero C for another chat or a deleted
// parent.
func (tree SubchatTree[C]) Parent(chat C) C {
	var none C
	link := tree.Node(chat).Link
	if link == nil {
		return none
	}
	parent, _ := tree.find(link.Parent)
	return parent
}

// Depth is a chat's level: 0 for a chat the user started, 1 for its
// subchat, 2 for theirs (MaxSubchatDepth).
func (tree SubchatTree[C]) Depth(chat C) int {
	return SubchatDepth(tree.Node(chat).ID, func(id string) string {
		found, ok := tree.find(id)
		if !ok {
			return ""
		}
		link := tree.Node(found).Link
		if link == nil {
			return ""
		}
		if _, ok = tree.find(link.Parent); !ok {
			return ""
		}
		return link.Parent
	})
}

// Under are the chats under chat, at every level, parents first.
func (tree SubchatTree[C]) Under(chat C) []C {
	parents := map[string]string{}
	byID := map[string]C{}
	for _, other := range tree.Chats {
		node := tree.Node(other)
		byID[node.ID], parents[node.ID] = other, ""
		if node.Link != nil {
			parents[node.ID] = node.Link.Parent
		}
	}
	var out []C
	for _, id := range SubchatSubtree(tree.Node(chat).ID, parents) {
		out = append(out, byID[id])
	}
	return out
}

// With is a chat and those under it.
func (tree SubchatTree[C]) With(chat C) []C { return append([]C{chat}, tree.Under(chat)...) }

// Working says whether a subchat under chat, at any level, is working.
func (tree SubchatTree[C]) Working(chat C) bool {
	return slices.ContainsFunc(tree.Under(chat), func(sub C) bool { return tree.Node(sub).Working })
}

// Worktrees are the worktrees that go with the chats of group: those they
// were given, that 1loop still lists, and that no other chat works in.
func (tree SubchatTree[C]) Worktrees(group []C) []string {
	var out []string
	for _, chat := range group {
		node := tree.Node(chat)
		// A branch: it was given a worktree. 1loop makes none on machines.
		if node.Link == nil || node.Link.Branch == "" || node.Machine != "" || slices.Contains(out, node.Folder) || !tree.Worktree(node.Folder) {
			continue
		}
		shared := slices.ContainsFunc(tree.Chats, func(other C) bool {
			at := tree.Node(other)
			return at.Folder == node.Folder && at.Machine == "" && !slices.Contains(group, other)
		})
		if !shared {
			out = append(out, node.Folder)
		}
	}
	return out
}

// SubchatHost is what an engine gives for a chat's subchat tool.
type SubchatHost[C comparable] struct {
	Do      func(ctx context.Context, f func()) // on the engine's thread, or under its lock
	Tree    func() SubchatTree[C]
	Info    func(C) SubchatInfo
	Title   func(C) string
	Config  func(C) Config
	History func(C) []Message
	Choices func() map[string]ModelChoice
	Stop    func(C) // its turn, and those of the subchats under it
	Start   func(ctx context.Context, parent C, request SubchatRequest) (SubchatInfo, error)
	Most    int // SubchatAccess.MaxSubchats
}

// Access is what the chat's subchat tool reaches: its subchats, and in a
// subchat its parent's title. It is made on the engine's thread or under
// its lock; what it gives is called from the turn.
func (host SubchatHost[C]) Access(chat C) *SubchatAccess {
	tree := host.Tree()
	node := tree.Node(chat)
	access := &SubchatAccess{
		MaxSubchats: host.Most,
		List: func(ctx context.Context) (list []SubchatInfo) {
			host.Do(ctx, func() {
				for _, sub := range host.Tree().Subchats(chat) {
					list = append(list, host.Info(sub))
				}
			})
			return list
		},
		Stop: func(ctx context.Context, id string) (err error) {
			host.Do(ctx, func() {
				tree := host.Tree()
				sub, ok := tree.find(id)
				if !ok || tree.Node(sub).Link == nil || tree.Node(sub).Link.Parent != node.ID {
					err = fmt.Errorf("No subchat %s here", id)
					return
				}
				if !tree.Node(sub).Working && !tree.Working(sub) {
					err = SubchatNotWorking(host.Info(sub))
					return
				}
				host.Stop(sub)
			})
			return err
		},
	}
	if node.Link != nil {
		access.ParentTitle = "(deleted)"
		if parent, ok := tree.find(node.Link.Parent); ok {
			access.ParentTitle = host.Title(parent)
		}
		access.Depth = tree.Depth(chat)
	}
	if SubchatLimit(access.Depth) != "" { // the deepest level: no subchat of its own
		return access
	}
	access.Start = func(ctx context.Context, request SubchatRequest) (SubchatInfo, error) {
		return host.Start(ctx, chat, request)
	}
	access.ForkSize = func(ctx context.Context) (size int) {
		host.Do(ctx, func() { size = ContextUsed(host.History(chat)) })
		return size
	}
	access.Model = func(ctx context.Context, name string) (display string, err error) {
		host.Do(ctx, func() {
			var found ModelChoice
			if found, err = ChooseSubchatModel(host.Choices(), name, host.Config(chat)); err == nil {
				display = found.Display()
			}
		})
		return display, err
	}
	access.Effort = func(ctx context.Context, model, effort string) (resolved string, err error) {
		host.Do(ctx, func() {
			resolved, err = ResolveSubchatEffort(host.Choices(), model, effort, host.Config(chat))
		})
		return resolved, err
	}
	return access
}
