package agent

// Antigravity connection. As with Claude Code (claudecode.go), 1loop does not
// replace the harness: it starts the user's own Antigravity CLI, installed on
// this computer and unmodified, in its Agent Client Protocol (ACP) mode
//
//	agy acp
//
// and only displays and drives it. agy keeps its own Google sign-ins (one
// per connection, agy_accounts.go), tools, settings and MCP servers. 1loop
// never reads or reuses its credentials,
// never calls Antigravity's backend itself, and runs it only for the person
// at this computer.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"1loop/internal/platform"
)

// agySessionPrefix marks an Antigravity conversation in Config.Session, the
// field a Claude Code chat keeps its session in: a chat that goes from one
// to the other never resumes the wrong one.
const agySessionPrefix = "agy:"

// HarnessSession is the chat's session in the connection's own harness:
// its Claude Code session or its Antigravity conversation, "" when it has
// none there.
func HarnessSession(cfg Config) string {
	switch cfg.Provider {
	case "claudecode":
		return cfg.ClaudeSession()
	case "antigravity":
		id, _, _ := strings.Cut(strings.TrimPrefix(cfg.agySession().Session, agySessionPrefix), "@")
		return id
	}
	return ""
}

// HarnessMark is how many of the chat's items that session has seen.
func HarnessMark(cfg Config) int {
	switch cfg.Provider {
	case "claudecode":
		return cfg.ClaudeMark()
	case "antigravity":
		return cfg.agySession().Mark
	}
	return 0
}

// CLIHarness says whether a provider runs in a coding agent's own harness
// (Claude Code, Antigravity) rather than in 1loop's agent loop: the CLI keeps
// the session, its tools and its context compaction.
func CLIHarness(provider string) bool {
	return provider == "claudecode" || provider == "antigravity"
}

// agyHost is the Flatpak's launcher for the host's agy (host-run linked as agy).
const agyHost = "/app/lib/1loop/host/agy"

var agyFlatpakCache = struct {
	sync.Mutex
	checked time.Time
	found   bool
}{}

// AgyExecutable is the agy command: on PATH, else in ~/.local/bin. In the
// Flatpak it is the host's, started through host-run.
func AgyExecutable() (string, error) {
	if os.Getenv("ONELOOP_FLATPAK") != "" {
		agyFlatpakCache.Lock()
		if !agyFlatpakCache.checked.IsZero() && (agyFlatpakCache.found || time.Since(agyFlatpakCache.checked) < 30*time.Second) {
			found := agyFlatpakCache.found
			agyFlatpakCache.Unlock()
			if found {
				return agyHost, nil
			}
			return "", fmt.Errorf("Antigravity CLI is not installed on the system: no agy command was found on the host")
		}
		agyFlatpakCache.Unlock()

		found := exec.Command("/app/lib/1loop/host/host-run", "sh", "-c", "command -v agy >/dev/null").Run() == nil
		agyFlatpakCache.Lock()
		agyFlatpakCache.checked = time.Now()
		agyFlatpakCache.found = found
		agyFlatpakCache.Unlock()
		if found {
			return agyHost, nil
		}
		return "", fmt.Errorf("Antigravity CLI is not installed on the system: no agy command was found on the host")
	}
	if path, err := exec.LookPath("agy"); err == nil {
		return path, nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		path := filepath.Join(home, ".local", "bin", "agy")
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}
	return "", fmt.Errorf("Antigravity CLI is not installed: no agy command was found")
}

// AgyTerms is what the connection's settings page and the docs say about
// how 1loop uses agy.
const AgyTerms = "1loop starts the Antigravity CLI installed on this computer, unmodified, in its documented ACP mode (agy acp), for you only. It never reads or reuses agy's sign-ins, never contacts Antigravity's servers itself and never shares agy with other people."

// agyProcess prepares an agy process. The environment is the user's minus
// API keys, so the run uses the account agy is signed in with. CLI auto-updates
// are disabled by default (unless explicitly configured in the environment) so
// probes and ACP sessions do not trigger unexpected background downloads.
func agyProcess(ctx context.Context, dir string, args ...string) (*exec.Cmd, error) {
	path, err := AgyExecutable()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	hasDisableAutoUpdate := false
	for _, pair := range os.Environ() {
		name, _, _ := strings.Cut(pair, "=")
		if name == "GEMINI_API_KEY" || name == "GOOGLE_API_KEY" {
			continue
		}
		if name == "AGY_CLI_DISABLE_AUTO_UPDATE" {
			hasDisableAutoUpdate = true
		}
		cmd.Env = append(cmd.Env, pair)
	}
	if !hasDisableAutoUpdate {
		cmd.Env = append(cmd.Env, "AGY_CLI_DISABLE_AUTO_UPDATE=1")
	}
	if machineOf(ctx) == nil {
		platform.ApplyProjectEnv(ctx, cmd)
	}
	platform.PrepareProcess(cmd)
	cmd.Cancel = func() error { return platform.InterruptProcess(cmd) }
	cmd.WaitDelay = 3 * time.Second
	return cmd, nil
}

