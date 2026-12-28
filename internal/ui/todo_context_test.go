// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/test"

	"1loop/internal/agent"
)

// drawnText is every text drawn under object, joined.
func drawnText(object fyne.CanvasObject) string {
	var parts []string
	var walk func(fyne.CanvasObject)
	walk = func(object fyne.CanvasObject) {
		switch value := object.(type) {
		case *canvas.Text:
			parts = append(parts, value.Text)
		case *fyne.Container:
			for _, child := range value.Objects {
				walk(child)
			}
		case fyne.Widget:
			for _, child := range test.WidgetRenderer(value).Objects() {
				walk(child)
			}
		}
	}
	walk(object)
	return strings.Join(parts, " ")
}

// The Tasks panel's context is drawn again when the panel opens or its tab
// is chosen: a count that came while it was folded, or while another tab
// was shown, used to stay off screen until the next one.
func TestTodoContextFollowsWhatChangedOffScreen(t *testing.T) {
	test.NewTempApp(t)
	ui, _ := twoWindows(t)
	ui.windows = ui.windows[:1]
	ui.window = test.NewWindow(nil)
	ui.window.SetContent(ui.build())
	ui.window.Resize(fyne.NewSize(1400, 820))
	window := 1000000
	count := func(used int) *agent.ContextUsage {
		return &agent.ContextUsage{Used: used, Window: window, Categories: []agent.ContextCategory{
			{ID: "messages", Name: "Messages", Tokens: used, Kind: "used"},
			{ID: "free_space", Name: "Free space", Tokens: window - used, Kind: "free"},
		}}
	}
	chat := &conversation{ID: "c", Title: "Chat", Config: agent.Config{Provider: "claudecode", Model: "opus"},
		ContextUsage: count(70000), Items: []agent.ChatItem{{Kind: "tool", Tool: "shell", Args: `{"command":"ls"}`, Text: "out"}}}
	ui.chats = []*conversation{chat}
	ui.openLocalChat(chat)
	ui.panel.openTodo()
	todo := ui.panel.active
	footer := func() string { return drawnText(ui.panel.tabs[todo].todoContext) }
	if !strings.Contains(footer(), "7% used") {
		t.Fatalf("the panel does not show the first count: %q", footer())
	}

	ui.panel.fold()
	chat.ContextUsage = count(400000)
	ui.setContextUsage(400000, window)
	ui.panel.unfold()
	if !strings.Contains(footer(), "40% used") {
		t.Errorf("after the panel opened again: %q, want 40%% used", footer())
	}

	ui.panel.open(chat, 0) // a tool's tab
	chat.ContextUsage = count(600000)
	ui.setContextUsage(600000, window)
	ui.panel.choose(todo)
	if !strings.Contains(footer(), "60% used") {
		t.Errorf("after the Tasks tab was chosen again: %q, want 60%% used", footer())
	}
}

// A chat that moves to another harness, or a second one that runs, shows its
// own context at once: not the count of the harness it left, nor nothing.
func TestTodoContextAcrossHarnesses(t *testing.T) {
	test.NewTempApp(t)
	ui, _ := twoWindows(t)
	ui.windows = ui.windows[:1]
	ui.window = test.NewWindow(nil)
	ui.window.SetContent(ui.build())
	ui.window.Resize(fyne.NewSize(1400, 820))
	claude := agent.Config{Provider: "claudecode", Model: "opus"}
	gemini := agent.Config{Provider: "antigravity", Model: "gemini-4-neon"}
	window := agent.ModelContextWindow(gemini)
	chat := &conversation{ID: "a", Title: "A", Config: claude, History: []agent.Message{{Role: "user", Content: "hello"}},
		ContextUsage: &agent.ContextUsage{Used: 700000, Window: 1000000, Categories: []agent.ContextCategory{{ID: "skills", Name: "Skills", Tokens: 700000, Kind: "used"}}}}
	other := &conversation{ID: "b", Title: "B", Config: claude}
	ui.chats = []*conversation{chat, other}
	ui.openLocalChat(chat)
	ui.panel.openTodo()
	footer := func() string { return drawnText(ui.panel.tabs[ui.panel.active].todoContext) }

	ui.selectModel(agent.ModelChoice{Connection: agent.Connection{ID: "g", Provider: gemini.Provider, Enabled: true}, ID: gemini.Model})
	if ui.contextUsed == 700000 || ui.contextWindow != window {
		t.Errorf("the model chosen: %d of %d", ui.contextUsed, ui.contextWindow)
	}
	if text := footer(); strings.Contains(text, "Skills") || !strings.Contains(text, "0% used") || !strings.Contains(text, "Free space") {
		t.Errorf("moved to Gemini: %q", text)
	}
	count := func(chat *conversation, used int) {
		if chat.run == nil {
			chat.run = &chatRun{turn: &turn{home: ui, chat: chat, cfg: chat.Config}}
		}
		chat.run.turn.handle(uiEvent{"usage", used})
	}
	count(chat, window/2)
	if text := footer(); !strings.Contains(text, "50% used") || !strings.Contains(text, "Conversation and tools") {
		t.Errorf("Gemini counted: %q", text)
	}

	// The other chat's first turn, whose total came while it was not open.
	count(other, agent.ModelContextWindow(claude)/4)
	if text := footer(); !strings.Contains(text, "50% used") {
		t.Errorf("another chat's count shows in this one: %q", text)
	}
	ui.openLocalChat(other)
	ui.panel.openTodo()
	if text := footer(); !strings.Contains(text, "25% used") || !strings.Contains(text, "Free space") {
		t.Errorf("a running chat opened: %q", text)
	}
	if ui.contextUsed != agent.ModelContextWindow(claude)/4 {
		t.Errorf("used %d", ui.contextUsed)
	}
}

