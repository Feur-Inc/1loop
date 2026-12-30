// SPDX-License-Identifier: MPL-2.0

package extensions

// Installing from GitHub in two steps: Prepare downloads the repository into
// a staging folder and says what installing it would do (the confirmation);
// Install then copies what the user kept. Nothing runs during either.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"1loop/internal/core"
	"1loop/internal/platform"
)

// Plan is what installing a repository would do.
type Plan struct {
	ID       string        `json:"id"`
	Repo     string        `json:"repo"`
	Kind     string        `json:"kind"` // "skills", "plugin", "marketplace", or "agent": nothing 1loop can read (agent_install.go)
	Skills   []PlanSkill   `json:"skills"`
	Plugins  []PlanPlugin  `json:"plugins"`
	Folders  []string      `json:"folders"`  // written or replaced
	Commands []string      `json:"commands"` // what may run on this computer
	Risks    []string      `json:"risks"`
	Notes    []string      `json:"notes"`
	Size     int64         `json:"size"`
	staged   string        // the extracted repository
	folder   string        // the installer agent's, for PrepareFolder
	sources  []stagedSkill // where each planned item comes from
	created  time.Time
}

// PlanSkill is a skill installed on its own.
type PlanSkill struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Folder      string   `json:"folder"`
	Scripts     []string `json:"scripts"`
	Replaces    bool     `json:"replaces"` // an installed skill has its name
}

// PlanPlugin is a plugin, with what it brings.
type PlanPlugin struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Version     string    `json:"version,omitempty"`
	Folder      string    `json:"folder"`
	Skills      []string  `json:"skills"`
	MCP         []PlanMCP `json:"mcp"`
	Hooks       []string  `json:"hooks"`
	Scripts     []string  `json:"scripts"`
	Commands    int       `json:"commands"`
	Agents      int       `json:"agents"`
	Replaces    bool      `json:"replaces"`
}

// PlanMCP is an MCP server a plugin starts or reaches.
type PlanMCP struct {
	Name string `json:"name"`
	Run  string `json:"run"` // the command line, or the address
}

type stagedSkill struct {
	kind, id, dir string
	packages      bool // its Node.js packages are to be installed (npm ci)
}

var (
	plansMu sync.Mutex
	plans   = map[string]*Plan{}
)

const maxDownload = 512 << 20 // a repository or a package, unpacked

// Prepare downloads a repository and plans its installation. A repository
// that holds nothing 1loop can read gets a plan too, of the kind "agent".
func Prepare(ctx context.Context, repo string) (*Plan, error) {
	if !validRepo(repo) {
		return nil, fmt.Errorf("Not a GitHub repository: %s", repo)
	}
	return prepare(ctx, repo, "", func(dir string) (int64, error) { return downloadRepo(ctx, repo, dir) })
}

// PrepareFolder plans the installation of a folder of this computer, as
// the installer agent leaves it. repo is the repository it was made from.
// The folder is copied first: what is approved is what gets installed.
// Nothing is downloaded, since the user has not agreed to anything yet: a
// marketplace in the folder is not read.
func PrepareFolder(ctx context.Context, folder, repo string) (*Plan, error) {
	if !validRepo(repo) {
		return nil, fmt.Errorf("Not a GitHub repository: %s", repo)
	}
	plan, err := prepare(ctx, repo, folder, func(dir string) (int64, error) {
		size, files := treeSize(folder)
		if size > maxDownload || files > maxFiles {
			return 0, fmt.Errorf("%s is too big (%d MB, %d files)", folder, size>>20, files)
		}
		return size, copyTree(folder, dir)
	})
	if err == nil && plan.Kind == "agent" {
		Discard(plan.ID)
		return nil, fmt.Errorf("%s holds nothing 1loop can read: %s", folder, strings.Join(plan.Notes, "; "))
	}
	return plan, err
}