type agyLimitsEntry struct {
	at       time.Time
	limits   AccountLimits
	inflight chan struct{}
}

// agyLimitsCache keeps the limits read for each login, by its folder ("" for
// the system login).
var agyLimitsCache = struct {
	sync.Mutex
	byHome map[string]*agyLimitsEntry
}{byHome: map[string]*agyLimitsEntry{}}

// forgetAgyLimits drops what was read of a login that changes account.
func forgetAgyLimits(home string) {
	agyLimitsCache.Lock()
	defer agyLimitsCache.Unlock()
	delete(agyLimitsCache.byHome, home)
}

const (
	// agyLimitsTTL is the anti-spam floor for explicit Antigravity quota reads
	// (such as repeated opens of the model menu).
	agyLimitsTTL = time.Minute
	// agyNoteLimitsMinInterval is the minimum interval between automatic
	// Antigravity quota reads (after a turn or when opening the Usage page).
	agyNoteLimitsMinInterval = 5 * time.Minute
)

// agyLimits asks agy itself for its usage limits via `agy usage --json`
// (falling back to `-p=/usage` on older CLI releases). Both are answered by
// agy without a model turn (no tokens), and 1loop never reads agy's sign-in.
// Concurrent callers for one login share one probe and reuse a fresh result
// for agyLimitsTTL.
func agyLimits(ctx context.Context, home string) (AccountLimits, error) {
	if home != "" && len(agyTokens(home)) == 0 {
		return AccountLimits{Note: NoLimitsNote}, errAgySignedOut
	}
	for {
		agyLimitsCache.Lock()
		entry := agyLimitsCache.byHome[home]
		if entry == nil {
			entry = &agyLimitsEntry{}
			agyLimitsCache.byHome[home] = entry
		}
		if !entry.at.IsZero() && time.Since(entry.at) < agyLimitsTTL {
			limits := entry.limits
			limits.Checked = entry.at
			agyLimitsCache.Unlock()
			return limits, nil
		}
		if wait := entry.inflight; wait != nil {
			agyLimitsCache.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return AccountLimits{Note: NoLimitsNote}, ctx.Err()
			}
		}
		done := make(chan struct{})
		entry.inflight = done
		agyLimitsCache.Unlock()

		limits, err := fetchAgyLimits(ctx, home)

		agyLimitsCache.Lock()
		if err == nil {
			now := time.Now()
			limits.Checked = now
			entry.at, entry.limits = now, limits
		}
		entry.inflight = nil
		close(done)
		agyLimitsCache.Unlock()
		return limits, err
	}
}

func fetchAgyLimits(ctx context.Context, home string) (AccountLimits, error) {
	limits := AccountLimits{Note: NoLimitsNote}
	dir, err := os.UserHomeDir()
	if err != nil {
		return limits, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	limits, stderr, err := runAgyLimits(ctx, home, dir, "usage", "--json")
	if err == nil || ctx.Err() != nil {
		return limits, err
	}
	if agyUsageUnsupported(err, stderr) {
		if fallback, _, ferr := runAgyLimits(ctx, home, dir, "--output-format", "json", "-p=/usage"); ferr == nil {
			return fallback, nil
		}
	}
	return limits, err
}

func runAgyLimits(ctx context.Context, home, dir string, args ...string) (AccountLimits, string, error) {
	cmd, err := agyCommand(ctx, home, dir, args...)
	if err != nil {
		return AccountLimits{Note: NoLimitsNote}, "", err
	}
	var stderr outputBuffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return AccountLimits{Note: NoLimitsNote}, stderr.String(), err
	}
	limits, err := parseAgyUsage(out)
	return limits, stderr.String(), err
}

