// SPDX-License-Identifier: MPL-2.0

package extensions

// The other formats of plugins, rewritten as Claude Code's in the staging
// folder: what is installed has one layout, which 1loop's agent and Claude
// Code both read.
//
//	.codex-plugin/plugin.json   Codex
//	.cursor-plugin/plugin.json  Cursor
//	gemini-extension.json       Gemini CLI, Antigravity

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"1loop/internal/core"
)

var (
	claudeManifest   = filepath.Join(".claude-plugin", "plugin.json")
	codexManifest    = filepath.Join(".codex-plugin", "plugin.json")
	cursorManifest   = filepath.Join(".cursor-plugin", "plugin.json")
	geminiManifest   = "gemini-extension.json"
	pluginManifests  = []string{claudeManifest, codexManifest, cursorManifest, geminiManifest}
	marketplaceFiles = []string{
		filepath.Join(".claude-plugin", "marketplace.json"),
		filepath.Join(".agents", "plugins", "marketplace.json"), // Codex
		filepath.Join(".cursor-plugin", "marketplace.json"),
	}
	// mergedHooks is written at the plugin's root when its manifest gives
	// hooks beside, or instead of, hooks/hooks.json. Claude Code does not
	// read it: it merges them itself.
	mergedHooks = ".1loop-hooks.json"
	pluginRoots = strings.NewReplacer("${extensionPath}", "${CLAUDE_PLUGIN_ROOT}", "${CURSOR_PLUGIN_ROOT}", "${CLAUDE_PLUGIN_ROOT}",
		"${PLUGIN_ROOT}", "${CLAUDE_PLUGIN_ROOT}", "${/}", "/")
)

// convertPlugin gives the plugin in dir a Claude Code manifest when it only
// has another format's.
func convertPlugin(dir string) error {
	if fileExists(filepath.Join(dir, claudeManifest)) {
		return nil
	}
	from := ""
	for _, name := range pluginManifests {
		if fileExists(filepath.Join(dir, name)) {
			from = name
			break
		}
	}
	if from == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(dir, from))
	if err != nil {
		return err
	}
	var other map[string]json.RawMessage
	if err := json.Unmarshal(data, &other); err != nil {
		return err
	}
	manifest := map[string]any{}
	for _, key := range []string{"name", "version", "description", "author", "homepage", "repository", "license", "keywords"} {
		if value, set := other[key]; set {
			manifest[key] = value
		}
	}
	var skills []string
	for _, listed := range pathList(other["skills"]) {
		skills = append(skills, "./"+strings.TrimPrefix(path.Clean(filepath.ToSlash(listed)), "./"))
	}
	if len(skills) > 0 {
		manifest["skills"] = skills
	}
	if from == codexManifest && len(other["hooks"]) > 0 { // Claude Code's format
		manifest["hooks"] = other["hooks"]
	}
	raw := other["mcpServers"]
	if file := pathIn(dir, raw); file != "" {
		raw, _ = os.ReadFile(file)
	} else if len(raw) == 0 && from != geminiManifest {
		if raw, _ = os.ReadFile(filepath.Join(dir, "mcp.json")); from != cursorManifest || len(raw) == 0 {
			raw, _ = os.ReadFile(filepath.Join(dir, ".mcp.json"))
		}
	}
	if servers := convertServers(raw, dir); len(servers) > 0 {
		for _, server := range servers {
			if from == geminiManifest && server["url"] != nil && server["type"] == nil {
				server["type"] = "sse" // its "httpUrl" is the other kind
			}
		}
		manifest["mcpServers"] = servers
	}
	return writeManifest(dir, manifest)
}

func writeManifest(dir string, manifest map[string]any) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, ".claude-plugin"), 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, claudeManifest), data, 0o600)
}