func prepare(ctx context.Context, repo, folder string, fill func(dir string) (int64, error)) (*Plan, error) {
	cleanStaging()
	plan := &Plan{ID: core.Identifier()[:16], Repo: repo, folder: folder, created: time.Now(), Skills: []PlanSkill{}, Plugins: []PlanPlugin{}, Notes: []string{}}
	plan.staged = filepath.Join(Dir(), "staging", plan.ID)
	size, err := fill(plan.staged)
	if err != nil {
		plan.clean()
		return nil, err
	}
	plan.Size = size
	registry, _ := Load()
	plan.read(ctx, registry)
	if err := ctx.Err(); err != nil {
		plan.clean()
		return nil, err
	}
	if len(plan.Skills) == 0 && len(plan.Plugins) == 0 {
		plan.clean()
		plan.Kind = "agent"
	} else {
		plan.explain()
	}
	plansMu.Lock()
	plans[plan.ID] = plan
	plansMu.Unlock()
	return plan, nil
}

// read finds what the staged files hold: a marketplace, else a plugin,
// else skills. When a marketplace's plugins could not be had, the
// repository itself is not offered in their place: it is often their
// source code, which does not run as it is.
func (plan *Plan) read(ctx context.Context, registry Registry) {
	root := plan.staged
	markets := marketplaceFiles
	if plan.folder != "" {
		markets = nil
	}
	for _, name := range markets {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			continue
		}
		plan.Kind = "marketplace"
		failed := plan.addMarketplace(ctx, root, name, data, registry)
		if len(plan.Plugins) > 0 || failed {
			return
		}
	}
	if IsPlugin(root) {
		plan.Kind = "plugin"
		if err := finishPlugin(root); err != nil {
			plan.Notes = append(plan.Notes, "Its plugin manifest cannot be read: "+err.Error())
		} else if plan.addPlugin(plan.Repo, root, registry) {
			return
		} else {
			plan.Notes = append(plan.Notes, "Its plugin has no skill, MCP server or hook where its manifest says")
		}
	}
	plan.Kind = "skills"
	for _, skill := range distinctSkills(root, FindSkills(root)) {
		folder := filepath.Join(Dir(), "skills", safeName(skill.Name))
		replaces := false
		for _, installed := range registry.Skills {
			replaces = replaces || installed.Name == skill.Name || sameFolder(installed.Dir, folder)
		}
		plan.Skills = append(plan.Skills, PlanSkill{Name: skill.Name, Description: skill.Description, Folder: folder, Scripts: scripts(skill.Dir), Replaces: replaces})
		plan.sources = append(plan.sources, stagedSkill{kind: "skill", id: skill.Name, dir: skill.Dir})
	}
	if len(plan.Skills) == 0 && len(plan.Notes) == 0 {
		plan.Notes = append(plan.Notes, "It holds no skill (a SKILL.md), no plugin (a plugin.json) and no marketplace (a marketplace.json)")
	}
}

// distinctSkills keeps one skill per name, or rather per folder it would be
// installed in: repositories copy theirs for each agent (.claude/skills,
// .cursor/skills…). The one in no hidden
// folder is kept, else the least deep.
func distinctSkills(root string, skills []Skill) []Skill {
	rank := func(skill Skill) int {
		rel, _ := filepath.Rel(root, skill.Dir)
		rel = "/" + filepath.ToSlash(rel)
		return strings.Count(rel, "/.")*100 + strings.Count(rel, "/")
	}
	kept := []Skill{}
	at := map[string]int{}
	for _, skill := range skills {
		folder := strings.ToLower(safeName(skill.Name))
		if i, known := at[folder]; !known {
			at[folder] = len(kept)
			kept = append(kept, skill)
		} else if rank(skill) < rank(kept[i]) {
			kept[i] = skill
		}
	}
	return kept
}

// finishPlugin gives a staged plugin the layout that is installed.
func finishPlugin(dir string) error {
	if err := convertPlugin(dir); err != nil {
		return err
	}
	return mergeHooks(dir)
}

// stagedSuffixes are the folders of a plan: the repository, what its
// marketplace names elsewhere, and the plugins put together.
var stagedSuffixes = []string{"", "-deps", "-plugins"}

