// SPDX-License-Identifier: MPL-2.0

package agent

// Slash commands in an Antigravity conversation. agy runs a command only at
// the very start of the prompt, so what 1loop adds to a turn goes after it.
// It offers fewer of them to an agent profile than to its own agent: with
// 1loop's profiles (antigravity.go) there is no /compact, and agy would send
// the word to the model. 1loop compacts the conversation itself then.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// agyCommand is the slash command a message is, "" for none.
func agyCommand(message Message) (name, args string) {
	name, args, _ = SlashCommand(message.Content)
	return name, args
}

// agyAlone tells a command agy knows only when nothing else is in the
// prompt: /usage, which it answers without asking the model.
func agyAlone(message Message) bool {
	name, args := agyCommand(message)
	return name == "usage" && args == ""
}

var agyCommandWord = regexp.MustCompile(`(^|\s)(/[A-Za-z][\w:-]*)(\s|$)`)

// quoteAgyCommands quotes the commands of an earlier message told again as
// context: agy also takes "/plan" in the middle of a prompt as an order.
func quoteAgyCommands(text string) string {
	for range 2 { // the second time for commands side by side
		text = agyCommandWord.ReplaceAllString(text, "$1`$2`$3")
	}
	return text
}

// runAntigravity runs one task in Antigravity, or compacts the conversation
// when the prompt is /compact. One queued behind a task waits for its end.
func (backend *App) runAntigravity(ctx context.Context, cfg Config, history []Message, inboxValue Inbox, emit emitter) error {
	if len(history) == 0 {
		return fmt.Errorf("Nothing to send")
	}
	if name, focus := agyCommand(history[len(history)-1]); name == "compact" && cfg.Assistant == nil {
		return backend.compactAgy(ctx, cfg, history[:len(history)-1], focus, emit)
	}
	var queued *Message
	held := func(message Message) bool {
		if name, _ := agyCommand(message); name != "compact" || cfg.Assistant != nil {
			return false
		}
		queued = &message
		return true
	}
	inbox := inboxValue
	if inboxValue.Next != nil {
		inbox.Next = func() (Message, bool) {
			if queued != nil {
				return Message{}, false // the task ends here: compact first
			}
			next, ok := inboxValue.Next()
			if ok && held(next) {
				return Message{}, false
			}
			return next, ok
		}
	}
	if inboxValue.Steer != nil {
		inbox.Steer = func() (out []Message) {
			for _, message := range inboxValue.Steer() {
				if !held(message) {
					out = append(out, message)
				}
			}
			return out
		}
	}
	after := cfg // with the session this task opened
	err := backend.runAntigravityACP(ctx, cfg, history, inbox, func(event string, value any) {
		switch event {
		case "history":
			history = value.([]Message)
		case "session":
			after.SetClaudeSession(value.(string))
		case "session_synced":
			after.Recall = nil // the session has seen everything
		}
		emit(event, value)
	})
	if err != nil || queued == nil {
		return err
	}
	emit("injected", *queued)
	_, focus := agyCommand(*queued)
	return backend.compactAgy(ctx, after, history, focus, emit)
}

// compactAgy is /compact: the conversation's own session writes the summary,
// then is left, and the next message opens a new one that starts from it.
func (backend *App) compactAgy(ctx context.Context, cfg Config, history []Message, focus string, emit emitter) error {
	if cfg.Compaction == nil {
		cfg.Compaction = &CompactionState{}
	}
	closeAgyProcess(cfg.ContextKey) // two processes must not share the session
	kept, err := backend.CompactNow(ctx, cfg, history, focus, emit)
	if err != nil {
		return err
	}
	emit("history", kept)
	emit("session_reset", nil)
	emit("context_note", CompactedNote(cfg.Compaction))
	return nil
}

// agySummary asks agy to sum the conversation up. Its session holds it, but
// for what another model did since; without one, it reads rounds.
func agySummary(ctx context.Context, cfg Config, rounds []Message, prompt string) (string, error) {
	if HarnessSession(cfg) == "" {
		prompt += "\n\nConversation:\n" + quoteAgyCommands(levelText(rounds, LevelEverything, ModelContextWindow(cfg)))
	} else if cfg.Recall != nil {
		items, err := cfg.Recall(ctx)
		if err != nil {
			return "", err
		}
		if end := len(items) - 1; HarnessMark(cfg) > 0 && HarnessMark(cfg) < end { // the last one is /compact itself
			prompt += "\n\nExchanges since your last turn:\n" + quoteAgyCommands(itemsText(items[HarnessMark(cfg):end]))
		}
	}
	return agyHandoffNote(ctx, cfg, prompt)
}

// HarnessCommands asks the harness of conn, Claude Code or Antigravity,
// which slash commands it accepts in dir. No request reaches a model.
// CachedClaudeInfo then has the answer.
func (backend *App) HarnessCommands(ctx context.Context, conn Connection, dir string) (ClaudeInfo, error) {
	if conn.Provider != "antigravity" {
		return backend.ClaudeInfo(ctx, conn, dir)
	}
	commands, err := agyCommands(ctx, dir)
	if err != nil {
		return ClaudeInfo{}, err
	}
	info := ClaudeInfo{Commands: commands, loaded: time.Now()}
	backend.keepClaudeInfo(conn, dir, info)
	return info, nil
}

// agyCommands opens an agy session as a chat's, reads the commands it lists
// and leaves it: agy keeps no conversation without a prompt.
func agyCommands(ctx context.Context, dir string) ([]ClaudeCommand, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	profile := agyProfileLocal
	if dir == "" {
		dir, profile = os.TempDir(), agyProfileRemote
	}
	args, err := agyIsolatedArgs(profile)
	if err != nil {
		return nil, err
	}
	cmd, err := agyACPCommand(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	conn, err := startACPConn(ctx, cmd)
	if err != nil {
		return nil, err
	}
	defer conn.close(false)
	if _, err := conn.call(ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
		"clientInfo":         map[string]any{"name": "1loop", "version": "1"},
	}); err != nil {
		return nil, err
	}
	if _, err := conn.call(ctx, "session/new", map[string]any{"cwd": dir, "mcpServers": []map[string]any{}}); err != nil {
		return nil, err
	}
	select { // they come right after the session; an older agy lists none
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(5 * time.Second):
		return nil, nil
	case commands := <-conn.commands:
		return commands, nil
	}
}

// agyListedCommands reads the commands out of the notification that lists
// them.
func agyListedCommands(message acpMessage) ([]ClaudeCommand, bool) {
	const kind = "available_commands_update"
	if !bytes.Contains(message.Params, []byte(kind)) {
		return nil, false
	}
	var envelope struct {
		Update struct {
			SessionUpdate     string `json:"sessionUpdate"`
			AvailableCommands []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
				Input       *struct {
					Hint string `json:"hint"`
				} `json:"input"`
			} `json:"availableCommands"`
		} `json:"update"`
	}
	if json.Unmarshal(message.Params, &envelope) != nil || envelope.Update.SessionUpdate != kind {
		return nil, false
	}
	commands := []ClaudeCommand{}
	for _, listed := range envelope.Update.AvailableCommands {
		command := ClaudeCommand{Name: strings.TrimPrefix(listed.Name, "/"), Description: listed.Description}
		if listed.Input != nil {
			command.ArgumentHint = listed.Input.Hint
		}
		commands = append(commands, command)
	}
	return commands, true
}