// agyUsageUnsupported reports whether `agy usage --json` failed because an
// older CLI (< 1.5.22) does not recognize the dedicated `usage` subcommand, as
// opposed to a runtime, auth, or network failure.
func agyUsageUnsupported(err error, stderr string) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(stderr)
	for _, needle := range []string{"unexpected argument", "unknown command", "unknown subcommand", "unknown flag", "invalid argument"} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == 2
}

// agyGroupName is a model group's name short enough for a limit gauge's
// caption: "Gemini Models" is "Gemini", "Claude and GPT models" is
// "Claude/GPT", "Gemini 4 Argon" is "Argon".
func agyGroupName(name string) string {
	name = strings.TrimSuffix(strings.TrimSuffix(name, " Models"), " models")
	name = strings.ReplaceAll(name, " and ", "/")
	if fields := strings.Fields(name); len(fields) > 1 && strings.HasPrefix(name, "Gemini ") {
		name = fields[len(fields)-1] // a named Gemini model (Gemini 4 Argon): its name
	}
	return name
}

// parseAgyUsage reads agy's /usage result: model groups, each with its
// usage windows (5 hours, a week), shortest window first in each group.
func parseAgyUsage(out []byte) (AccountLimits, error) {
	limits := AccountLimits{Note: NoLimitsNote}
	var result struct {
		Command struct {
			Name string `json:"name"`
			Data struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						Window    string    `json:"window"`
						Remaining *float64  `json:"remaining_fraction"`
						ResetAt   time.Time `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return limits, err
	}
	if result.Command.Name != "usage" {
		return limits, fmt.Errorf("agy did not answer /usage")
	}
	for _, group := range result.Command.Data.Groups {
		var windows []AccountLimitWindow
		for _, bucket := range group.Buckets {
			if bucket.Remaining == nil {
				continue
			}
			period := map[string]string{"weekly": "7d", "daily": "1d"}[bucket.Window]
			if period == "" {
				period = bucket.Window
			}
			name := agyGroupName(group.Name)
			windows = append(windows, AccountLimitWindow{Label: name + " · " + period, used: 100 * (1 - *bucket.Remaining), ResetAt: bucket.ResetAt, Group: name})
		}
		// agy lists the weekly limit first; the 5-hour one comes first here,
		// as for Claude Code.
		sort.SliceStable(windows, func(i, j int) bool {
			return strings.HasSuffix(windows[i].Label, " · 5h") && !strings.HasSuffix(windows[j].Label, " · 5h")
		})
		limits.Windows = append(limits.Windows, windows...)
	}
	if len(limits.Windows) > 0 {
		limits.Note = "" // numbers to show, nothing to explain
	}
	return limits, nil
}

// agyModel is a model of `agy models`, its effort variants grouped: agy
// lists gemini-3.8-flash-low, -medium and -high, and takes
// --model gemini-3.8-flash --effort low.
type agyModel struct {
	ID, Name string
	Efforts  []string
}

var agyEffortSuffix = regexp.MustCompile(`^(.*)-(minimal|low|medium|high|xhigh|max)$`)
var agyNameEffort = regexp.MustCompile(`\s*\((Minimal|Low|Medium|High|Extra high|Xhigh|Max)\)\s*$`)

// parseAgyModels reads `agy models`: a line per model, its ID and its name
// separated by a tab.
func parseAgyModels(output string) []agyModel {
	var models []agyModel
	index := map[string]int{}
	for _, line := range strings.Split(output, "\n") {
		id, name, found := strings.Cut(strings.TrimSpace(line), "\t")
		if !found || id == "" || strings.ContainsAny(id, " :") {
			continue
		}
		base, effort := id, ""
		if m := agyEffortSuffix.FindStringSubmatch(id); m != nil {
			base, effort = m[1], m[2]
		}
		name = strings.TrimSpace(agyNameEffort.ReplaceAllString(name, ""))
		if name == "" {
			name = base
		}
		i, seen := index[base]
		if !seen {
			i = len(models)
			index[base] = i
			models = append(models, agyModel{ID: base, Name: name})
		}
		if effort != "" && !Contains(models[i].Efforts, effort) {
			models[i].Efforts = append(models[i].Efforts, effort)
		}
	}
	for i := range models {
		models[i].Efforts = sortedEfforts(models[i].Efforts)
	}
	return models
}

// agyModels asks the installed agy which models the login's account can use.
func agyModels(ctx context.Context, home string) ([]agyModel, error) {
	if home != "" && len(agyTokens(home)) == 0 {
		return nil, errAgySignedOut
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd, err := agyCommand(ctx, home, os.TempDir(), "models")
	if err != nil {
		return nil, err
	}
	var stderr outputBuffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	models := parseAgyModels(string(out))
	if len(models) > 0 {
		return models, nil
	}
	if text := strings.TrimSpace(stderr.String() + "\n" + string(out)); text != "" && err != nil {
		return nil, fmt.Errorf("Antigravity CLI: %s", FirstLine(text))
	}
	if home != "" {
		return nil, fmt.Errorf("Antigravity CLI listed no model: sign in again in this connection's settings")
	}
	return nil, fmt.Errorf("Antigravity CLI listed no model: run agy once in a terminal to sign in")
}

// agyProfileLocal and agyProfileRemote are the isolated agent profiles 1loop
// writes into its dedicated --gemini-dir so agy runs without the user's
// personal ~/.gemini customizations and exposes only the native tools 1loop
// intends (run_command + search_web locally; search_web only remotely/Loopy;
// view_file, its picture reader, in both, as Claude Code's Read).
const (
	agyProfileLocal  = "oneloop-local"
	agyProfileRemote = "oneloop-remote"
)

var agyProfileFiles = map[string]string{
	agyProfileLocal + ".md":  "---\nname: oneloop-local\ndescription: 1loop local project agent\ntools: [run_command, search_web, view_file]\n---\n",
	agyProfileRemote + ".md": "---\nname: oneloop-remote\ndescription: 1loop isolated agent without local shell\ntools: [search_web, view_file]\n---\n",
}

var agyProfilesMu sync.Mutex

// agyProfile picks the isolated agy agent profile for cfg.
// Remote (no native shell) is used on SSH machines, the phone launcher,
// Loopy assistant sessions, or when the user disabled shell; local projects
// (including chats without a workspace, matching Claude Code) get run_command.
func agyProfile(cfg Config) string {
	if cfg.Machine != nil || cfg.MachineID != "" || os.Getenv("ONELOOP_PROJECT_LAUNCHER") != "" || cfg.Assistant != nil || !cfg.toolAvailable("shell") {
		return agyProfileRemote
	}
	return agyProfileLocal
}

// agyGeminiDir is 1loop's persistent, host-visible --gemini-dir for isolated
// Antigravity CLI sessions and agent profiles, for the system agy login. A
// connection with its own login has its own (Connection.AgyHome).
func agyGeminiDir() (string, error) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(configDir, "1loop", "antigravity"), nil
}

// ensureAgyProfiles writes 1loop's isolated agy agent profiles idempotently
// and atomically inside geminiDir/config/agents.
func ensureAgyProfiles(geminiDir string) error {
	agyProfilesMu.Lock()
	defer agyProfilesMu.Unlock()

	if err := os.MkdirAll(geminiDir, 0o700); err != nil {
		return err
	}
	agentsDir := filepath.Join(geminiDir, "config", "agents")
	if err := os.MkdirAll(agentsDir, 0o700); err != nil {
		return err
	}
	for filename, content := range agyProfileFiles {
		target := filepath.Join(agentsDir, filename)
		want := []byte(content)
		if existing, err := os.ReadFile(target); err == nil && bytes.Equal(existing, want) {
			continue
		}
		tmp, err := os.CreateTemp(agentsDir, ".profile-*.tmp")
		if err != nil {
			return err
		}
		tmpPath := tmp.Name()
		if _, err := tmp.Write(want); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return err
		}
		if err := tmp.Close(); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
		_ = os.Chmod(tmpPath, 0o600)
		if err := os.Rename(tmpPath, target); err != nil {
			_ = os.Remove(tmpPath)
			// On Windows, renaming over a file held open by another process
			// can fail; fall back to direct write if content still differs.
			if existing, rerr := os.ReadFile(target); rerr == nil && bytes.Equal(existing, want) {
				continue
			}
			if werr := os.WriteFile(target, want, 0o600); werr != nil {
				return err
			}
		}
	}
	return nil
}

// ensureAgyAppData links geminiDir/antigravity-cli to the user's own
// ~/.gemini/antigravity-cli so agy acp can load its file-based OAuth token on
// headless systems without a D-Bus keyring (and resume pre-existing agy
// conversations), while geminiDir/config stays isolated from ~/.gemini/config.
// Pre-creating geminiDir/config/.migrated prevents agy's startup migration
// from copying legacy files out of antigravity-cli into the isolated config.
func ensureAgyAppData(geminiDir string) {
	markAgyMigrated(geminiDir)

	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return
	}
	src := filepath.Join(home, ".gemini", "antigravity-cli")
	if info, err := os.Stat(src); err != nil || !info.IsDir() {
		return
	}
	dst := filepath.Join(geminiDir, "antigravity-cli")
	if filepath.Clean(src) == filepath.Clean(dst) {
		return
	}
	if linfo, err := os.Lstat(dst); err == nil {
		if linfo.Mode()&os.ModeSymlink != 0 {
			return
		}
		// Upgrade from earlier isolated-dir runs that failed auth and left an
		// empty antigravity-cli directory behind: only replace it when it has
		// no token and no saved conversations or brain state.
		if !linfo.IsDir() || !isEmptyAgyAppData(dst) {
			return
		}
		if err := os.RemoveAll(dst); err != nil {
			platform.Devf("agy", "cannot replace empty %s with symlink to %s: %v", dst, src, err)
			return
		}
	} else if !os.IsNotExist(err) {
		return
	}
	if err := os.Symlink(src, dst); err != nil {
		platform.Devf("agy", "cannot link %s to %s: %v", dst, src, err)
	}
}

func markAgyMigrated(geminiDir string) {
	migrated := filepath.Join(geminiDir, "config", ".migrated")
	if _, err := os.Lstat(migrated); os.IsNotExist(err) {
		if f, err := os.OpenFile(migrated, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
			_ = f.Close()
		}
	}
}

func isEmptyAgyAppData(dir string) bool {
	if _, err := os.Lstat(filepath.Join(dir, "antigravity-oauth-token")); !os.IsNotExist(err) {
		return false
	}
	for _, sub := range []string{"conversations", "brain"} {
		entries, err := os.ReadDir(filepath.Join(dir, sub))
		if err == nil && len(entries) > 0 {
			return false
		}
		if err != nil && !os.IsNotExist(err) {
			return false
		}
	}
	return true
}

// agyIsolatedArgs prepares the login's isolated --gemini-dir (home, or 1loop's
// one for the system login) and returns the ACP CLI flags for profile. The
// system login's is linked to ~/.gemini/antigravity-cli, so that agy acp keeps
// access to its own sign-in token on systems without a keyring.
// --dangerously-skip-permissions is never passed:
// 1loop enforces per-profile tool whitelists and YOLO mode in handleRequest.
func agyIsolatedArgs(home, profile string) ([]string, error) {
	dir := home
	if home == "" {
		var err error
		if dir, err = agyGeminiDir(); err != nil {
			return nil, err
		}
	} else if len(agyTokens(home)) == 0 {
		return nil, errAgySignedOut
	} else if err := prepareAgyHome(home); err != nil {
		return nil, err
	}
	if err := ensureAgyProfiles(dir); err != nil {
		return nil, err
	}
	if home == "" {
		ensureAgyAppData(dir)
	}
	return []string{
		"--process-per-session",
		"--include-default-customizations=false",
		"--gemini-dir", dir,
		"--agent", profile,
	}, nil
}

// agyMachineDir is the empty folder on this computer that agy starts in for a
// chat on an SSH machine: one per machine and workspace, kept so session/resume
// matches the session's cwd.
func agyMachineDir(cfg Config) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(cfg.MachineID + "\n" + cfg.Workspace))
	dir := filepath.Join(cache, "1loop", "agy-machines", hex.EncodeToString(sum[:8]))
	return dir, os.MkdirAll(dir, 0o700)
}

// acpMCPCall is an unwrapped MCP tool call emitted by agy over ACP.
type acpMCPCall struct {
	Server string
	Tool   string
	Args   json.RawMessage
}

// unwrapACPMCPCall unwraps agy's call_mcp_tool wrapper (or legacy prefixed
// mcp_1loop_todo_* / mcp__1loop_todo__* names) into the underlying MCP server,
// tool name and JSON arguments.
func unwrapACPMCPCall(name string, input json.RawMessage) (acpMCPCall, bool) {
	if tool, ok := strings.CutPrefix(name, "mcp_1loop_todo_"); ok && tool != "" {
		return acpMCPCall{Server: "1loop_todo", Tool: tool, Args: normalizeMCPArgs(input)}, true
	}
	if tool, ok := strings.CutPrefix(name, "mcp__1loop_todo__"); ok && tool != "" {
		return acpMCPCall{Server: "1loop_todo", Tool: tool, Args: normalizeMCPArgs(input)}, true
	}
	if name != "call_mcp_tool" {
		return acpMCPCall{}, false
	}
	if len(input) == 0 || string(input) == "null" {
		return acpMCPCall{}, false
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(input, &raw) != nil {
		return acpMCPCall{}, false
	}
	var call acpMCPCall
	var argsRaw json.RawMessage
	for k, v := range raw {
		switch strings.ToLower(k) {
		case "servername", "server_name", "server":
			_ = json.Unmarshal(v, &call.Server)
		case "toolname", "tool_name", "tool":
			_ = json.Unmarshal(v, &call.Tool)
		case "arguments", "args":
			argsRaw = v
		}
	}
	if call.Tool == "" {
		return acpMCPCall{}, false
	}
	call.Args = normalizeMCPArgs(argsRaw)
	return call, true
}

func normalizeMCPArgs(raw json.RawMessage) json.RawMessage {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return json.RawMessage("{}")
	}
	// Accept Arguments encoded as a JSON string as well as a JSON object.
	var encoded string
	if json.Unmarshal(raw, &encoded) == nil {
		encoded = strings.TrimSpace(encoded)
		if encoded == "" {
			return json.RawMessage("{}")
		}
		if json.Valid([]byte(encoded)) {
			return json.RawMessage(encoded)
		}
	}
	return json.RawMessage(trimmed)
}

// agyParameters are the arguments of agy's tools 1loop shows.
type agyParameters struct {
	CommandLine   string `json:"CommandLine"`
	Path          string `json:"Path"`
	FilePath      string `json:"file_path"`
	FilePathCamel string `json:"filePath"`
	AbsolutePath  string `json:"AbsolutePath"`
	TargetFile    string `json:"TargetFile"`
	DirectoryPath string `json:"DirectoryPath"`
	SearchPath    string `json:"SearchPath"`
	Action        string `json:"Action"`
	TaskID        string `json:"TaskId"`
	Input         string `json:"Input"`
}

func (p agyParameters) path() string {
	for _, path := range []string{p.Path, p.FilePath, p.FilePathCamel, p.AbsolutePath, p.TargetFile, p.DirectoryPath, p.SearchPath} {
		if path != "" {
			return path
		}
	}
	return ""
}

// agyTool translates an agy tool call into the row 1loop shows: 1loop_todo MCP
// calls unwrap to their native 1loop tool names, run_command maps to shell,
// manage_task maps to background_task, search_web maps to WebSearch, and reads,
// listings and edits use 1loop's own rows.
func agyTool(root, name string, input json.RawMessage) (tool, args string) {
	if mcp, ok := unwrapACPMCPCall(name, input); ok && mcp.Server == "1loop_todo" {
		return mcp.Tool, string(mcp.Args)
	}
	var in agyParameters
	_ = json.Unmarshal(input, &in)
	path := in.path()
	if rel, err := filepath.Rel(root, path); err == nil && path != "" && !strings.HasPrefix(rel, "..") {
		path = rel
	}
	encode := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	switch name {
	case "run_command":
		return "shell", encode(map[string]string{"command": in.CommandLine})
	case "search_web":
		if len(input) == 0 || string(input) == "null" {
			return "WebSearch", "{}"
		}
		return "WebSearch", string(input)
	case "manage_task":
		action := strings.ToLower(in.Action)
		switch action {
		case "status":
			action = "output"
		case "kill":
			action = "stop"
		}
		payload := map[string]any{"action": action}
		if in.TaskID != "" {
			payload["id"] = in.TaskID
		}
		if in.Input != "" {
			payload["input"] = in.Input
		}
		return "background_task", encode(payload)
	case "read_file", "view_file":
		return "read_file", encode(map[string]string{"path": path})
	case "list_dir", "list_directory":
		return "list_directory", encode(map[string]string{"path": path})
	case "write_file", "write_to_file", "replace_file_content", "multi_replace_file_content", "sed_file":
		return "edit_file", encode(map[string]string{"path": path, "old_text": "", "new_text": ""})
	}
	if len(input) == 0 {
		input = json.RawMessage("{}")
	}
	return name, string(input)
}

// runAntigravity runs one task in agy over ACP (Agent Client Protocol).
func (backend *App) runAntigravity(ctx context.Context, cfg Config, history []Message, inboxValue Inbox, emit emitter) error {
	return backend.runAntigravityACP(ctx, cfg, history, inboxValue, emit)
}