// clean removes the plan's downloads.
func (plan *Plan) clean() {
	for _, suffix := range stagedSuffixes {
		os.RemoveAll(plan.staged + suffix)
	}
}

// take gives a plan out and forgets it.
func take(id string) *Plan {
	plansMu.Lock()
	defer plansMu.Unlock()
	plan := plans[id]
	delete(plans, id)
	return plan
}

// Discard forgets a plan that is not installed.
func Discard(id string) {
	if plan := take(id); plan != nil {
		plan.clean()
	}
}

// addPlugin plans the plugin in dir; false when it holds nothing of use.
func (plan *Plan) addPlugin(id, dir string, registry Registry) bool {
	contents := ReadPlugin(dir)
	if contents.empty() {
		return false
	}
	planned := PlanPlugin{ID: id, Name: contents.Manifest.Name, Description: contents.Manifest.Description, Version: contents.Manifest.Version,
		Folder: filepath.Join(Dir(), "plugins", safeName(id)), Skills: []string{}, MCP: []PlanMCP{}, Hooks: contents.Hooks,
		Scripts: scripts(dir), Commands: contents.Commands, Agents: contents.Agents}
	if planned.Hooks == nil {
		planned.Hooks = []string{}
	}
	final := planned.Folder
	for _, skill := range contents.Skills {
		planned.Skills = append(planned.Skills, skill.Name)
	}
	for _, server := range contents.MCP {
		run := server.URL
		if server.Type == "stdio" {
			run = strings.TrimSpace(server.Command + " " + strings.Join(server.Args, " "))
		}
		// Shown with the folder it will have once installed.
		planned.MCP = append(planned.MCP, PlanMCP{Name: server.Name, Run: strings.ReplaceAll(run, dir, final)})
	}
	for i, hook := range planned.Hooks {
		planned.Hooks[i] = strings.ReplaceAll(hook, dir, final)
	}
	for _, installed := range registry.Plugins {
		planned.Replaces = planned.Replaces || installed.ID == id || sameFolder(installed.Dir, final)
	}
	plan.Plugins = append(plan.Plugins, planned)
	plan.sources = append(plan.sources, stagedSkill{kind: "plugin", id: id, dir: dir, packages: needsPackages(dir, contents)})
	return true
}

// addMarketplace plans a marketplace's plugins: those in the repository
// itself, and those kept elsewhere (sources.go). failed says that some of
// these could not be had; the notes say why.
func (plan *Plan) addMarketplace(ctx context.Context, root, name string, data []byte, registry Registry) (failed bool) {
	var market struct {
		Metadata struct {
			PluginRoot string `json:"pluginRoot"`
		} `json:"metadata"`
		Plugins []marketEntry `json:"plugins"`
	}
	if err := json.Unmarshal(data, &market); err != nil {
		plan.Notes = append(plan.Notes, "Its "+filepath.ToSlash(name)+" cannot be read: "+err.Error())
		return false
	}
	var remote []pluginSource
	for _, entry := range market.Plugins {
		if _, inside := entry.path(market.Metadata.PluginRoot); !inside {
			remote = append(remote, entry.remote())
		}
	}
	results := fetchSources(ctx, remote, plan.staged+"-deps")
	problems := map[string][]string{} // by reason
	var reasons []string
	problem := func(entry marketEntry, reason string) {
		if problems[reason] == nil {
			reasons = append(reasons, reason)
		}
		problems[reason] = append(problems[reason], entry.Name)
	}
	folders := map[string]bool{}
	for _, entry := range market.Plugins {
		id := plan.Repo + ":" + entry.Name
		folder := strings.ToLower(safeName(id))
		if folders[folder] {
			problem(entry, "another plugin of this marketplace has its name")
			continue
		}
		folders[folder] = true
		dir, alone := "", false
		if path, inside := entry.path(market.Metadata.PluginRoot); inside {
			dir = filepath.Join(root, filepath.FromSlash(path))
			if !core.Within(root, dir) || !dirExists(dir) {
				problem(entry, "its folder is not in the repository")
				continue
			}
		} else {
			source := entry.remote()
			result := results[source.key()]
			if result.err != nil {
				failed = true
				problem(entry, result.err.Error())
				continue
			}
			dir, alone = result.dir, result.uses == 1
			if source.Source == "archive" {
				dir = topFolder(dir)
			}
			if source.Path != "" {
				dir = filepath.Join(dir, filepath.FromSlash(source.Path))
			}
			if !core.Within(result.dir, dir) || !dirExists(dir) {
				failed = true
				problem(entry, "its folder is not where the marketplace says")
				continue
			}
		}
		// Each plugin gets a folder of its own: several may share the
		// repository's root and pick their skills in it.
		assembled := filepath.Join(plan.staged+"-plugins", safeName(id))
		if err := assemble(entry, dir, assembled, dir == filepath.Clean(root), alone); err != nil {
			problem(entry, err.Error())
			continue
		}
		before := len(plan.Plugins)
		if !plan.addPlugin(id, assembled, registry) {
			problem(entry, "it has no skill, MCP server or hook 1loop can read")
			continue
		}
		added := &plan.Plugins[before]
		if added.Name == filepath.Base(assembled) && entry.Name != "" {
			added.Name = entry.Name
		}
		if added.Description == "" {
			added.Description = entry.Description
		}
		if added.Version == "" {
			added.Version = entry.Version
		}
	}
	for _, reason := range reasons {
		names, more := problems[reason], ""
		if len(names) > 8 {
			names, more = names[:8], fmt.Sprintf(" and %d more", len(names)-8)
		}
		plan.Notes = append(plan.Notes, "Not offered: "+strings.Join(names, ", ")+more+" ("+reason+")")
	}
	return failed
}

