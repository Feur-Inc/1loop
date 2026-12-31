// SPDX-License-Identifier: MPL-2.0

package agent

// What a background task is called where the user sees it: the title the
// agent gave it (shell's title, the description of Claude Code's Bash,
// Antigravity's toolSummary), else what its command does, in one line. The
// whole command is in the task's own tab.

import (
	"cmp"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// taskTitleMost bounds a title, in characters: it is a name, not a text.
const taskTitleMost = 80

// TaskTitle names a task, never with an empty line.
func TaskTitle(title, command string) string {
	title = oneLine(title)
	if title == "" || title == oneLine(command) { // a harness repeats the command when the model described nothing
		title = CommandTitle(command)
	}
	if runes := []rune(title); len(runes) > taskTitleMost {
		title = strings.TrimSpace(string(runes[:taskTitleMost-1])) + "…"
	}
	if title == "" {
		return "Background task"
	}
	return title
}

// oneLine is text the model wrote as a line may show it: a control character
// or a direction mark would break or disguise it.
func oneLine(text string) string { return todoText(text) }

// Name is the task's title; one listed by an older server has none.
func (info BackgroundTaskInfo) Name() string {
	if info.Described {
		return TaskTitle(cmp.Or(info.Title, info.Command), "")
	}
	return TaskTitle(info.Title, info.Command)
}

// commandPrelude is what a command starts with before the part that says
// what it does: where it runs, variables, options of the shell, a time limit.
var commandPrelude = regexp.MustCompile(`^(?:` +
	`#[^\n]*\n` +
	`|cd\s+(?:"[^"\n]*"|'[^'\n]*'|[^\s;&|]+)\s*(?:&&|;|\n)` +
	`|set\s+[-+][^;&\n]*(?:&&|;|\n)` +
	`|(?:export\s+)?[A-Za-z_]\w*=(?:"[^"\n]*"|'[^'\n]*'|[^\s;&|"'$(` + "`" + `]*)(?:\s*(?:&&|;|\n)|\s)` +
	`|(?:sudo|time|nohup|env)\s+` +
	`|timeout\s+(?:-\S+\s+)*\d\S*\s+` +
	`)\s*`)

// CommandTitle is a command in one line, by what it does: agents start
// nearly all of them with the same "cd ~/project &&".
func CommandTitle(command string) string {
	rest := strings.TrimSpace(command)
	for {
		cut := strings.TrimSpace(rest[len(commandPrelude.FindString(rest)):])
		if cut == rest || cut == "" {
			break
		}
		rest = cut
	}
	first, _, more := strings.Cut(rest, "\n")
	first = oneLine(first)
	if more {
		first += " …"
	}
	return first
}

// BackgroundTitle is the title of a shell call that runs in the background,
// from its arguments; ok is false for any other call.
func BackgroundTitle(args string) (title string, ok bool) {
	var call struct {
		Command string `json:"command"`
		Title   string `json:"title"`
		Detach  bool   `json:"run_in_background"`
	}
	if json.Unmarshal([]byte(args), &call) != nil || !call.Detach || strings.TrimSpace(call.Command) == "" {
		return "", false
	}
	return TaskTitle(call.Title, call.Command), true
}

// shellArgs are a harness's own command as the arguments of 1loop's shell,
// titled only when it runs in the background.
func shellArgs(command, title string, background bool) string {
	args := map[string]any{"command": command}
	if background {
		args["run_in_background"] = true
		if title = oneLine(title); title != "" {
			args["title"] = title
		}
	}
	encoded, _ := json.Marshal(args)
	return string(encoded)
}

// unquoted is a text agy may give with quotes of its own around it.
func unquoted(text string) string {
	if plain, err := strconv.Unquote(strings.TrimSpace(text)); err == nil {
		return plain
	}
	return text
}