// convertServers writes MCP servers with the plugin's folder where Claude
// Code expects it: the others start them in that folder.
func convertServers(data []byte, dir string) map[string]map[string]any {
	servers := map[string]map[string]any{}
	for name, raw := range serverMap(data) {
		var entry map[string]any
		if json.Unmarshal([]byte(pluginRoots.Replace(string(raw))), &entry) != nil {
			continue
		}
		rooted := func(value any) any {
			text, ok := value.(string)
			if !ok || !strings.HasPrefix(text, "./") {
				return value
			}
			file := filepath.Join(dir, filepath.FromSlash(text))
			if _, err := os.Stat(file); err != nil || !core.Within(dir, file) {
				return value
			}
			return "${CLAUDE_PLUGIN_ROOT}/" + strings.TrimPrefix(text, "./")
		}
		if command, set := entry["command"]; set {
			entry["command"] = rooted(command)
		}
		if args, ok := entry["args"].([]any); ok {
			for i := range args {
				args[i] = rooted(args[i])
			}
		}
		if address, set := entry["httpUrl"]; set { // Gemini
			entry["type"], entry["url"] = "http", address
			delete(entry, "httpUrl")
		}
		delete(entry, "cwd")
		servers[name] = entry
	}
	return servers
}

// serverMap reads {"mcpServers": {...}} or the map itself.
func serverMap(data []byte) map[string]json.RawMessage {
	var wrapped struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if json.Unmarshal(data, &wrapped) == nil && len(wrapped.MCPServers) > 0 {
		return wrapped.MCPServers
	}
	servers := map[string]json.RawMessage{}
	json.Unmarshal(data, &servers)
	return servers
}

// pathList reads a manifest field that is a path or a list of paths.
func pathList(raw json.RawMessage) []string {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		if one == "" {
			return nil
		}
		return []string{one}
	}
	var many []string
	json.Unmarshal(raw, &many)
	return many
}

// parts are the values of a manifest field that is a value or a list.
func parts(raw json.RawMessage) []json.RawMessage {
	var many []json.RawMessage
	if json.Unmarshal(raw, &many) == nil {
		return many
	}
	if len(raw) == 0 {
		return nil
	}
	return []json.RawMessage{raw}
}

// mergeHooks writes the plugin's hooks as one file when its manifest gives
// some itself, or names files besides hooks/hooks.json.
func mergeHooks(dir string) error {
	var manifest PluginManifest
	data, err := os.ReadFile(filepath.Join(dir, claudeManifest))
	if err != nil || json.Unmarshal(data, &manifest) != nil || len(manifest.Hooks) == 0 {
		return nil
	}
	usual := filepath.Join(dir, "hooks", "hooks.json")
	if named := pathIn(dir, manifest.Hooks); named != "" && (named == usual || !fileExists(usual)) {
		return nil // one file: read where it is
	}
	type hooks = map[string][]json.RawMessage
	merged := hooks{}
	add := func(events hooks) {
		for event, matchers := range events {
			merged[event] = append(merged[event], matchers...)
		}
	}
	addFile := func(file string) {
		var wrapped struct {
			Hooks hooks `json:"hooks"`
		}
		if data, err := os.ReadFile(file); err == nil && json.Unmarshal(data, &wrapped) == nil {
			add(wrapped.Hooks)
		}
	}
	files := []string{usual}
	for _, part := range parts(manifest.Hooks) {
		if file := pathIn(dir, part); file != "" {
			if !slices.Contains(files, file) {
				files = append(files, file)
			}
			continue
		}
		var wrapped struct {
			Hooks hooks `json:"hooks"`
		}
		var events hooks
		if json.Unmarshal(part, &wrapped) == nil && len(wrapped.Hooks) > 0 {
			add(wrapped.Hooks)
		} else if json.Unmarshal(part, &events) == nil {
			add(events)
		}
	}
	for _, file := range files {
		addFile(file)
	}
	if len(merged) == 0 {
		return nil
	}
	data, err = json.MarshalIndent(map[string]any{"hooks": merged}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, mergedHooks), data, 0o600)
}