// path is where the entry's plugin is in the marketplace's repository;
// false when it is kept elsewhere.
func (entry marketEntry) path(pluginRoot string) (string, bool) {
	var path string
	if json.Unmarshal(entry.Source, &path) == nil {
		if pluginRoot != "" && path != "." && !strings.Contains(path, "/") { // a bare name
			path = strings.TrimSuffix(pluginRoot, "/") + "/" + path
		}
		return path, true
	}
	if source := entry.remote(); source.Source == "local" { // Codex
		return source.Path, true
	}
	return "", false
}

func (entry marketEntry) remote() (source pluginSource) {
	json.Unmarshal(entry.Source, &source)
	return source
}

// marketEntry is a plugin of a marketplace.json. Besides its source, it may
// list its own parts (with "strict": false, a plugin without plugin.json).
type marketEntry struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Version     string          `json:"version"`
	Source      json.RawMessage `json:"source"`
	Skills      json.RawMessage `json:"skills"`
	Commands    json.RawMessage `json:"commands"`
	Agents      json.RawMessage `json:"agents"`
	Hooks       json.RawMessage `json:"hooks"`
	MCPServers  json.RawMessage `json:"mcpServers"`
}

// assemble builds a marketplace plugin's folder: its source folder, or
// the parts the entry lists, with a plugin.json saying what it is. shared
// says that source is the whole marketplace, where the entry picks its
// parts; those it lists for a plugin of its own add to that plugin's. alone
// lets source be moved rather than copied.
func assemble(entry marketEntry, source, target string, shared, alone bool) error {
	lists := len(pathList(entry.Skills))+len(pathList(entry.Commands))+len(pathList(entry.Agents)) > 0 && (shared || !IsPlugin(source))
	if !lists {
		if err := placeTree(source, target, alone); err != nil {
			return err
		}
		if err := convertPlugin(target); err != nil {
			return err
		}
	}
	copyListed := func(raw json.RawMessage, into string) error {
		for _, path := range pathList(raw) {
			from, err := core.WorkspacePath(source, filepath.Join(source, filepath.FromSlash(strings.TrimPrefix(path, "./"))))
			if err != nil {
				continue
			}
			info, err := os.Stat(from)
			if err != nil {
				continue
			}
			to := filepath.Join(target, into, filepath.Base(from))
			if info.IsDir() {
				if err := copyTree(from, to); err != nil {
					return err
				}
			} else if data, err := os.ReadFile(from); err == nil {
				os.MkdirAll(filepath.Dir(to), 0o700)
				if err := os.WriteFile(to, data, privateMode(info)); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if lists {
		for _, part := range []struct {
			raw  json.RawMessage
			into string
		}{{entry.Skills, "skills"}, {entry.Commands, "commands"}, {entry.Agents, "agents"}} {
			if err := copyListed(part.raw, part.into); err != nil {
				return err
			}
		}
	}
	manifest, declared := map[string]any{}, map[string]json.RawMessage{}
	if data, err := os.ReadFile(filepath.Join(target, claudeManifest)); err == nil {
		json.Unmarshal(data, &manifest)
		json.Unmarshal(data, &declared)
	}
	for key, value := range map[string]string{"name": entry.Name, "description": entry.Description, "version": entry.Version} {
		if _, set := manifest[key]; !set && value != "" {
			manifest[key] = value
		}
	}
	for key, raw := range map[string]json.RawMessage{"hooks": entry.Hooks, "mcpServers": entry.MCPServers} {
		var path string
		if len(raw) == 0 {
			continue
		}
		if json.Unmarshal(raw, &path) == nil && lists {
			// A file of the source: copied beside the manifest.
			from, err := core.WorkspacePath(source, filepath.Join(source, filepath.FromSlash(strings.TrimPrefix(path, "./"))))
			if err != nil || !fileExists(from) {
				continue
			}
			data, err := os.ReadFile(from)
			if err != nil {
				continue
			}
			name := key + "-" + filepath.Base(from)
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(target, name), data, 0o600); err != nil {
				return err
			}
			manifest[key] = "./" + name
			continue
		}
		manifest[key] = raw
		if own, set := declared[key]; set { // besides the plugin's own
			manifest[key] = append(parts(own), parts(raw)...)
		}
	}
	if !lists && len(pathList(entry.Skills)) > 0 {
		manifest["skills"] = append(pathList(declared["skills"]), pathList(entry.Skills)...)
	}
	if err := writeManifest(target, manifest); err != nil {
		return err
	}
	return mergeHooks(target)
}

// explain lists the folders, commands and risks for the confirmation.
func (plan *Plan) explain() {
	plan.Folders = []string{}
	plan.Commands = []string{}
	plan.Risks = []string{}
	for _, skill := range plan.Skills {
		plan.Folders = append(plan.Folders, skill.Folder)
	}
	var hooks, mcp, scriptCount, commands, agents int
	for _, plugin := range plan.Plugins {
		plan.Folders = append(plan.Folders, plugin.Folder)
		for _, server := range plugin.MCP {
			plan.Commands = append(plan.Commands, "MCP server "+server.Name+": "+server.Run)
			mcp++
		}
		for _, hook := range plugin.Hooks {
			plan.Commands = append(plan.Commands, "Hook "+hook)
			hooks++
		}
		if source := plan.sources[slices.IndexFunc(plan.sources, func(source stagedSkill) bool { return source.id == plugin.ID })]; source.packages {
			if _, err := exec.LookPath("npm"); err != nil {
				plan.Notes = append(plan.Notes, plugin.Name+" needs Node.js packages, and npm is not installed: install Node.js first, or its MCP servers and hooks may not start.")
			} else {
				plan.Commands = append(plan.Commands, "npm "+strings.Join(npmInstall, " ")+" (the packages of "+plugin.Name+")")
			}
		}
		scriptCount += len(plugin.Scripts)
		commands += plugin.Commands
		agents += plugin.Agents
	}
	for _, skill := range plan.Skills {
		scriptCount += len(skill.Scripts)
	}
	plan.Folders = append(plan.Folders, registryPath())
	plan.Risks = append(plan.Risks, "It comes from github.com/"+plan.Repo+", which 1loop does not review. Install only what you trust.")
	if mcp > 0 {
		plan.Risks = append(plan.Risks, fmt.Sprintf("%s start on this computer, with your account's rights, as soon as the agent can use them.", core.Plural(mcp, "MCP server")))
	}
	if hooks > 0 {
		plan.Risks = append(plan.Risks, fmt.Sprintf("%s run automatically around the agent's tools and messages, without asking.", core.Plural(hooks, "hook command")))
	}
	if scriptCount > 0 {
		plan.Risks = append(plan.Risks, fmt.Sprintf("It includes %s the model may run through the shell, with your approval like any command.", core.Plural(scriptCount, "script")))
	}
	plan.Risks = append(plan.Risks, "Skills are instructions the model follows: they can steer what it does in your projects.")
	if commands+agents > 0 {
		plan.Notes = append(plan.Notes, fmt.Sprintf("%s and %s are kept but not offered in 1loop (no / commands yet); Claude Code sessions can use them.", core.Plural(commands, "command"), core.Plural(agents, "agent")))
	}
	for _, skill := range plan.Skills {
		if skill.Replaces {
			plan.Notes = append(plan.Notes, "The installed skill "+skill.Name+" is replaced.")
		}
	}
	for _, plugin := range plan.Plugins {
		if plugin.Replaces {
			plan.Notes = append(plan.Notes, "The installed plugin "+plugin.Name+" is replaced.")
		}
	}
}

// npmInstall gets a plugin's Node.js packages, those of its lockfile, as
// Claude Code does: without running any of their scripts.
var npmInstall = []string{"ci", "--omit=dev", "--ignore-scripts", "--no-audit", "--no-fund"}

// needsPackages says that what the plugin runs may need the packages its
// lockfile names, which it does not bring.
func needsPackages(dir string, contents PluginContents) bool {
	local := slices.ContainsFunc(contents.MCP, func(server MCPServer) bool { return server.Type == "stdio" })
	if !local && len(contents.Hooks) == 0 || dirExists(filepath.Join(dir, "node_modules")) {
		return false
	}
	if !fileExists(filepath.Join(dir, "package-lock.json")) && !fileExists(filepath.Join(dir, "npm-shrinkwrap.json")) {
		return false
	}
	var manifest struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	return err == nil && json.Unmarshal(data, &manifest) == nil && len(manifest.Dependencies) > 0
}

func installPackages(ctx context.Context, dir string) error {
	npm, err := exec.LookPath("npm")
	if err != nil {
		return errors.New("npm is not installed (it comes with Node.js)")
	}
	os.Remove(filepath.Join(dir, ".npmrc")) // the user's settings, not the plugin's: they can name programs to run
	command := exec.CommandContext(ctx, npm, npmInstall...)
	command.Dir = dir
	platform.PrepareProcess(command)
	command.Cancel = func() error { return platform.KillProcessTree(command) }
	command.WaitDelay = 5 * time.Second
	if out, err := command.CombinedOutput(); err != nil {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		return fmt.Errorf("npm: %w: %s", err, strings.Join(lines[:min(3, len(lines))], " "))
	}
	return nil
}

// ErrIncomplete is an extension that is installed, but lacks something.
var ErrIncomplete = errors.New("Installed, but not complete")

// Install copies the planned skills and plugins the user kept (all of
// them when keep is empty), then forgets the plan.
func Install(ctx context.Context, planID string, keep []string) (Registry, error) {
	plan := take(planID)
	if plan == nil || plan.Kind == "agent" {
		return Registry{}, fmt.Errorf("This installation expired: search again")
	}
	defer plan.clean()
	for _, suffix := range stagedSuffixes { // in use again, for cleanStaging
		os.Chtimes(plan.staged+suffix, time.Time{}, time.Now())
	}
	wanted := map[string]bool{}
	for _, id := range keep {
		wanted[id] = true
	}
	var incomplete []string
	for _, source := range plan.sources {
		if source.packages && (len(wanted) == 0 || wanted[source.id]) {
			if err := installPackages(ctx, source.dir); err != nil {
				incomplete = append(incomplete, source.id+": "+err.Error())
			}
		}
	}
	if err := ctx.Err(); err != nil { // cancelled: what is installed stays as it is
		return Registry{}, err
	}
	// A version that runs is stopped first: Windows keeps its files.
	active := Enabled()
	for _, installed := range active.Plugins {
		if !slices.ContainsFunc(plan.Plugins, func(plugin PlanPlugin) bool {
			return (plugin.ID == installed.ID || sameFolder(plugin.Folder, installed.Dir)) && (len(wanted) == 0 || wanted[plugin.ID])
		}) {
			continue
		}
		for _, server := range active.MCP {
			if server.Plugin == installed.ID {
				Servers.Forget(server.Name)
			}
		}
	}
	var registry Registry
	err := Update(func(current *Registry) error {
		now := time.Now()
		for i, source := range plan.sources {
			if len(wanted) > 0 && !wanted[source.id] {
				continue
			}
			switch source.kind {
			case "skill":
				skill := plan.Skills[skillIndex(plan, i)]
				if err := replaceDir(source.dir, skill.Folder); err != nil {
					return err
				}
				read, _ := ReadSkill(skill.Folder)
				entry := Skill{Name: skill.Name, Description: read.Description, Dir: skill.Folder, Source: plan.Repo, Enabled: true, Installed: now}
				current.Skills = replaceEntry(current.Skills, entry, func(known Skill) bool { return known.Name == entry.Name || sameFolder(known.Dir, entry.Dir) })
			case "plugin":
				planned := plan.Plugins[pluginIndex(plan, source.id)]
				if err := removeInside(planned.Folder); err != nil {
					return err
				}
				if err := placeTree(source.dir, planned.Folder, true); err != nil {
					return err
				}
				entry := Plugin{ID: planned.ID, Name: planned.Name, Description: planned.Description, Version: planned.Version,
					Repo: plan.Repo, Dir: planned.Folder, Enabled: true, Installed: now}
				current.Plugins = replaceEntry(current.Plugins, entry, func(known Plugin) bool { return known.ID == entry.ID || sameFolder(known.Dir, entry.Dir) })
			}
		}
		registry = *current
		return nil
	})
	if err == nil && len(incomplete) > 0 {
		err = fmt.Errorf("%w. %s", ErrIncomplete, strings.Join(incomplete, "; "))
	}
	return registry, err
}

// placeTree puts a folder's files in to, moving the folder when it may and
// can: a package can hold thousands of files.
func placeTree(from, to string, move bool) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	if move && os.Rename(from, to) == nil {
		return nil
	}
	return copyTree(from, to)
}

// Remove uninstalls a skill or a plugin: its folder and its entry.
func Remove(kind, id string) error {
	return Update(func(registry *Registry) error {
		switch kind {
		case "skill":
			for i, skill := range registry.Skills {
				if skill.Name == id {
					if err := removeInside(skill.Dir); err != nil {
						return err
					}
					registry.Skills = append(registry.Skills[:i], registry.Skills[i+1:]...)
					return nil
				}
			}
		case "plugin":
			for i, plugin := range registry.Plugins {
				if plugin.ID == id {
					if err := removeInside(plugin.Dir); err != nil {
						return err
					}
					registry.Plugins = append(registry.Plugins[:i], registry.Plugins[i+1:]...)
					return nil
				}
			}
		}
		return fmt.Errorf("Nothing installed is called %s", id)
	})
}

// removeInside deletes a folder of the extensions folder, never anything
// outside it.
func removeInside(dir string) error {
	if !core.Within(Dir(), dir) || filepath.Clean(dir) == filepath.Clean(Dir()) {
		return fmt.Errorf("%s is not in %s: not removed", dir, Dir())
	}
	return os.RemoveAll(dir)
}

func replaceDir(from, to string) error {
	if err := removeInside(to); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	// Copied, not moved: a skill may be listed by several plugins.
	return copyTree(from, to)
}

// CopyDir copies a folder's files into to.
func CopyDir(from, to string) error { return copyTree(from, to) }

func copyTree(from, to string) error {
	return filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		target := filepath.Join(to, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, privateMode(info))
	})
}

