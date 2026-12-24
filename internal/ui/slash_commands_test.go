// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"errors"
	"testing"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
)

func TestCommandOptions(t *testing.T) {
	info := agent.ClaudeInfo{Commands: []agent.ClaudeCommand{
		{Name: "compact", Description: "Claude's compact"},
		{Name: "clear", Aliases: []string{"reset", "new"}},
		{Name: "usage", Description: "Show plan usage\nand more", Aliases: []string{"cost"}},
		{Name: "logout"},
		{Name: "my-command", ArgumentHint: "[file]"},
	}}
	options := commandOptions("claudecode", info)
	seen := map[string]commandOption{}
	for _, option := range options {
		if _, twice := seen[option.name]; twice {
			t.Errorf("/%s listed twice", option.name)
		}
		seen[option.name] = option
	}
	if _, ok := seen["logout"]; ok {
		t.Error("/logout is offered but cannot work in 1loop")
	}
	if seen["usage"].about != "Show plan usage" || seen["my-command"].hint != "[file]" {
		t.Errorf("options = %+v", options)
	}
	if _, ok := seen["status"]; !ok {
		t.Error("/status, which 1loop runs, is missing")
	}
}

func TestMatchCommands(t *testing.T) {
	options := []commandOption{{name: "status"}, {name: "usage"}, {name: "security-review"}, {name: "simplify"}}
	got := matchCommands(options, "s")
	if len(got) != 4 || got[0].name != "status" || got[1].name != "security-review" || got[2].name != "simplify" || got[3].name != "usage" {
		t.Errorf("matches for s = %+v", got)
	}
	if got := matchCommands(options, "rev"); len(got) != 1 || got[0].name != "security-review" {
		t.Errorf("matches for rev = %+v", got)
	}
	if got := matchCommands(options, ""); len(got) != len(options) {
		t.Errorf("all commands for /: %+v", got)
	}
}

// #453: "/" shows the command menu, also after Escape dismissed it at "/"
// and the composer was emptied: a dismissal stays for the text it was made
// on, not for the next "/" typed.
func TestCommandMenuShowsAgainAfterADismissal(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	ui.backend = &agent.App{}
	ui.cfg.Provider = "claudecode"
	ui.commandsOf, ui.commandsErr = "claudecode", errors.New("not in this test") // no Claude Code is started
	type_ := func(text string) {
		ui.prompt.SetText(text)
		ui.prompt.OnChanged(text)
	}
	shown := func() bool { return ui.commandTray.Visible() }

	type_("/")
	if !shown() {
		t.Fatal("/ shows no command menu")
	}
	ui.commandMenuKey(&fyne.KeyEvent{Name: fyne.KeyEscape})
	if shown() {
		t.Fatal("Escape did not hide the menu")
	}
	type_("")
	type_("/")
	if !shown() {
		t.Fatal("/ after Escape at / and an empty composer shows no command menu")
	}
}

// An Antigravity chat offers 1loop's commands and those agy lists, but no
// sign-in, which agy only has in a terminal.
func TestCommandOptionsAntigravity(t *testing.T) {
	seen := map[string]bool{}
	for _, option := range commandOptions("antigravity", agent.ClaudeInfo{Commands: []agent.ClaudeCommand{{Name: "plan"}, {Name: "usage"}, {Name: "goal"}}}) {
		if seen[option.name] {
			t.Errorf("/%s listed twice", option.name)
		}
		seen[option.name] = true
	}
	for _, name := range []string{"compact", "model", "status", "clear", "goal", "plan", "usage"} {
		if !seen[name] {
			t.Errorf("/%s is missing", name)
		}
	}
	if seen["login"] {
		t.Error("/login is offered but cannot work with Antigravity")
	}
}

func TestSlashCommandsInAntigravityChat(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	ui.backend = &agent.App{}
	ui.cfg.Provider = "antigravity"
	if !ui.commandsHere() {
		t.Fatal("no slash commands in an Antigravity chat")
	}
	if len(ui.current.History) == 0 {
		ui.current.History = []agent.Message{{Role: "user", Content: "hello"}}
	}
	if ui.slashCommand("compact", "") {
		t.Error("/compact is not left to the turn")
	}
	if !ui.slashCommand("login", "") {
		t.Error("/login goes to the model")
	}
}

// The harness that answers may no longer be the open chat's: its error is
// not the other one's, which can still list its commands.
func TestCommandsErrorOfAnotherHarness(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	ui.backend = &agent.App{}
	failed := errors.New("claude is not installed")

	ui.cfg.Provider = "antigravity" // switched while Claude Code was asked
	ui.commandsOf, ui.commandsErr, ui.commandsLoading = "antigravity", nil, true
	ui.commandsAnswered("claudecode", failed)
	if ui.commandsLoading || ui.commandsErr != nil {
		t.Errorf("Antigravity's commands: loading %v, error %v", ui.commandsLoading, ui.commandsErr)
	}

	// Asked by a sent command, without the menu.
	ui.cfg.Provider, ui.commandsOf = "claudecode", "antigravity"
	ui.commandsAnswered("claudecode", failed)
	if ui.commandsOf != "claudecode" || ui.commandsErr != failed {
		t.Errorf("the error is noted for %q: %v", ui.commandsOf, ui.commandsErr)
	}
}
