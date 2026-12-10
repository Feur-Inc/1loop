// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestLastLinePreservesValidUTF8(t *testing.T) {
	// 301 multi-byte characters ("é" is 2 bytes in UTF-8).
	text := "first line\n" + strings.Repeat("é", 310)
	got := lastLine(text)
	if !utf8.ValidString(got) {
		t.Fatalf("lastLine split a UTF-8 sequence: %q", got)
	}
	if len([]rune(got)) != 300 {
		t.Fatalf("lastLine rune count = %d, want 300", len([]rune(got)))
	}
}