// privateMode is a copied file's: the user's alone, and never read-only,
// which Windows could not delete.
func privateMode(info fs.FileInfo) os.FileMode {
	if info.Mode().Perm()&0o111 != 0 {
		return 0o700
	}
	return 0o600
}

func skillIndex(plan *Plan, source int) int {
	n := 0
	for i := 0; i < source; i++ {
		if plan.sources[i].kind == "skill" {
			n++
		}
	}
	return n
}

func pluginIndex(plan *Plan, id string) int {
	for i, plugin := range plan.Plugins {
		if plugin.ID == id {
			return i
		}
	}
	return 0
}

// replaceEntry puts entry in place of the ones it replaces, else last.
func replaceEntry[T any](list []T, entry T, replaced func(T) bool) []T {
	at := slices.IndexFunc(list, replaced)
	if at < 0 {
		return append(list, entry)
	}
	list[at] = entry
	return append(list[:at+1], slices.DeleteFunc(list[at+1:], replaced)...)
}

// sameFolder compares folders of the extensions folder: two names may give
// the same one (safeName), and Windows and macOS ignore the case.
func sameFolder(one, other string) bool {
	one, other = filepath.Clean(one), filepath.Clean(other)
	return one == other || (runtime.GOOS == "windows" || runtime.GOOS == "darwin") && strings.EqualFold(one, other)
}

