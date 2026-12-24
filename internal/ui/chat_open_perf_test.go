// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
)

func TestFlowTextExtentDoesNotAllocateDrawingObjects(t *testing.T) {
	_ = test.NewTempApp(t)
	flow := newFlowText(plainSpans("Gemini table cell with inline text"), 14, colText)
	natural, widest := flow.extent()
	if natural <= 0 || widest <= 0 {
		t.Fatalf("extent = (%v, %v), want positive sizes", natural, widest)
	}
	if len(flow.objects) != 0 || len(flow.pieces) != 0 || len(flow.links) != 0 {
		t.Fatalf("extent allocated drawing state: objects=%d pieces=%d links=%d", len(flow.objects), len(flow.pieces), len(flow.links))
	}
}

func TestMarkdownTableMeasureAndRelease(t *testing.T) {
	_ = test.NewTempApp(t)
	view := newMarkdownView("| Col A | Col B |\n|---|---|\n| alpha | beta |\n")
	var table *markdownTable
	for _, obj := range view.box.Objects {
		if tbl, ok := obj.(*markdownTable); ok {
			table = tbl
			break
		}
	}
	if table == nil {
		t.Fatal("expected markdownTable in rendered markdown")
	}
	measureTranscriptText(view.box, true)
	for r, row := range table.cells {
		for c, cell := range row {
			if !cell.measuring {
				t.Fatalf("cell[%d][%d].measuring = false during measureTranscriptText(true)", r, c)
			}
		}
	}
	measureTranscriptText(view.box, false)
	// Force a painted layout then verify releaseTranscriptText drops cell objects.
	table.Resize(fyne.NewSize(500, 120))
	for _, row := range table.cells {
		for _, cell := range row {
			cell.flow(200)
		}
	}
	releaseTranscriptText(view.box)
	for r, row := range table.cells {
		for c, cell := range row {
			if len(cell.objects) != 0 {
				t.Fatalf("cell[%d][%d].objects not released (%d left)", r, c, len(cell.objects))
			}
		}
	}
}

func TestChatContextUsageSkipsAntigravity(t *testing.T) {
	cfg := agent.Config{Provider: "antigravity", Model: "gemini-4-neon", Workspace: t.TempDir()}
	history := []agent.Message{{Role: "user", Content: "hello"}}
	// Not counted yet: the messages alone, without 1loop's own tools.
	if got := agent.ChatContextUsage(cfg, history, nil, false); got == nil || got.Used != agent.HistoryEstimate(history) || got.Provider != "antigravity" {
		t.Fatalf("ChatContextUsage(antigravity, nil) = %+v", got)
	}
	want := &agent.ContextUsage{Used: 42000, Window: 1000000, Provider: "antigravity"}
	if got := agent.ChatContextUsage(cfg, history, want, false); got != want {
		t.Fatalf("ChatContextUsage(antigravity, cached) = %+v, want %+v", got, want)
	}
}

func TestViewCacheRetainsEditedAndShortChats(t *testing.T) {
	app := test.NewTempApp(t)
	win := app.NewWindow("test")
	win.Resize(fyne.NewSize(1000, 700))
	ui := &desktopUI{desktopApp: &desktopApp{}}
	ui.window = win
	ui.windows = []*desktopUI{ui}
	ui.chatViewport = fyne.NewContainer()
	ui.chatViewport.Resize(fyne.NewSize(808, 600))
	ui.items = &transcriptLayout{ui: ui}
	ui.transcript = fyne.NewContainerWithLayout(ui.items)
	ui.scroll = newKineticVScroll(ui.transcript)
	ui.panel = &toolPanel{ui: ui}

	chat := &conversation{
		ID:      "gemini-edited",
		Version: "v2",
		Versions: []agent.ChatVersion{
			{ID: "v1"},
			{ID: "v2"},
		},
		Items: []agent.ChatItem{
			{ID: "1", Kind: "user", Text: "hi"},
			{ID: "2", Kind: "assistant", Text: "hello"},
		},
	}
	ui.current = chat
	ui.transcript.Objects = []fyne.CanvasObject{newFlowText(plainSpans("hi"), 14, colText)}
	ui.views = map[int]any{0: ui.transcript.Objects[0]}
	ui.copyRows = map[int]*fyne.Container{}
	ui.items.width = 760

	ui.cacheCurrentChatView()
	if ui.cachedChat == nil || len(ui.cachedChat.entries) != 1 {
		t.Fatalf("expected edited short chat to be cached, got %+v", ui.cachedChat)
	}
	ui.transcript.Objects = nil
	if !ui.restoreChatView(chat) {
		t.Fatal("expected restoreChatView to hit for edited short chat")
	}
	// Changing chat.Version must invalidate the cached entry.
	chat.Version = "v3"
	if ui.restoreChatView(chat) {
		t.Fatal("expected restoreChatView to miss after Version changed")
	}
}
