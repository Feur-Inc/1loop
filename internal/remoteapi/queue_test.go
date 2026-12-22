// SPDX-License-Identifier: MPL-2.0

package remoteapi

import "testing"

// A client names the message it acts on by its text: a turn that took one
// from the front meanwhile must not make it act on the next.
func TestQueueActionLocate(t *testing.T) {
	was := func(text string) *string { return &text }
	for name, test := range map[string]struct {
		action QueueAction
		lane   []string
		index  int
		found  bool
	}{
		"in place":       {QueueAction{Index: 1, Was: was("b")}, []string{"a", "b"}, 1, true},
		"moved up":       {QueueAction{Index: 1, Was: was("b")}, []string{"b", "c"}, 0, true},
		"gone":           {QueueAction{Index: 0, Was: was("a")}, []string{"b", "c"}, 0, false},
		"empty lane":     {QueueAction{Index: 2, Was: was("a")}, nil, 2, false},
		"older client":   {QueueAction{Index: 1}, []string{"b"}, 1, true},
		"clear the lane": {QueueAction{Action: "clear", Was: was("a")}, nil, 0, true},
	} {
		if found := test.action.Locate(test.lane); found != test.found || test.action.Index != test.index {
			t.Errorf("%s: %v at %d, want %v at %d", name, found, test.action.Index, test.found, test.index)
		}
	}
}