// downloadRepo extracts a repository's default branch into dir.
func downloadRepo(ctx context.Context, repo, dir string) (int64, error) {
	return downloadRef(ctx, repo, "", dir, maxDownload)
}

// downloadRef extracts a branch, tag or commit of a repository into dir
// ("" for its default branch).
func downloadRef(ctx context.Context, repo, ref, dir string, limit int64) (int64, error) {
	if ref == "" {
		ref = "HEAD"
	}
	request, err := http.NewRequestWithContext(ctx, "GET", githubLoad+"/"+repo+"/tar.gz/"+ref, nil)
	if err != nil {
		return 0, err
	}
	request.Header.Set("User-Agent", "1loop")
	response, err := get(repoHTTP, request)
	if err != nil {
		return 0, fmt.Errorf("GitHub cannot be reached: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		if ref != "HEAD" {
			return 0, fmt.Errorf("%s is not a public GitHub repository, or has no %s", repo, ref)
		}
		return 0, fmt.Errorf("%s is not a public GitHub repository", repo)
	}
	if response.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("GitHub answered %d for %s", response.StatusCode, repo)
	}
	// Every path is under one top folder (owner-repo-sha/): dropped.
	total, err := stagedFiles(1, limit).Tar(io.LimitReader(response.Body, limit), dir)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", repo, err)
	}
	return total, nil
}

