// SPDX-License-Identifier: MPL-2.0

package extensions

// Reading skills and plugins from their folders, as Claude Code lays them out.

import (
	"bufio"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"1loop/internal/core"
)

// ReadSkill reads a skill's SKILL.md front matter:
//
//	---
//	name: pdf
//	description: Extract text and tables from PDF files…
//	---
//
// A skill without a name takes its folder's. The front matter is YAML
// (a description is often a folded "description: >" block); one that is not
// valid YAML is read line by line.
func ReadSkill(dir string) (Skill, bool) {
	file, err := os.Open(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return Skill{}, false
	}
	defer file.Close()
	skill := Skill{Name: filepath.Base(dir), Dir: dir}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	var lines []string
	for line := 0; scanner.Scan() && line < 200; line++ {
		text := strings.TrimRight(scanner.Text(), "\r")
		if line == 0 {
			if strings.TrimSpace(text) != "---" {
				return skill, true
			}
			continue
		}
		if strings.TrimSpace(text) == "---" {
			break
		}
		lines = append(lines, text)
	}
	var front struct{ Name, Description any }
	if yaml.Unmarshal([]byte(strings.Join(lines, "\n")), &front) == nil {
		if name, ok := front.Name.(string); ok && strings.TrimSpace(name) != "" {
			skill.Name = strings.TrimSpace(name)
		}
		if description, ok := front.Description.(string); ok {
			skill.Description = strings.TrimSpace(description)
		}
		return skill, true
	}
	for _, text := range lines {
		key, value, found := strings.Cut(text, ":")
		if !found {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch key {
		case "name":
			if value != "" {
				skill.Name = value
			}
		case "description":
			skill.Description = value
		}
	}
	return skill, true
}

// FindSkills lists the skill folders under root (a SKILL.md in each), the
// deepest first excluded: a skill's own subfolders are its files.
func FindSkills(root string) []Skill { return findSkills(root, nil) }

// findSkills is FindSkills stamping the folders it lists and the SKILL.md
// files it reads.
func findSkills(root string, stamps *core.FileStamps) []Skill {
	var skills []Skill
	filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if entry == nil || entry.IsDir() {
			stamps.Add(path) // before its entries are listed (or that it is missing)
		}
		if err != nil {
			return nil
		}
		if entry.IsDir() && (entry.Name() == ".git" || entry.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if entry.IsDir() || entry.Name() != "SKILL.md" {
			return nil
		}
		dir := filepath.Dir(path)
		stamps.Add(path)
		if skill, ok := ReadSkill(dir); ok {
			skills = append(skills, skill)
		}
		return filepath.SkipDir // the rest of this folder belongs to the skill
	})
	sort.Slice(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
	return skills
}

// PluginManifest is .claude-plugin/plugin.json.
type PluginManifest struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Version     string          `json:"version"`
	Skills      json.RawMessage `json:"skills"`
	MCPServers  json.RawMessage `json:"mcpServers"`
	Hooks       json.RawMessage `json:"hooks"`
}

// PluginContents is what a plugin folder holds.
type PluginContents struct {
	Manifest  PluginManifest
	Skills    []Skill
	MCP       []MCPServer
	HooksFile string   // hooks/hooks.json, or the manifest's
	Hooks     []string // the hook commands, for the confirmation
	Commands  int      // commands/*.md: kept, not offered (no / commands yet)
	Agents    int      // agents/*.md: kept, not offered
}

// IsPlugin tells whether dir holds a plugin, in any format 1loop reads
// (formats.go).
func IsPlugin(dir string) bool {
	return slices.ContainsFunc(pluginManifests, func(name string) bool { return fileExists(filepath.Join(dir, name)) })
}

// empty says that nothing of the plugin is of use here or in Claude Code.
func (contents PluginContents) empty() bool {
	return len(contents.Skills)+len(contents.MCP)+len(contents.Hooks)+contents.Commands+contents.Agents == 0
}

// ReadPlugin reads a plugin folder: its manifest, skills (skills/ and the
// folders the manifest adds), MCP servers (.mcp.json, then the manifest's
// mcpServers) and hooks.
func ReadPlugin(dir string) PluginContents { return readPlugin(dir, nil) }

