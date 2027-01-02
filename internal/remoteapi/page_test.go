// SPDX-License-Identifier: MPL-2.0

package remoteapi

import (
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// A page asked with a limit holds fewer items when they are long, never
// none; without one, a chat is whole, as older clients read it.
func TestPageItems(t *testing.T) {
	long := strings.Repeat("x", pageWeight/4)
	item := func(i int) Item {
		if i == 50 {
			return Item{ID: "50", Text: strings.Repeat("x", 3*pageWeight)}
		}
		return Item{ID: strconv.Itoa(i), Text: long}
	}
	for _, test := range []struct {
		query        string
		first, count int
	}{
		{"", 0, 100},
		{"?limit=3", 97, 3},
		{"?limit=80", 96, 4},
		{"?limit=80&before=96", 92, 4},
		{"?limit=80&before=51", 50, 1}, // alone over the weight: sent all the same
		{"?limit=80&before=52", 51, 1},
		{"?limit=80&before=2", 0, 2},
	} {
		items, first := PageItems(httptest.NewRequest("GET", "/api/chats/c"+test.query, nil), 100, item)
		if first != test.first || len(items) != test.count || items[0].ID != strconv.Itoa(first) {
			t.Errorf("%q: %d items from %d (%s), want %d from %d", test.query, len(items), first, items[0].ID, test.count, test.first)
		}
	}
}
