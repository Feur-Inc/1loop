// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"strings"
	"testing"

	"fyne.io/fyne/v2/test"
)

// A call's output copies as it was written: a line the panel wraps comes
// back whole, the line breaks stay.
func TestOutputViewCopiesLinesWhole(t *testing.T) {
	test.NewTempApp(t)
	long := strings.Repeat("abcdefghij", 7)
	view := newOutputView(long + "\nshort")
	view.wrap(20)
	var copied strings.Builder
	for _, piece := range view.selPieces() {
		copied.WriteString(string(piece.runes) + piece.after)
	}
	if got, want := copied.String(), long+"\nshort\n"; got != want {
		t.Fatalf("copied %q, want %q", got, want)
	}
}
