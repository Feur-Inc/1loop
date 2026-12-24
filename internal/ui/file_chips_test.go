// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
)

// A message's files stay inside its bubble, and the bubble inside the chat:
// a file alone gives it its width, many take more lines (#850).
func TestFileChipsStayInTheBubble(t *testing.T) {
	test.NewTempApp(t)
	names := []string{"quarterly-report-final-version.pdf", "budget-2026.xlsx", "meeting-notes.md", "architecture-diagram.drawio", "customer-feedback.csv", "roadmap.docx"}
	for _, count := range []int{1, 2, len(names)} {
		var files []agent.FileAttachment
		for _, name := range names[:count] {
			files = append(files, agent.FileAttachment{Name: name})
		}
		for _, available := range []float32{360, 580, 900} {
			chips := fileChips(files)
			card := container.NewVBox(chips)
			bubble := container.New(&bubbleLayout{files: chips, picChrom: 4, chrom: 20}, card)
			bubble.Resize(fyne.NewSize(available, 400))
			if card.Size().Width > available*0.78+0.5 {
				t.Errorf("%d files in %v: the bubble is %v wide", count, available, card.Size().Width)
			}
			bottom := float32(0)
			for _, chip := range chips.Objects {
				if right := chip.Position().X + chip.Size().Width; right > card.Size().Width+0.5 {
					t.Errorf("%d files in %v: a chip ends at %v, the bubble at %v", count, available, right, card.Size().Width)
				}
				bottom = fyne.Max(bottom, chip.Position().Y+chip.Size().Height)
			}
			if bottom > card.Size().Height+0.5 {
				t.Errorf("%d files in %v: the chips end at %v, the bubble at %v", count, available, bottom, card.Size().Height)
			}
		}
	}
}