// readPlugin is ReadPlugin stamping what Enabled keeps of it: the manifest,
// the skills, the MCP servers and the hooks file (not the commands and
// agents it counts).
func readPlugin(dir string, stamps *core.FileStamps) PluginContents {
	var contents PluginContents
	manifest := filepath.Join(dir, ".claude-plugin", "plugin.json")
	stamps.Add(manifest)
	if data, err := os.ReadFile(manifest); err == nil {
		json.Unmarshal(data, &contents.Manifest)
	}
	if contents.Manifest.Name == "" {
		contents.Manifest.Name = filepath.Base(dir)
	}
	contents.Skills = pluginSkills(dir, contents.Manifest.Skills, stamps)
	shared := filepath.Join(dir, ".mcp.json")
	stamps.Add(shared)
	servers, _ := os.ReadFile(shared)
	contents.MCP = parseMCPServers(servers, dir)
	for _, part := range parts(contents.Manifest.MCPServers) {
		if path := pathIn(dir, part); path != "" { // "mcpServers": "./servers.json"
			stamps.Add(path)
			part, _ = os.ReadFile(path)
		}
		for _, server := range parseMCPServers(part, dir) { // a later one replaces its namesake
			contents.MCP = slices.DeleteFunc(contents.MCP, func(known MCPServer) bool { return known.Name == server.Name })
			contents.MCP = append(contents.MCP, server)
		}
	}
	sort.Slice(contents.MCP, func(i, j int) bool { return contents.MCP[i].Name < contents.MCP[j].Name })
	hooks := filepath.Join(dir, "hooks", "hooks.json")
	if merged := filepath.Join(dir, mergedHooks); fileExists(merged) {
		hooks = merged
	} else if path := pathIn(dir, contents.Manifest.Hooks); path != "" {
		hooks = path
	}
	stamps.Add(hooks)
	if data, err := os.ReadFile(hooks); err == nil {
		contents.HooksFile = hooks
		contents.Hooks = hookCommands(data, dir)
	}
	contents.Commands = countMarkdown(filepath.Join(dir, "commands"))
	contents.Agents = countMarkdown(filepath.Join(dir, "agents"))
	return contents
}

// pluginSkills are the skills of skills/ and of the manifest's folders, or
// the plugin's own SKILL.md when it has neither.
func pluginSkills(dir string, listed json.RawMessage, stamps *core.FileStamps) []Skill {
	skills := findSkills(filepath.Join(dir, "skills"), stamps)
	folders := pathList(listed)
	if len(folders) == 0 && !dirExists(filepath.Join(dir, "skills")) {
		folders = []string{"."}
	}
	seen := map[string]bool{}
	for _, skill := range skills {
		seen[skill.Dir] = true
	}
	for _, folder := range folders {
		folder = filepath.Join(dir, filepath.FromSlash(folder))
		if !core.Within(dir, folder) {
			continue
		}
		var more []Skill
		if folder == filepath.Clean(dir) { // the root: its own SKILL.md only, not a walk through all its files
			stamps.Add(filepath.Join(folder, "SKILL.md"))
			if skill, ok := ReadSkill(folder); ok {
				more = []Skill{skill}
			}
		} else {
			more = findSkills(folder, stamps)
		}
		for _, skill := range more {
			if !seen[skill.Dir] {
				seen[skill.Dir] = true
				skills = append(skills, skill)
			}
		}
	}
	sort.SliceStable(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
	return skills
}

// pathIn is a manifest field naming a file of the plugin ("./hooks.json"),
// "" when it holds the value itself.
func pathIn(dir string, raw json.RawMessage) string {
	var path string
	if json.Unmarshal(raw, &path) != nil || path == "" {
		return ""
	}
	full := filepath.Join(dir, filepath.FromSlash(path))
	if !core.Within(dir, full) {
		return ""
	}
	return full
}

// parseMCPServers reads {"mcpServers": {...}} or the map itself, with the
// plugin's folder for ${CLAUDE_PLUGIN_ROOT}, in the text and in the
// environment.
func parseMCPServers(data []byte, root string) []MCPServer {
	var out []MCPServer
	for name, raw := range serverMap(data) {
		var entry struct {
			Type    string            `json:"type"`
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		}
		if json.Unmarshal(raw, &entry) != nil {
			continue
		}
		server := MCPServer{Name: name, Command: expandRoot(entry.Command, root), URL: entry.URL, Headers: entry.Headers, Env: map[string]string{}}
		for _, arg := range entry.Args {
			server.Args = append(server.Args, expandRoot(arg, root))
		}
		for key, value := range entry.Env {
			server.Env[key] = expandRoot(value, root)
		}
		if _, set := server.Env["CLAUDE_PLUGIN_ROOT"]; !set && root != "" {
			server.Env["CLAUDE_PLUGIN_ROOT"] = root // as Claude Code gives it: servers find their files with it
		}
		switch {
		case server.Command != "":
			server.Type = "stdio"
		case entry.URL != "" && entry.Type != "sse":
			server.Type = "http"
		default:
			continue // SSE-only servers are not supported
		}
		out = append(out, server)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func expandRoot(value, root string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, "${CLAUDE_PLUGIN_ROOT}", root), "$CLAUDE_PLUGIN_ROOT", root)
}

// hookCommands lists a hooks file's commands, for the confirmation.
func hookCommands(data []byte, root string) []string {
	var file struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if json.Unmarshal(data, &file) != nil {
		return nil
	}
	var commands []string
	events := make([]string, 0, len(file.Hooks))
	for event := range file.Hooks {
		events = append(events, event)
	}
	sort.Strings(events)
	for _, event := range events {
		for _, matcher := range file.Hooks[event] {
			for _, hook := range matcher.Hooks {
				if strings.TrimSpace(hook.Command) != "" {
					commands = append(commands, event+": "+expandRoot(hook.Command, root))
				}
			}
		}
	}
	return commands
}

func countMarkdown(dir string) int {
	entries, _ := os.ReadDir(dir)
	count := 0
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".md") {
			count++
		}
	}
	return count
}