// Automatic resume goes on with another harness in the same turn: what that
// one counts is its own.
func TestContextAfterAutomaticSwitch(t *testing.T) {
	ui, _ := twoWindows(t)
	claude := agent.Config{Provider: "claudecode", Model: "opus"}
	gemini := agent.Config{Provider: "antigravity", Model: "gemini-4-neon"}
	chat := &conversation{ID: "a", Config: claude}
	ui.chats = append(ui.chats, chat)
	chat.run = &chatRun{turn: &turn{home: ui, chat: chat, cfg: claude}}
	chat.run.turn.handle(uiEvent{"usage", 700000})
	if err := ui.runConfig(chat).ResumeSwitched(context.Background(), gemini); err != nil {
		t.Fatal(err)
	}
	if used := ui.contextUsedBy(chat); used == 700000 {
		t.Error("Claude Code's count is taken for Gemini's")
	}
	chat.run.turn.handle(uiEvent{"usage", 5000})
	if usage := ui.contextUsage(chat); usage == nil || usage.Used != 5000 || usage.Provider != "antigravity" || usage.Window != agent.ModelContextWindow(gemini) {
		t.Errorf("Gemini counted: %+v", usage)
	}
}

// A Gemini chat lists its MCP tools and Antigravity's own, as a Claude Code
// one does, in rows that take no more room than the categories.
func TestContextListsHarnessTools(t *testing.T) {
	test.NewTempApp(t)
	usage := &agent.ContextUsage{Used: 10, Window: 100, Provider: "antigravity",
		Categories: []agent.ContextCategory{{ID: "messages", Name: "Messages", Tokens: 10, Kind: "used"}},
		MCPTools:   []agent.ContextTool{{Name: "mcp__1loop_todo__edit_file", Server: "1loop_todo", Tokens: 7}},
		AgyTools:   []string{"call_mcp_tool", "run_command"}}
	state := &contextUsageState{}
	view := func() fyne.CanvasObject { return contextUsageView(usage, state, nil, func() {}) }
	closed := drawnText(view())
	if !strings.Contains(closed, "MCP tools · 1") || !strings.Contains(closed, "Antigravity tools · 2") || strings.Contains(closed, "run_command") {
		t.Errorf("closed: %q", closed)
	}
	folded := view().MinSize().Height
	state.toolsOpen, state.harnessToolsOpen = true, true
	if open := drawnText(view()); !strings.Contains(open, "mcp__1loop_todo__edit_file") || !strings.Contains(open, "run_command") {
		t.Errorf("open: %q", open)
	}
	usage.MCPTools, usage.AgyTools = nil, nil
	if rows := folded - view().MinSize().Height; rows > 50 {
		t.Errorf("the two closed lists take %v px", rows)
	}
	usage.ClaudeTools = []string{"Bash"}
	if text := drawnText(view()); !strings.Contains(text, "Claude Code tools · 1") {
		t.Errorf("Claude Code: %q", text)
	}
}