var scriptExtension = regexp.MustCompile(`\.(sh|bash|zsh|py|js|mjs|cjs|ts|rb|pl|ps1|bat|cmd|exe)$`)

// scripts lists the files of dir a shell could run (by their extension or
// their executable bit), relative to it.
func scripts(dir string) []string {
	found := []string{}
	filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			if entry != nil && entry.IsDir() && (entry.Name() == ".git" || entry.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		if scriptExtension.MatchString(strings.ToLower(entry.Name())) || info.Mode().Perm()&0o111 != 0 {
			rel, _ := filepath.Rel(dir, path)
			found = append(found, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(found)
	return found
}

// cleanStaging removes downloads older than half an hour, and those a
// 1loop that quit left behind.
func cleanStaging() {
	plansMu.Lock()
	defer plansMu.Unlock()
	for id, plan := range plans {
		if time.Since(plan.created) > 30*time.Minute {
			plan.clean()
			delete(plans, id)
		}
	}
	staging := filepath.Join(Dir(), "staging")
	entries, _ := os.ReadDir(staging)
	for _, entry := range entries {
		id, _, _ := strings.Cut(entry.Name(), "-")
		if info, err := entry.Info(); err == nil && plans[id] == nil && time.Since(info.ModTime()) > time.Hour {
			os.RemoveAll(filepath.Join(staging, entry.Name()))
		}
	}
}

var unsafeFolder = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func safeName(name string) string {
	name = strings.Trim(unsafeFolder.ReplaceAllString(name, "-"), "-.")
	if name == "" {
		name = "extension"
	}
	return name
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
