// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"context"
	"testing"
	"time"

	"1loop/internal/loopy"
	"1loop/internal/loopy/memory"
)

// The journal: a line, or all of it, can be removed, and what the memory
// kept of it goes too; the same line twice in a row is written once.
func TestJournalLinesGo(t *testing.T) {
	e, _ := wake(t, t.TempDir(), func([]heard) any { return "ok" })
	e.log("The user allowed the AutoLink Kopilote: it runs by itself.")
	e.log("The user allowed the AutoLink Kopilote: it runs by itself.")
	e.log("Filled the sign-in of kopilote.app.")
	journal := e.Memory().Journal
	if len(journal) != 2 {
		t.Fatalf("%d lines, want 2 (the same line twice in a row is kept once): %+v", len(journal), journal)
	}
	if err := e.Do(context.Background(), loopy.Action{Do: "journal.remove", ID: journal[0].Time.Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	if journal = e.Memory().Journal; len(journal) != 1 || journal[0].Text != "Filled the sign-in of kopilote.app." {
		t.Fatalf("after removing the first line: %+v", journal)
	}
	for _, record := range e.memory.Records(100) {
		if record.Event == "The user allowed the AutoLink Kopilote: it runs by itself." {
			t.Error("the memory kept the line removed from the journal")
		}
	}
	if err := e.Do(context.Background(), loopy.Action{Do: "journal.clear"}); err != nil {
		t.Fatal(err)
	}
	if journal = e.Memory().Journal; len(journal) != 0 {
		t.Fatalf("after clearing: %+v", journal)
	}
}

// The sidebar's count is what the memory page lists: kept facts, not the
// candidates noticed fewer than three times.
func TestMemoryCountIsWhatThePageShows(t *testing.T) {
	e, _ := wake(t, t.TempDir(), func([]heard) any { return "ok" })
	e.memory.Remember(memory.Fact{Text: "Pas de liste dans les réponses", Kind: "style", Said: true}, "")
	e.memory.Remember(memory.Fact{Text: "Consulte son emploi du temps", Kind: "habit"}, "") // noticed once
	if got := e.View().Facts; got != 1 {
		t.Errorf("the count says %d, want 1", got)
	}
	if facts := e.Memory().Facts; len(facts) != 1 || facts[0].Text != "Pas de liste dans les réponses" {
		t.Errorf("the page lists %+v", facts)
	}
}
