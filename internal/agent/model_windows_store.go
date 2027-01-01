// SPDX-License-Identifier: MPL-2.0

package agent

// The real size of each model's context window, as its catalog lists it
// (vLLM's max_model_len, ChatGPT's context_window, OpenRouter's
// context_length), as Claude Code reports it or as an overflow error says.
// It is kept on disk: a guess from the model's name is only the last resort.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"1loop/internal/core"
)

var loadWindows sync.Once

func windowsPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "1loop", "context-windows.json")
}

// listedCompactKey, after a model's ID, keeps the context size at which its
// catalog says to compact it, next to its window.
const listedCompactKey = "|compact"

// learnWindow records a model's window and saves the list when it changed.
func learnWindow(connection, model string, tokens int) {
	if tokens <= 0 {
		return
	}
	learnWindows(connection, map[string]int{model: tokens})
}

// learnWindows records a batch of model windows and writes context-windows.json
// at most once when any value changed.
func learnWindows(connection string, windows map[string]int) {
	if len(windows) == 0 {
		return
	}
	loadWindows.Do(readWindows)
	learnedMu.Lock()
	changed := false
	for model, tokens := range windows {
		if tokens <= 0 {
			continue
		}
		key := connection + "|" + model
		if learnedWindows[key] != tokens {
			learnedWindows[key] = tokens
			changed = true
		}
	}
	if !changed {
		learnedMu.Unlock()
		return
	}
	data, _ := json.Marshal(learnedWindows)
	learnedMu.Unlock()
	if path := windowsPath(); path != "" {
		core.WriteFileSafely(path, 0600, false, data)
	}
}

func readWindows() {
	path := windowsPath()
	if path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	saved := map[string]int{}
	if json.Unmarshal(data, &saved) != nil {
		return
	}
	learnedMu.Lock()
	for key, tokens := range saved {
		if _, known := learnedWindows[key]; !known && tokens > 0 {
			learnedWindows[key] = tokens
		}
	}
	learnedMu.Unlock()
}

// catalogWindow is the window a model catalog entry announces, 0 if none.
func catalogWindow(row map[string]any) int {
	for _, field := range []string{"max_model_len", "context_window", "context_length", "max_context_length"} {
		if n, ok := row[field].(float64); ok && n > 0 {
			return int(n)
		}
	}
	if top, ok := row["top_provider"].(map[string]any); ok {
		if n, ok := top["context_length"].(float64); ok && n > 0 {
			return int(n)
		}
	}
	return 0
}

// catalogCompact is where ChatGPT's list says to compact a model, its whole
// window if it does not: a limit that is no longer listed must not stay.
func catalogCompact(row map[string]any, window int) int {
	if n, ok := row["auto_compact_token_limit"].(float64); ok && n > 0 {
		return int(n)
	}
	return window
}
