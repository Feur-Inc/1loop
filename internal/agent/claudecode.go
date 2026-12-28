// SPDX-License-Identifier: MPL-2.0

package agent

// Claude Code connection. 1loop does not replace Claude Code's harness here:
// it starts the Claude Code installed on this computer, unmodified, in its
// documented programmatic mode
//
//	claude -p --input-format stream-json --output-format stream-json
//
// and only displays and drives it. Claude Code keeps its own login (the
// user's subscription), tools, permission rules, CLAUDE.md and MCP servers.
// 1loop sends the prompts, shows the stream (text, thinking, tool calls and
// their results) and answers the permission requests Claude Code delegates
// to its host.
//
// Billing guard: Claude Code reports how each run is paid for. If a run is
// not on the subscription login, or starts drawing on extra usage, 1loop
// stops it at once and says why.

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"1loop/internal/core"
	"1loop/internal/githubconnector"
	"1loop/internal/platform"
)

// claudeEvent is one line of Claude Code's stream-json output; only the
// fields 1loop reads are declared.
type claudeEvent struct {
	Type         string   `json:"type"`
	Subtype      string   `json:"subtype"`
	APIError     int      `json:"api_error_status"` // result: the API's HTTP status, 429 on a usage limit
	ErrorStatus  int      `json:"error_status"`     // api_retry: the same, none when the connection failed
	SessionID    string   `json:"session_id"`
	Parent       *string  `json:"parent_tool_use_id"` // set for a subagent's messages
	APIKeySource string   `json:"apiKeySource"`
	Status       string   `json:"status"`
	Tools        []string `json:"tools"` // init: the tools of the session, Claude Code's and the MCP ones
	Tasks        []struct {
		Description string `json:"description"`
	} `json:"tasks"` // background_tasks_changed: what still runs in the background
	Event *struct {
		Type         string `json:"type"`
		Index        int    `json:"index"`
		ContentBlock struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"content_block"`
		Delta struct {
			Type        string `json:"type"`
			Text        string `json:"text"`
			PartialJSON string `json:"partial_json"`
		} `json:"delta"`
		Message *claudeMessage `json:"message"` // message_start
		Usage   *claudeUsage   `json:"usage"`   // message_delta: the final output count
	} `json:"event"`
	Message       *claudeMessage  `json:"message"`
	ToolUseResult json.RawMessage `json:"tool_use_result"`
	RequestID     string          `json:"request_id"`
	Request       *struct {
		Subtype  string          `json:"subtype"`
		ToolName string          `json:"tool_name"`
		Input    json.RawMessage `json:"input"`
	} `json:"request"`
	Response *struct {
		Response claudeAnswer `json:"response"`
	} `json:"response"`
	RateLimit *struct {
		Status         string `json:"status"`
		ResetsAt       int64  `json:"resetsAt"`
		IsUsingOverage bool   `json:"isUsingOverage"`
		Windows        map[string]struct {
			Utilization float64 `json:"utilization"`
		} `json:"unifiedWindows"`
	} `json:"rate_limit_info"`
	IsError     bool   `json:"is_error"`
	Result      string `json:"result"`
	QueuedTurns int    `json:"queued_turn_count"`
	ModelUsage  map[string]struct {
		ContextWindow int `json:"contextWindow"`
	} `json:"modelUsage"`
}

type claudeMessage struct {
	ID      string          `json:"id"`
	Model   string          `json:"model"`
	Content json.RawMessage `json:"content"`
	Usage   claudeUsage     `json:"usage"`
}

type claudeUsage struct {
	Input         int `json:"input_tokens"`
	Output        int `json:"output_tokens"`
	CacheCreation int `json:"cache_creation_input_tokens"`
	CacheRead     int `json:"cache_read_input_tokens"`
}

func (tally *callTally) seeClaude(message *claudeMessage) {
	if message != nil {
		tally.see(message.ID, message.Model, message.Usage.Input, message.Usage.Output, message.Usage.CacheRead, message.Usage.CacheCreation)
	}
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

type claudeModel struct {
	Value       string   `json:"value"`
	DisplayName string   `json:"displayName"`
	Resolved    string   `json:"resolvedModel"`
	Description string   `json:"description"`
	Efforts     []string `json:"supportedEffortLevels"`
}

// PlanUsage is how much of the subscription's windows is used (0..1).
type PlanUsage struct {
	FiveHour, Week float64
}

// claudeDisabledTools are the Claude Code tools 1loop turns off, with
// Claude Code's own --disallowedTools option: a tool named there leaves the
// request entirely, schema and name, unlike a permission rule. A name this
// Claude Code version lacks is ignored.
//
//   - Subagents (Task, named Agent in other versions) and the tools that
//     reach agents and other Claude sessions (SendMessage, ListAgents) are
//     off FOR NOW: 1loop has no view of what a subagent does, so the
//     conversation would show one opaque row while a whole second agent
//     works.
//   - CronCreate, CronDelete, CronList and ScheduleWakeup schedule work in
//     the session, which never comes: 1loop ends Claude Code once nothing
//     runs.
//   - EnterPlanMode, ExitPlanMode: 1loop has no plan view.
//   - EnterWorktree, ExitWorktree move Claude Code to another folder, while
//     1loop's workspace, diffs and files stay in the chat's.
//   - Workflow runs scripts of many subagents: off like Task, for the same
//     reason, and it costs tokens on every turn.
//   - RemoteTrigger, PushNotification, ReportFindings, DesignSync,
//     ShareOnboardingGuide and PublishPlugin belong to Claude's own apps
//     (cloud routines, notifications, review and design views, onboarding
//     guides, the plugin directory), which 1loop neither shows nor manages.
//   - Artifact, ArtifactComments and ArtifactData publish pages to claude.ai,
//     which 1loop does not show either. Claude Code keeps them in -p mode
//     for an entry point other than its SDK's (claudeEntrypoint), and the
//     Artifact schema alone is about 11k tokens of every chat's context
//     (#808). claudeEnv also sets CLAUDE_CODE_DISABLE_ARTIFACT.
const claudeDisabledTools = "Task,Agent,SendMessage,ListAgents,Workflow,CronCreate,CronDelete,CronList,ScheduleWakeup,EnterPlanMode,ExitPlanMode,EnterWorktree,ExitWorktree,RemoteTrigger,PushNotification,ReportFindings,DesignSync,ShareOnboardingGuide,PublishPlugin,Artifact,ArtifactComments,ArtifactData"

// claudeEntrypoint is the entry point Claude Code reports with each request
// it makes for 1loop, instead of "sdk-cli", the one it gives itself when
// started with -p (anthropics/claude-code#97074).
const claudeEntrypoint = "1loop"

// claudeEnv is env for a claude process, with any entry point inherited
// from the environment 1loop runs in replaced by claudeEntrypoint, and
// Claude Code's artifacts off: with CLAUDE_CODE_DISABLE_ARTIFACT=1 no
// settings file of the user's turns them back on (#808).
func claudeEnv(env []string) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(pair string) bool {
		return strings.HasPrefix(pair, "CLAUDE_CODE_ENTRYPOINT=") || strings.HasPrefix(pair, "CLAUDE_CODE_DISABLE_ARTIFACT=")
	})
	return append(env, "CLAUDE_CODE_ENTRYPOINT="+claudeEntrypoint, "CLAUDE_CODE_DISABLE_ARTIFACT=1")
}

// claudeCommand prepares a Claude Code process in its stream-json mode.
// The environment is the user's, minus what would change who pays (an API
// key) and minus the variables of a Claude Code session 1loop may have been
// started from. home is the connection's Claude Code folder, "" for the
// system login (claude_accounts.go).
func claudeCommand(ctx context.Context, home, dir string, extra ...string) (*exec.Cmd, error) {
	path, err := ClaudeExecutable()
	if err != nil {
		return nil, err
	}
	if home != "" {
		if err := prepareClaudeHome(home); err != nil {
			return nil, err
		}
	}
	args := append([]string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"}, extra...)
	// 1loop's sessions stay apart from the user's own Claude Code setup: none
	// of their settings, hooks, permission rules, CLAUDE.md files, skills or
	// plugins, no MCP servers but those 1loop passes with --mcp-config, and
	// no Claude in Chrome next to 1loop's browser. The project's rules come
	// from AGENTS.md, as for 1loop's other models.
	args = append(args, "--setting-sources", "", "--strict-mcp-config", "--no-chrome")
	if os.Getenv("ONELOOP_PROJECT_LAUNCHER") != "" {
		// The API client retains its private login. All model-controlled
		// project operations go through 1loop's MCP tools and launcher.
		// WebSearch stays: it runs on Anthropic's servers and touches
		// nothing on the phone, and without it the model searches the web
		// by driving the browser (#161). Avoid duplicating --tools when
		// the caller already passed it (#785).
		if !slices.Contains(extra, "--tools") {
			args = append(args, "--tools", "WebSearch")
		}
		args = append(args, "--disable-slash-commands")
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	for _, pair := range os.Environ() {
		name, _, _ := strings.Cut(pair, "=")
		if name == "ANTHROPIC_API_KEY" || name == "ANTHROPIC_AUTH_TOKEN" || name == "CLAUDECODE" ||
			name == "CLAUDE_PID" || name == "CLAUDE_EFFORT" || (strings.HasPrefix(name, "CLAUDE_CODE_") && name != "CLAUDE_CODE_OAUTH_TOKEN") ||
			home != "" && (name == "CLAUDE_CONFIG_DIR" || name == "CLAUDE_CODE_OAUTH_TOKEN") {
			continue
		}
		cmd.Env = append(cmd.Env, pair)
	}
	if home != "" {
		cmd.Env = append(cmd.Env, "CLAUDE_CONFIG_DIR="+home)
	}
	// One memory: 1loop's (its memory tool and AGENTS.md), which every model
	// it runs reads.
	cmd.Env = append(cmd.Env, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1")
	if machineOf(ctx) == nil { // its Bash tool runs here: the project's variables (#408)
		cmd.Env = append(cmd.Env, platform.ProjectEnv(ctx)...)
	}
	cmd.Env = claudeEnv(cmd.Env)
	// Keep the CLI and its children in a process group for bounded shutdown.
	platform.PrepareProcess(cmd)
	cmd.Cancel = func() error { return platform.InterruptProcess(cmd) }
	cmd.WaitDelay = 3 * time.Second
	return cmd, nil
}

// claudeModels asks the installed Claude Code which models the account of
// this Claude Code folder can use. It only exchanges the protocol's
// handshake: no request reaches a model.
func (backend *App) claudeModels(ctx context.Context, home string) ([]claudeModel, error) {
	answer, err := backend.claudeHandshake(ctx, home, os.TempDir())
	if err != nil {
		return nil, err
	}
	if len(answer.Models) == 0 {
		return nil, fmt.Errorf("Claude Code listed no model: check that it is signed in (run claude once)")
	}
	return answer.Models, nil
}

// claudeAnswer is Claude Code's answer to the initialize handshake.
type claudeAnswer struct {
	Models   []claudeModel   `json:"models"`
	Commands []ClaudeCommand `json:"commands"`
	Version  string          `json:"claude_code_version"`
	Account  *struct {
		TokenSource  string `json:"tokenSource"`
		Email        string `json:"email"`
		Organization string `json:"organization"`
		Subscription string `json:"subscriptionType"`
	} `json:"account"`
}

// claudeHandshake starts Claude Code in dir and returns its answer to the
// initialize handshake: models, commands and account. No request reaches a
// model.
func (backend *App) claudeHandshake(ctx context.Context, home, dir string, extra ...string) (answer claudeAnswer, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd, err := claudeCommand(ctx, home, dir, extra...)
	if err != nil {
		return answer, err
	}
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	cmd.Cancel = func() error { return stdin.Close() }
	if err := cmd.Start(); err != nil {
		return answer, err
	}
	// Initialization can renew credentials too: let the CLI save them on exit.
	defer func() {
		stdin.Close()
		io.Copy(io.Discard, stdout)
		if waitErr := cmd.Wait(); err == nil && waitErr != nil {
			answer, err = claudeAnswer{}, fmt.Errorf("Claude Code did not finish starting: %w", waitErr)
		}
	}()
	fmt.Fprintln(stdin, `{"type":"control_request","request_id":"1loop-init","request":{"subtype":"initialize"}}`)
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	for scanner.Scan() {
		var claudeEventValue claudeEvent
		if json.Unmarshal(scanner.Bytes(), &claudeEventValue) != nil {
			continue
		}
		if claudeEventValue.Type == "control_response" && claudeEventValue.Response != nil {
			if account := claudeEventValue.Response.Response.Account; account != nil && account.TokenSource == "none" {
				return answer, fmt.Errorf("Claude Code is not signed in. Open Settings → Models & accounts → Claude Code → Sign in")
			}
			return claudeEventValue.Response.Response, nil
		}
		if claudeEventValue.Type == "result" && claudeEventValue.IsError {
			return answer, errors.New(FirstLine(claudeEventValue.Result))
		}
	}
	return answer, fmt.Errorf("Claude Code did not answer: run claude once in a terminal to check it works")
}

// claudeLimit tells a turn Claude Code ended on a usage limit without its
// rate_limit_event (it happens on a weekly limit): the result's API status
// is 429, or its text says so, older versions adding "|<reset in Unix time>".
func claudeLimit(status int, text string) (time.Time, bool) {
	lower := strings.ToLower(text)
	if status != 429 && !strings.Contains(lower, "usage limit") && !strings.Contains(lower, "rate limit") && !strings.Contains(lower, "limit reached") {
		return time.Time{}, false
	}
	if _, after, found := strings.Cut(text, "|"); found {
		if at, err := strconv.ParseInt(strings.TrimSpace(after), 10, 64); err == nil && at > 0 {
			return unixAuto(at), true
		}
	}
	return time.Time{}, true
}

// claudeTool translates a Claude Code tool call into the row 1loop shows:
// commands, reads and edits use 1loop's own rows (and their detail panel);
// every other tool keeps its name and arguments.
// claudeRunning says how many of the calls still waiting for a result, in
// the order the model asked for them, Claude Code runs now. It runs the
// tools that only look (reading, searching) side by side, and any other one
// alone, once the calls before it are done: a Read sent with a command
// waits for that command's end.
func claudeRunning(names []string) int {
	if len(names) == 0 {
		return 0
	}
	if !claudeConcurrent(names[0]) {
		return 1
	}
	n := 1
	for n < len(names) && claudeConcurrent(names[n]) {
		n++
	}
	return n
}

// claudeConcurrent reports whether Claude Code may run the tool alongside
// others.
func claudeConcurrent(name string) bool {
	switch name {
	case "Read", "Grep", "Glob", "LS", "WebFetch", "WebSearch", "ToolSearch", "Task", "Agent", "TaskOutput":
		return true
	}
	return false
}

// claudeAwaitsModel says whether Claude Code, with these calls left to
// finish, waits for Anthropic: for the model itself, or for the search
// Anthropic runs. Any other tool runs without the connection.
func claudeAwaitsModel(names []string) bool {
	for _, name := range names {
		if name != "WebSearch" {
			return false
		}
	}
	return true
}

// claudeSynthetic is the model named by the messages Claude Code writes
// itself, such as "API Error: …".
const claudeSynthetic = "<synthetic>"

func claudeTool(root, name string, input json.RawMessage) (tool, args string) {
	if strings.HasPrefix(name, "mcp__1loop_todo__") {
		return strings.TrimPrefix(name, "mcp__1loop_todo__"), string(input)
	}
	var in struct {
		Command  string `json:"command"`
		FilePath string `json:"file_path"`
		Notebook string `json:"notebook_path"`
		Old      string `json:"old_string"`
		New      string `json:"new_string"`
		Content  string `json:"content"`
		Source   string `json:"new_source"` // NotebookEdit's cell, ignored when it deletes one
		Mode     string `json:"edit_mode"`
	}
	_ = json.Unmarshal(input, &in)
	path := in.FilePath
	if path == "" {
		path = in.Notebook
	}
	if rel, err := filepath.Rel(root, path); err == nil && path != "" && !strings.HasPrefix(rel, "..") {
		path = rel
	}
	encode := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	switch name {
	case "Bash":
		return "shell", encode(map[string]string{"command": in.Command})
	case "Read":
		return "read_file", encode(map[string]string{"path": path})
	case "Edit", "MultiEdit":
		return "edit_file", encode(map[string]string{"path": path, "old_text": in.Old, "new_text": in.New})
	case "NotebookEdit":
		if in.Mode == "delete" {
			in.Source = ""
		}
		// No old_text: an empty one would read as creating the file.
		return "edit_file", encode(map[string]string{"path": path, "new_text": in.Source})
	case "Write":
		return "edit_file", encode(map[string]string{"path": path, "old_text": "", "new_text": in.Content})
	}
	return name, string(input)
}

// claudeTarget is what a call being written is about, with a path inside
// the workspace shown relative to it.
func claudeTarget(root, arguments string) string {
	target := toolTarget(arguments)
	if rel, err := filepath.Rel(root, target); err == nil && filepath.IsAbs(target) && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return target
}

// claudeDiff rebuilds a unified diff from the structured patch Claude Code
// attaches to an edit's result.
func claudeDiff(path string, result json.RawMessage) string {
	var r struct {
		Patch []struct {
			OldStart, OldLines, NewStart, NewLines int
			Lines                                  []string
		} `json:"structuredPatch"`
		Type    string `json:"type"`
		Content string `json:"content"`
	}
	if json.Unmarshal(result, &r) != nil {
		return ""
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "--- a/%s\n+++ b/%s\n", path, path)
	if len(r.Patch) == 0 {
		if r.Type != "create" || r.Content == "" {
			return ""
		}
		lines := strings.Split(strings.TrimRight(r.Content, "\n"), "\n")
		fmt.Fprintf(&builder, "@@ -0,0 +1,%d @@\n", len(lines))
		for _, line := range lines {
			builder.WriteString("+" + line + "\n")
		}
		return builder.String()
	}
	for _, hunk := range r.Patch {
		fmt.Fprintf(&builder, "@@ -%d,%d +%d,%d @@\n", hunk.OldStart, hunk.OldLines, hunk.NewStart, hunk.NewLines)
		for _, line := range hunk.Lines {
			builder.WriteString(line + "\n")
		}
	}
	return builder.String()
}

// claudeText flattens a tool result's content: a string, or text blocks.
func claudeText(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	var blocks []claudeBlock
	_ = json.Unmarshal(content, &blocks)
	var parts []string
	for _, claudeBlockValue := range blocks {
		if claudeBlockValue.Type == "text" {
			parts = append(parts, claudeBlockValue.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// claudePrompt is a user message in Claude Code's input format.
func claudePrompt(messageValue Message, preface string) string {
	content := []any{}
	if text := preface + messageValue.Content; text != "" {
		content = append(content, map[string]any{"type": "text", "text": text})
	}
	for _, imagePart := range messageValue.Images {
		content = append(content, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": imagePart.Mime, "data": imagePart.Data}})
	}
	line, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": content}})
	return string(line)
}

// claudeTurnNote goes before the turn's prompt: the TODO list as it stands
// and the tools the user's message mentions.
func claudeTurnNote(cfg Config, prompt Message) string {
	note := mentionNote(cfg, prompt.Content)
	if todo := todoSnapshot(cfg); todo != "" {
		note += "\n[1loop TODO list now]" + todo + "\n[End of the TODO list]"
	}
	if note == "" {
		return ""
	}
	return "[1loop context, not a user request]" + note + "\n\n"
}

// harnessBaseInstructions are the 1loop rules shared by CLI harnesses
// (Claude Code and Antigravity): workspace AGENTS.md, scratch, citations,
// calculations, TODOs, goals, wrap-up, subchat context and model identity.
func harnessBaseInstructions(cfg Config) string {
	return mobileInstructions(cfg) + workspaceInstructions(cfg) + scratchInstructions(cfg) + citationInstructions + calculationInstructions + todoInstructions(cfg) + goalInstructions(cfg) + wrapUpInstructions(cfg) + subchatParentInstructions(cfg) + modelNote(cfg)
}

// claudeCodeGuidance settles where Claude Code's own instructions and 1loop's
// meet: two memories, two shells and two attribution lines (#211).
func claudeCodeGuidance(cfg Config) string {
	var guidance []string
	if memoryInstructions(cfg) != "" {
		guidance = append(guidance, "Memory: Claude Code's auto-memory and CLAUDE.md files are off in 1loop. Save what you learn about the user with mcp__1loop_todo__memory, which every model 1loop runs reads, and project facts in AGENTS.md.")
	}
	if cfg.ProjectTools == nil && cfg.toolAvailable("terminal_command") {
		guidance = append(guidance, "Shells: Claude Code's Bash tool and 1loop's terminals run in the same environment. Use Bash for commands whose output you need; use a terminal when the user should see or reach the program: interactive programs, TUIs, servers and long watches. Bash follows Claude Code's permission rules, terminals follow 1loop's approval mode: neither is a way around the other's refusal.")
	}
	if cfg.Todo != nil {
		guidance = append(guidance, "1loop's other tools (mcp__1loop_todo__*: memory, settings, subchats, other chats, browser, terminals, phone, computer, GitHub) are deferred: load the ones a task needs with ToolSearch. Each one's description carries its rules.")
	}
	guidance = append(guidance, "Tools: prefer a dedicated tool (Read, Edit, the GitHub and browser tools…) to a shell command doing the same, and send independent calls together in one response, where they run side by side.")
	guidance = append(guidance, "Attribution: keep the lines Claude Code asks for (Co-Authored-By, Generated with Claude Code). When the project or the user also asks for an Assisted-by line, add it as well: one does not replace the other.")
	return "\n\n" + strings.Join(guidance, "\n")
}

// diffLines writes text as removed (-) or added (+) lines of a diff.
func diffLines(builder *strings.Builder, sign, text string) {
	if text == "" {
		return
	}
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		builder.WriteString(sign + line + "\n")
	}
}

// claudeRelPath is a tool's path, relative to the workspace when inside it.
func claudeRelPath(root, path string) string {
	if rel, err := filepath.Rel(root, path); err == nil && path != "" && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return path
}

// claudeMultiEditApproval shows every edit of a MultiEdit, each a hunk
// (#240): its edits list, not old_string/new_string, holds the change.
func claudeMultiEditApproval(root string, input json.RawMessage) (title, preview string) {
	var in struct {
		FilePath string `json:"file_path"`
		Edits    []struct {
			Old        string `json:"old_string"`
			New        string `json:"new_string"`
			ReplaceAll bool   `json:"replace_all"`
		} `json:"edits"`
	}
	_ = json.Unmarshal(input, &in)
	path := claudeRelPath(root, in.FilePath)
	var builder strings.Builder
	fmt.Fprintf(&builder, "--- a/%s\n+++ b/%s\n", path, path)
	for i, edit := range in.Edits {
		all := ""
		if edit.ReplaceAll {
			all = ", every occurrence"
		}
		fmt.Fprintf(&builder, "@@ edit %d of %d%s @@\n", i+1, len(in.Edits), all)
		diffLines(&builder, "-", edit.Old)
		diffLines(&builder, "+", edit.New)
	}
	return "Apply changes to " + path + "?", builder.String()
}

// claudeNotebookApproval shows which cell a NotebookEdit changes, its source
// now (read from the notebook) and after (#240).
func claudeNotebookApproval(root string, input json.RawMessage) (title, preview string) {
	var in struct {
		Notebook string `json:"notebook_path"`
		CellID   string `json:"cell_id"`
		Source   string `json:"new_source"`
		CellType string `json:"cell_type"`
		Mode     string `json:"edit_mode"`
	}
	_ = json.Unmarshal(input, &in)
	path := claudeRelPath(root, in.Notebook)
	full := in.Notebook
	if !filepath.IsAbs(full) {
		full = filepath.Join(root, full)
	}
	old, oldType := notebookCell(full, in.CellID)
	if in.CellType == "" {
		in.CellType = oldType
	}
	if in.Mode == "" {
		in.Mode = "replace"
	}
	cell := "cell " + in.CellID
	if in.CellID == "" {
		cell = "the first cell"
	}
	var what string
	switch in.Mode {
	case "insert":
		what = "insert a new " + in.CellType + " cell after " + cell
		if in.CellID == "" {
			what = "insert a new " + in.CellType + " cell at the start"
		}
		old = ""
	case "delete":
		what, in.Source = "delete "+cell, ""
	default:
		what = "replace " + cell
		if in.CellType != "" {
			what += " (" + in.CellType + ")"
		}
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "--- a/%s\n+++ b/%s\n@@ %s @@\n", path, path, what)
	diffLines(&builder, "-", old)
	diffLines(&builder, "+", in.Source)
	return "Apply changes to " + path + "?", builder.String()
}

// notebookCell is the source and type of a notebook's cell, by its id or,
// as Claude Code also accepts, "cell-N" for the Nth (from 0).
func notebookCell(path, id string) (source, cellType string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	var notebook struct {
		Cells []struct {
			ID     string          `json:"id"`
			Type   string          `json:"cell_type"`
			Source json.RawMessage `json:"source"`
		} `json:"cells"`
	}
	if json.Unmarshal(data, &notebook) != nil {
		return "", ""
	}
	index := -1
	for i, cell := range notebook.Cells {
		if cell.ID == id {
			index = i
		}
	}
	if n, err := strconv.Atoi(strings.TrimPrefix(id, "cell-")); index < 0 && err == nil && strings.HasPrefix(id, "cell-") {
		index = n
	}
	if id == "" {
		index = 0
	}
	if index < 0 || index >= len(notebook.Cells) {
		return "", ""
	}
	cell := notebook.Cells[index]
	var lines []string
	if json.Unmarshal(cell.Source, &lines) == nil {
		return strings.Join(lines, ""), cell.Type
	}
	_ = json.Unmarshal(cell.Source, &source)
	return source, cell.Type
}

// claudeApproval words a permission request like 1loop's own tools do.
func claudeApproval(root, name string, input json.RawMessage) (title, preview string) {
	switch name {
	case "MultiEdit":
		return claudeMultiEditApproval(root, input)
	case "NotebookEdit":
		return claudeNotebookApproval(root, input)
	}
	tool, args := claudeTool(root, name, input)
	path, command, _ := ToolArgs(args)
	switch tool {
	case "shell":
		return "Run command?", root + "\n\n$ " + command
	case "edit_file":
		var in struct {
			Old string `json:"old_text"`
			New string `json:"new_text"`
		}
		_ = json.Unmarshal([]byte(args), &in)
		var builder strings.Builder
		fmt.Fprintf(&builder, "--- a/%s\n+++ b/%s\n", path, path)
		for _, line := range strings.Split(in.Old, "\n") {
			if in.Old != "" {
				builder.WriteString("-" + line + "\n")
			}
		}
		for _, line := range strings.Split(in.New, "\n") {
			builder.WriteString("+" + line + "\n")
		}
		return "Apply changes to " + path + "?", builder.String()
	}
	var pretty map[string]any
	_ = json.Unmarshal(input, &pretty)
	return "Allow " + name + "?", JSONText(pretty)
}

// runningAsRoot: Claude Code refuses --dangerously-skip-permissions as root.
var runningAsRoot = func() bool { return os.Geteuid() == 0 }

// claudePermissionArgs is the approval mode's Claude Code flags. Auto mode:
// Claude Code's own judge decides, and what it still asks reaches the user
// like any other permission request. YOLO mode skips its permission checks,
// but not with CLAUDE_CODE_EVEN_MORE_DANGEROUSLY_SKIP_PERMISSIONS, which lets
// through commands no normal use needs; as root, where Claude Code refuses
// the flag, 1loop approves each request instead.
func claudePermissionArgs(cfg Config) []string {
	switch {
	case cfg.ApprovalMode == "auto":
		return []string{"--permission-mode", "auto"}
	case cfg.ApprovalMode == "yolo" && !runningAsRoot():
		return []string{"--dangerously-skip-permissions"}
	}
	return nil
}

// claudeSessionArgs are the arguments that pick Claude Code's session: the
// chat's own, resumed, or for a forked subchat's first turn its parent's,
// resumed with --fork-session so the cached prefix is read rather than
// re-sent. forked says the latter. Claude Code keeps sessions by folder and
// login: a fork in another folder (its own worktree) or login cannot.
func claudeSessionArgs(cfg Config) (args []string, forked bool) {
	if session := HarnessSession(cfg); session != "" {
		return []string{"--resume", session}, false
	}
	if cfg.ForkSession == "" || cfg.ForkWorkspace != cfg.Workspace || sessionLogin(cfg.ForkSession) != cfg.claudeLogin() {
		return nil, false
	}
	id, _, _ := strings.Cut(cfg.ForkSession, "@")
	return []string{"--resume", id, "--fork-session"}, true
}

// runClaudeCode runs one task in Claude Code: the last message of history
// is the prompt, sent in the chat's Claude Code session (cfg.Session) when
// it has one. Steered messages are written to Claude Code while it works,
// which folds them into the turn; queued ones start the next turn.
func (backend *App) runClaudeCode(ctx context.Context, cfg Config, history []Message, inboxValue Inbox, emit emitter) error {
	if len(history) == 0 {
		return fmt.Errorf("Nothing to send")
	}
	if strings.HasPrefix(cfg.Session, agySessionPrefix) { // not an Antigravity conversation
		// Only that is cleared: the reference keeps its login, without
		// which a separate account's session would not be resumed (#483).
		cfg.Session = ""
	}
	ctx = toolContext(ctx, cfg)
	// On the phone, and in a chat on an SSH machine, Claude Code's own tools
	// would run outside the project: on the phone's Debian, or on this
	// computer instead of the machine. 1loop's tools take their place, over
	// MCP, and run where the project is (#585).
	machineDir := "" // on a machine, the local folder Claude Code starts in
	if cfg.Machine != nil {
		var err error
		if machineDir, err = claudeMachineDir(cfg); err != nil {
			return err
		}
	}
	if os.Getenv("ONELOOP_PROJECT_LAUNCHER") != "" || cfg.Machine != nil {
		cfg.ProjectTools = func(operation context.Context, name string, raw json.RawMessage) (PanelToolResult, error) {
			// Claude's permission handler has already approved this MCP call.
			operation = context.WithValue(operation, approvalContextKey{}, approvalPolicy{yolo: true})
			if machineDir != "" {
				raw = machineArgs(raw, machineDir, cfg.Workspace)
			}
			call := ToolCall{ID: core.Identifier()}
			call.Function.Name, call.Function.Arguments = name, string(raw)
			outcome := backend.executeTool(operation, cfg.Workspace, call, func(event string, value any) {
				if event != "tool" && event != "tool_exec" && event != "tool_output" {
					emit(event, value)
				}
			})
			return PanelToolResult{Text: outcome.Output, Images: outcome.Images}, outcome.Err
		}
	}
	args := append([]string{"--include-partial-messages", "--permission-prompt-tool", "stdio"}, claudePermissionArgs(cfg)...)
	if cfg.Machine != nil && os.Getenv("ONELOOP_PROJECT_LAUNCHER") == "" {
		// WebSearch runs on Anthropic's servers, as on the phone (claudeCommand).
		args = append(args, "--tools", "WebSearch")
	}
	if cfg.Assistant != nil { // its tools are the host's plus Anthropic's WebSearch
		args = append(args, "--tools", "WebSearch")
	} else if claudeDisabledTools != "" {
		args = append(args, "--disallowedTools", claudeDisabledTools)
	}
	if cfg.Model != "" && cfg.Model != "default" {
		args = append(args, "--model", cfg.Model)
	}
	if cfg.Effort != "" {
		args = append(args, "--effort", cfg.Effort)
	}
	session := HarnessSession(cfg)
	sessionArgs, forked := claudeSessionArgs(cfg)
	// The same for every turn of the session, so that Claude Code's cached
	// prompt holds: what changes (the TODO list, the tools the message
	// mentions) goes with the prompt, and the rules of a deferred tool in its
	// own description, read when the tool is loaded.
	appendPrompt := harnessBaseInstructions(cfg)
	if cfg.Machine != nil {
		appendPrompt += "\n\nClaude Code's own Bash, Read, Edit, Write, Glob and Grep tools are off in this chat: they would run on the user's computer, not on " + cfg.Machine.Label() + ". The project is " + cfg.Workspace + " on the machine; the working directory Claude Code reports is an empty folder of the user's computer that stands for it. Use 1loop's MCP tools for all project work: shell, read_file, list_directory, search_files, edit_file, apply_patch and the terminals run on the machine. Use recall to retrieve older conversation details. Your own context compaction remains managed by Claude Code."
	} else if cfg.ProjectTools != nil {
		appendPrompt += "\n\nUse 1loop's MCP shell, read_file, list_directory, edit_file and apply_patch tools for project work. Follow the phone's selected execution policy and stay strictly inside the requested project. Use recall to retrieve older conversation details. Your own context compaction remains managed by Claude Code."
	}
	appendPrompt += claudeCodeGuidance(cfg)
	if cfg.Assistant != nil {
		args = append(args, "--append-system-prompt", "\n\n"+cfg.Assistant.Prompt+"\n\nYou are not a coding agent in this session: what the prompt above says of software tasks does not apply. Your tools are the mcp__1loop_todo__ ones and WebSearch.")
	} else if appendPrompt != "" {
		// 1loop's rules under their own heading, the user's text after them
		// under its own: one must not read as the other (#211).
		appendPrompt = "\n\n# 1loop\nYou run inside 1loop, an app that drives Claude Code. Its rules for this session:" + appendPrompt + userPreferenceInstructions(cfg)
		args = append(args, "--append-system-prompt", appendPrompt)
	}
	_, _, command := SlashCommand(history[len(history)-1].Content)
	// A process kept from the chat's last turn takes this one when nothing
	// that shaped it changed; a slash command, a fork or the phone's
	// launcher always gets its own.
	chat := cfg.ContextKey
	keep := chat != "" && !command && !forked && cfg.ProjectTools == nil
	key := claudeProcessKey(cfg, args)
	var process *claudeProcess
	if keep {
		process = takeClaude(chat, key, session)
	} else if chat != "" {
		DropClaudeProcess(chat)
	}
	if process != nil {
		platform.Devf("claude", "next turn in the kept process (session %s)", session)
		if process.binding != nil {
			process.binding.set(ctx, cfg, emit)
			// The tools may have changed since its last turn.
			request, _ := json.Marshal(map[string]any{"type": "control_request", "request_id": core.Identifier(), "request": map[string]string{"subtype": "mcp_reconnect", "serverName": "1loop_todo"}})
			process.send(string(request))
		}
	} else {
		args = append(args, sessionArgs...)
		var binding *todoMCPBinding
		var cleanup []func()
		if cfg.Todo != nil || cfg.Assistant != nil {
			binding = newTodoMCPBinding(ctx, cfg, emit)
			config, close, err := backend.startTodoMCP(binding)
			if err != nil {
				return err
			}
			cleanup = append(cleanup, close)
			args = append(args, "--mcp-config", config)
		}
		// The user's MCP servers, plugins and skills, for this session only.
		if cfg.Assistant == nil {
			extensionArgs, cleanExtensions := claudeExtensionArgs()
			cleanup = append(cleanup, cleanExtensions)
			args = append(args, extensionArgs...)
		} else { // none of the user's own MCP servers, hooks or project files
			args = append(args, "--strict-mcp-config", "--setting-sources", "")
		}
		// Its own context: a kept process outlives this turn's.
		dir := cfg.Workspace
		if machineDir != "" {
			// The workspace is a path on the machine: Claude Code starts in
			// an empty folder of this computer that stands for it.
			dir = machineDir
		}
		cmd, err := claudeCommand(context.WithoutCancel(ctx), cfg.ClaudeHome, dir, args...)
		if err != nil {
			for _, clean := range cleanup {
				clean()
			}
			return err
		}
		if cfg.CompactAt > 0 {
			cmd.Env = append(cmd.Env, fmt.Sprintf("CLAUDE_CODE_AUTO_COMPACT_WINDOW=%d", cfg.CompactAt))
		}
		logged := append([]string(nil), cmd.Args...)
		for i := 1; i < len(logged); i++ {
			if logged[i-1] == "--mcp-config" {
				logged[i] = "[1loop MCP config]"
			}
		}
		platform.Devf("claude", "start in %s: %s", cfg.Workspace, strings.Join(logged, " "))
		process, err = startClaudeProcess(cmd, key, binding, cleanup)
		if err != nil {
			return err
		}
		process.session = session
	}
	send, stderr := process.send, process.stderr
	// Stop: interrupt, then kill what is still there after 3 seconds.
	stopWatch := context.AfterFunc(ctx, func() { go process.end(true, 3*time.Second) })
	defer stopWatch()
	var failure error
	parked := false // the process waits for the chat's next turn
	defer func() {
		switch {
		case ctx.Err() != nil:
			<-process.done
		case failure != nil:
			// Billing and other run failures retain their immediate stop.
			process.kill()
		case parked:
			if process.binding != nil {
				// Between turns, its MCP server answers no tool call.
				canceled, cancel := context.WithCancel(context.Background())
				cancel()
				process.binding.set(canceled, cfg, func(string, any) {})
			}
			parkClaude(chat, process)
		default:
			process.end(false, 4*time.Second)
		}
	}()

	messages := append([]Message(nil), history...)
	prompt := messages[len(messages)-1]
	preface := ""
	budget := RecapBudget(cfg)
	if forked {
		// A forked subchat: the parent's session, resumed, already holds
		// the conversation.
	} else if session == "" && len(messages) > 1 {
		// A chat begun with another model: Claude Code starts a session
		// of its own, so it is told what was said before.
		preface = "[Earlier conversation in this chat, for context]\n" + core.TruncateText(levelText(messages[:len(messages)-1], LevelEverything, ModelContextWindow(cfg)), budget) + "\n[End of the earlier conversation]\n\n"
	} else if session != "" && cfg.HandoffSummary != "" {
		// Back after another model, the gap summarized as the user chose.
		preface = "[Since your last turn in this chat, the user continued with another model. Summary of what happened meanwhile]\n" + cfg.HandoffSummary + "\n[End of the summary]\n\n"
	} else if session != "" && cfg.ClaudeMark() > 0 && cfg.Recall != nil {
		// Back to Claude Code after another model: its session misses
		// what happened meanwhile, which it now reads before the prompt.
		if items, err := cfg.Recall(ctx); err == nil {
			end := len(items)
			if end > 0 && items[end-1].Kind == "user" {
				end-- // the prompt itself
			}
			if cfg.ClaudeMark() < end {
				preface = "[Since your last turn in this chat, the user continued with another model. What happened meanwhile]\n" + itemsText(items[cfg.ClaudeMark():end]) + "\n[End of what happened meanwhile]\n\n"
			}
		}
	}
	// A slash command goes as it is: a preface would make it a prompt. It
	// leaves the chat's session marks alone, so the next prompt still gets
	// what the session misses; without a session, the one Claude Code opens
	// for the command is not kept.
	if command {
		preface = ""
	}
	keepSession := !command || cfg.Session != ""
	// The host then records how many of the chat's items the session has seen.
	defer func() {
		if failure == nil && ctx.Err() == nil && !command {
			emit("session_synced", nil)
		}
	}()
	if !command {
		preface += claudeTurnNote(cfg, prompt)
	}
	emit("activity", Activity{State: "wait"})
	send(claudePrompt(prompt, preface))

	type pending struct {
		outcome ToolOutcome
		started time.Time
		name    string // Claude Code's name for the tool
		running bool   // false while Claude Code holds it back (claudeRunning)
	}
	var editNotes []string         // files whose edits the user changed, to tell Claude Code
	calls := map[string]*pending{} // tool calls without a result yet
	var queue []*pending           // the same, in the order the model asked for them
	// start marks the calls Claude Code runs now as started: it does not say
	// when it starts one, and a call held back behind a command would show
	// that command's time as its own (a failed Read "taking" 2 minutes).
	start := func() {
		names := make([]string, len(queue))
		for i, p := range queue {
			names[i] = p.name
		}
		for _, p := range queue[:claudeRunning(names)] {
			if !p.running {
				p.running, p.started = true, time.Now()
				emit("tool_exec", p.outcome)
			}
		}
	}
	type claudeStreamCall struct {
		name string
		args strings.Builder
	}
	streaming := map[int]*claudeStreamCall{} // tool calls being written, by block index
	sawText := false                         // the current text arrived as deltas
	status := &announcer{emit: emit}
	usage := 0
	tally := &callTally{cfg: cfg}
	defer tally.flush()
	answered := false // a turn ended: commands such as /rename answer nothing
	// Between two turns Claude Code is idle: either the task is over, or it
	// waits for what it left running in the background (a command started
	// with run_in_background, a Monitor) and will start a turn of its own
	// when that reports. Its input stays open meanwhile, so that turn can
	// still ask for a permission and the user can still send a message.
	idle := false
	var idleSince time.Time
	// The window by category, asked when a turn ends: Claude Code's input
	// stays open until it answers (or for five seconds), since it exits
	// with its last turn.
	var contextAsked time.Time
	var claudeTools []string // Claude Code's own tools, from its init (claudeOwnTools)
	var background []string  // what Claude Code runs in the background
	waitBackground := func() {
		switch len(background) {
		case 0:
		case 1:
			status.set(Activity{State: "background", Detail: background[0]})
		default:
			status.set(Activity{State: "background", Detail: fmt.Sprintf("%d background tasks", len(background))})
		}
	}
	// The TODO snapshot in the instructions is the list at launch: a
	// message added while Claude works carries the list when it changed.
	todoSent := ""
	if !command {
		todoSent = todoSnapshot(cfg)
	}
	var todo todoWatch
	// endCheck is the TODO check at a turn's end, but not while Claude Code
	// waits for what it left running: that work wakes the model, and the
	// check comes at the end of the turn it starts. Sent before, it told the
	// model to stop while it waited.
	endCheck := func() string {
		if len(background) > 0 {
			return ""
		}
		return todo.endReminder(cfg)
	}
	// An outage (outage_harness.go): what was being written when the
	// connection broke, and the interrupt that ends the stuck request.
	watch := newHarnessWatch(ctx, cfg)
	var unfinished strings.Builder
	interrupting := false
	awaitsModel := func() bool {
		names := make([]string, len(queue))
		for i, p := range queue {
			names[i] = p.name
		}
		return claudeAwaitsModel(names)
	}
	keepUnfinished := func() {
		if unfinished.Len() > 0 {
			messages = append(messages, Message{Role: "assistant", Content: unfinished.String()})
			unfinished.Reset()
			sawText = false
			emit("message_end", nil)
		}
	}
	dropSearches := func() { // they will never answer
		for _, p := range queue {
			p.outcome.Err, p.outcome.Elapsed = errConnectionCut, time.Since(p.started)
			emit("tool_result", p.outcome)
		}
		clear(calls)
		queue = nil
	}
	goOn := func() {
		message := continueAfterOutage(unfinished.String())
		keepUnfinished()
		messages = append(messages, message)
		emit("history", append([]Message(nil), messages...))
		send(claudePrompt(message, ""))
	}
	sign := func() {
		if interrupting {
			return // the rest of the request being ended
		}
		if watch.out() {
			status.last = Activity{} // the line under the chat says "offline"
		}
		watch.sign()
	}
	inject := func(messageValue Message) {
		idle = false
		messages = append(messages, messageValue)
		emit("injected", messageValue)
		if len(calls) == 0 { // a command still running keeps its line: Claude Code reads the message after it
			status.set(Activity{State: "wait"})
		}
		preface := ""
		if todo := todoSnapshot(cfg); todo != todoSent {
			preface, todoSent = "[1loop TODO list now]"+todo+"\n[End of the TODO list]\n\n", todo
		}
		send(claudePrompt(messageValue, preface))
	}

	// The output is read apart (claudeProcess), so the loop below can also
	// watch the clock (an idle Claude Code says nothing) and the Stop button.
	lines := process.lines
	githubChanges := githubconnector.Default.Changes()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for failure == nil && !parked {
		var line []byte
		select {
		case <-githubChanges:
			githubChanges = githubconnector.Default.Changes()
			request, _ := json.Marshal(map[string]any{"type": "control_request", "request_id": core.Identifier(), "request": map[string]string{"subtype": "mcp_reconnect", "serverName": "1loop_todo"}})
			send(string(request))
			continue
		case <-cfg.CapabilitiesChanged:
			request, _ := json.Marshal(map[string]any{"type": "control_request", "request_id": core.Identifier(), "request": map[string]string{"subtype": "mcp_reconnect", "serverName": "1loop_todo"}})
			send(string(request))
			continue
		case <-ctx.Done():
			platform.Devf("claude", "stop asked: interrupting the input stream and waiting for shutdown")
			return ctx.Err()
		case <-tick.C:
			switch watch.tick(time.Now(), !idle && awaitsModel()) {
			case outageNudge:
				if watch.ended {
					goOn()
				} else {
					interrupting = true
					send(`{"type":"control_request","request_id":"1loop-outage","request":{"subtype":"interrupt"}}`)
				}
			case outageRestart:
				dropSearches()
				keepUnfinished()
				failure = errNotResumed
			}
			if watch.out() { // cut off from its model: nothing more is asked of it
				if cfg.Pause.asked() && len(calls) == 0 && failure == nil {
					keepUnfinished()
					failure = ErrPaused
				}
				continue
			}
			if extras := inboxValue.Steer(); len(extras) > 0 {
				for _, extra := range extras {
					inject(extra)
				}
			} else if !idle {
				continue
			} else if len(background) > 0 {
				continue // the task still waits for its background work: the queue too (#433)
			} else if next, ok := inboxValue.Next(); ok {
				inject(next)
			} else if len(background) == 0 && time.Since(idleSince) > 600*time.Millisecond && (contextAsked.IsZero() || time.Since(contextAsked) > 5*time.Second) {
				idle = false
				if keep {
					// Nothing runs, nothing waits: the turn is over, and the
					// process waits for the chat's next one.
					parked = true
					continue
				}
				platform.Devf("claude", "nothing runs, nothing waits: closing its input")
				process.finish(false) // nothing runs, nothing waits: the task is over
			}
			continue
		case next, more := <-lines:
			if !more {
				lines = nil
			}
			line = next
		}
		if lines == nil {
			break
		}
		var claudeEventValue claudeEvent
		if json.Unmarshal(line, &claudeEventValue) != nil {
			platform.Devf("claude", "unreadable line: %s", platform.DevText(string(line), 160))
			continue
		}
		if platform.Dev != nil && claudeEventValue.Type != "stream_event" {
			platform.Devf("claude", "%s %s, %d bytes, idle %v, background tasks %d", claudeEventValue.Type, claudeEventValue.Subtype, len(line), idle, len(background))
		}
		if claudeEventValue.Parent != nil && claudeEventValue.Type != "result" {
			continue // a subagent's own stream: its outcome comes as the Agent tool's result
		}
		switch claudeEventValue.Type {
		case "stream_event", "assistant", "user", "control_request":
			idle = false // a turn is running
		}
		if claudeEventValue.Type == "control_response" && !contextAsked.IsZero() {
			var answer struct {
				Response struct {
					RequestID string             `json:"request_id"`
					Response  claudeContextUsage `json:"response"`
				} `json:"response"`
			}
			if json.Unmarshal(line, &answer) == nil && answer.Response.RequestID == "1loop-context" {
				contextAsked = time.Time{}
				if answer.Response.Response.MaxTokens > 0 {
					usage := answer.Response.Response.usage()
					usage.ClaudeTools = claudeTools
					emit("context_usage", usage)
				}
				continue
			}
		}
		switch claudeEventValue.Type {
		case "system":
			switch claudeEventValue.Subtype {
			case "compact_boundary":
				// Claude owns compaction; send the live task position through its
				// supported input stream without replacing its session context.
				if reminder := todoResumeReminder(cfg); reminder != "" {
					todoSent = todoSnapshot(cfg)
					message := Message{Role: "user", Internal: true, Content: reminder}
					messages = append(messages, message)
					send(claudePrompt(message, ""))
					emit("context_note", "Context compacted · "+todoCurrentStep(cfg))
				}
			case "background_tasks_changed":
				background = background[:0]
				for _, task := range claudeEventValue.Tasks {
					background = append(background, task.Description)
				}
				if idle {
					idleSince = time.Now() // a finished task reports: its turn comes next
					waitBackground()
				}
			case "init":
				claudeTools = claudeOwnTools(claudeEventValue.Tools)
				if claudeEventValue.APIKeySource != "" && claudeEventValue.APIKeySource != "none" {
					failure = fmt.Errorf("Claude Code is not using your subscription here (credentials: %s). 1loop stopped before anything was billed to an API key.", claudeEventValue.APIKeySource)
				}
				if claudeEventValue.SessionID != "" {
					process.session = claudeEventValue.SessionID
				}
				if claudeEventValue.SessionID != "" && keepSession {
					emit("session", claudeSessionRef(cfg.ClaudeHome, claudeEventValue.SessionID))
				}
			case "status":
				switch {
				case watch.out(): // its retries change nothing to what the chat says
				case claudeEventValue.Status == "requesting":
					idle = false
					status.set(Activity{State: "wait"})
				case claudeEventValue.Status == "compacting":
					// Claude Code says when it starts compacting, automatically or
					// on /compact: the chat shows it while it lasts, not only the
					// "Context compacted" note once it is over.
					idle = false
					status.set(Activity{State: "compact"})
				case claudeEventValue.Status == "" && status.last.State == "compact":
					status.set(Activity{State: "wait"}) // the compaction is over
				}
			case "api_retry":
				if claudeEventValue.ErrorStatus == 0 {
					watch.suspect = true // no answer at all: the connection
				}
				if !watch.out() {
					emit("notice", "Claude Code is retrying the request…")
				}
			}
		case "rate_limit_event":
			if claudeEventValue.RateLimit != nil {
				if claudeEventValue.RateLimit.IsUsingOverage {
					failure = fmt.Errorf("Claude Code started drawing on extra usage, beyond your plan's limits. 1loop stopped the task.")
				} else if claudeEventValue.RateLimit.Status == "rejected" {
					var reset time.Time
					if at := claudeEventValue.RateLimit.ResetsAt; at > 0 {
						if at > 100000000000 {
							reset = time.UnixMilli(at)
						} else {
							reset = time.Unix(at, 0)
						}
					}
					failure = &RateLimitError{Cause: fmt.Errorf("Claude Code reached a usage limit."), Reset: reset}
				}
				emit("plan", PlanUsage{FiveHour: claudeEventValue.RateLimit.Windows["five_hour"].Utilization, Week: claudeEventValue.RateLimit.Windows["seven_day"].Utilization})
			}
		case "stream_event":
			if claudeEventValue.Event == nil {
				break
			}
			sign()
			switch claudeEventValue.Event.Type {
			case "content_block_start":
				switch claudeEventValue.Event.ContentBlock.Type {
				case "thinking":
					status.set(Activity{State: "think"})
				case "tool_use":
					call := &claudeStreamCall{name: claudeEventValue.Event.ContentBlock.Name}
					streaming[claudeEventValue.Event.Index] = call
					tool, _ := claudeTool(cfg.Workspace, call.name, nil)
					status.set(Activity{State: "call", Tool: tool})
				}
			case "content_block_delta":
				switch claudeEventValue.Event.Delta.Type {
				case "thinking_delta":
					status.set(Activity{State: "think"})
				case "text_delta":
					if claudeEventValue.Event.Delta.Text != "" {
						sawText = true
						unfinished.WriteString(claudeEventValue.Event.Delta.Text)
						status.last = Activity{State: "write"} // the delta itself tells the interface
						emit("delta", claudeEventValue.Event.Delta.Text)
					}
				case "input_json_delta":
					if call := streaming[claudeEventValue.Event.Index]; call != nil && status.last.Detail == "" {
						call.args.WriteString(claudeEventValue.Event.Delta.PartialJSON)
						tool, _ := claudeTool(cfg.Workspace, call.name, nil)
						status.set(Activity{State: "call", Tool: tool, Detail: claudeTarget(cfg.Workspace, call.args.String())})
					}
				}
			case "message_start":
				streaming = map[int]*claudeStreamCall{}
				tally.seeClaude(claudeEventValue.Event.Message)
			case "message_delta":
				if u := claudeEventValue.Event.Usage; u != nil {
					tally.see(tally.id, "", u.Input, u.Output, u.CacheRead, u.CacheCreation)
				}
			}
		case "assistant":
			if claudeEventValue.Message == nil {
				break
			}
			tally.seeClaude(claudeEventValue.Message)
			if n := claudeEventValue.Message.Usage.Input + claudeEventValue.Message.Usage.CacheCreation + claudeEventValue.Message.Usage.CacheRead; n > 0 {
				usage = n
				emit("usage", n)
			}
			var blocks []claudeBlock
			_ = json.Unmarshal(claudeEventValue.Message.Content, &blocks)
			if claudeEventValue.Message.Model == claudeSynthetic {
				if len(blocks) > 0 && networkText(blocks[0].Text) {
					break // Claude Code's own words on the outage, not the model's
				}
			} else {
				sign()
				if !interrupting {
					watch.progress()
				}
			}
			for _, claudeBlockValue := range blocks {
				switch claudeBlockValue.Type {
				case "text":
					unfinished.Reset()
					if !sawText && claudeBlockValue.Text != "" { // no partial messages: show it whole
						emit("delta", claudeBlockValue.Text)
					}
					sawText = false
					messages = append(messages, Message{Role: "assistant", Content: claudeBlockValue.Text, Usage: usage})
					emit("message_end", nil)
				case "tool_use":
					tool, arguments := claudeTool(cfg.Workspace, claudeBlockValue.Name, claudeBlockValue.Input)
					todo.observe(tool)
					pendingValue := &pending{outcome: ToolOutcome{ID: claudeBlockValue.ID, Name: tool, Args: arguments}, started: time.Now(), name: claudeBlockValue.Name}
					calls[claudeBlockValue.ID] = pendingValue
					queue = append(queue, pendingValue)
					emit("tool", pendingValue.outcome)
					start()
				}
			}
		case "control_request":
			if claudeEventValue.Request == nil || claudeEventValue.Request.Subtype != "can_use_tool" {
				break
			}
			if claudeEventValue.Request.ToolName == "AskUserQuestion" {
				// The questions are the user's to answer, not a permission:
				// 1loop asks them in every approval mode.
				line, _ := json.Marshal(map[string]any{"type": "control_response", "response": map[string]any{
					"subtype": "success", "request_id": claudeEventValue.RequestID, "response": backend.claudeAskUser(ctx, claudeEventValue.Request.Input, emit)}})
				send(string(line))
				break
			}
			title, preview := claudeApproval(cfg.Workspace, claudeEventValue.Request.ToolName, claudeEventValue.Request.Input)
			if cfg.Machine != nil && cfg.ProjectTools != nil && strings.HasPrefix(claudeEventValue.Request.ToolName, "mcp__1loop_todo__") && isProjectMCPTool(cfg, strings.TrimPrefix(claudeEventValue.Request.ToolName, "mcp__1loop_todo__")) {
				preview = cfg.Machine.Label() + ": " + preview // as 1loop's own approvals name it (shellApproval)
			}
			response := map[string]any{"behavior": "deny", "message": "The user denied this action."}
			name := strings.TrimPrefix(claudeEventValue.Request.ToolName, "mcp__1loop_todo__")
			// An edit's file can be reviewed, and its text changed (#242).
			var review *ReviewFile
			var edited json.RawMessage
			if cfg.ProjectTools == nil && cfg.MachineID == "" {
				review = claudeReview(cfg.Workspace, claudeEventValue.Request.ToolName, claudeEventValue.Request.Input)
			}
			ask := func() bool {
				var files []ReviewFile
				if review != nil {
					files = []ReviewFile{*review}
				}
				answer := backend.confirmEdits(ctx, emit, title, preview, files)
				if note := strings.TrimSpace(answer.Note); note != "" && !answer.Allow {
					response["message"] = "The user denied this action: " + note
				}
				if review != nil && answer.Allow {
					if text, changed := answer.text(review.Path, review.After); changed {
						input, err := claudeEditedInput(claudeEventValue.Request.ToolName, claudeEventValue.Request.Input, review, text)
						if err != nil { // never the text the user replaced
							response["message"] = "The user's own changes to this edit could not be applied: " + err.Error()
							return false
						}
						edited = input
					}
				}
				return answer.Allow
			}
			projectRead := cfg.ProjectTools != nil && (name == "read_file" || name == "list_directory" || name == "search_files" || name == "command_output" || name == "recall" || name == "request_user_input")
			if projectRead || claudeEventValue.Request.ToolName == "WebSearch" || claudeEventValue.Request.ToolName == "mcp__1loop_todo__update_todo" || claudeEventValue.Request.ToolName == "mcp__1loop_todo__wrap_up" || claudeEventValue.Request.ToolName == "mcp__1loop_todo__memory" || claudeEventValue.Request.ToolName == "mcp__1loop_todo__settings" || claudeEventValue.Request.ToolName == "mcp__1loop_todo__subchat" || claudeEventValue.Request.ToolName == "mcp__1loop_todo__chats" || name == "change_directory" || name == "request_directory" || isGoalTool(name) || cfg.Assistant.has(name) || (claudeEventValue.Request.ToolName == "mcp__1loop_todo__computer_use" && !computerNeedsApproval(claudeEventValue.Request.Input)) || strings.HasPrefix(claudeEventValue.Request.ToolName, "mcp__1loop_todo__browser_") || (strings.HasPrefix(claudeEventValue.Request.ToolName, "mcp__1loop_todo__terminal_") && !terminalNeedsApproval(strings.TrimPrefix(claudeEventValue.Request.ToolName, "mcp__1loop_todo__"), claudeEventValue.Request.Input)) || ask() {
				response = map[string]any{"behavior": "allow", "updatedInput": claudeEventValue.Request.Input}
				if edited != nil {
					response["updatedInput"] = edited
					editNotes = append(editNotes, review.Path)
				}
				for _, p := range calls { // the approved call starts now
					if p.running {
						p.started = time.Now()
						emit("tool_exec", p.outcome)
					}
				}
			}
			line, _ := json.Marshal(map[string]any{"type": "control_response", "response": map[string]any{
				"subtype": "success", "request_id": claudeEventValue.RequestID, "response": response}})
			send(string(line))
		case "user":
			if claudeEventValue.Message == nil {
				break
			}
			var blocks []claudeBlock
			_ = json.Unmarshal(claudeEventValue.Message.Content, &blocks)
			for _, b := range blocks {
				p := calls[b.ToolUseID]
				if b.Type != "tool_result" || p == nil {
					continue
				}
				watch.progress()
				delete(calls, b.ToolUseID)
				queue = slices.DeleteFunc(queue, func(q *pending) bool { return q == p })
				p.outcome.Output, p.outcome.Images = claudeResult(b.Content)
				p.outcome.Elapsed = time.Since(p.started)
				if b.IsError {
					p.outcome.Err = errors.New(FirstLine(p.outcome.Output))
				} else if p.outcome.Name == "edit_file" {
					path, _, _ := ToolArgs(p.outcome.Args)
					p.outcome.Diff = claudeDiff(path, claudeEventValue.ToolUseResult)
				} else if p.outcome.Name == "memory" {
					p.outcome.Diff = memoryDiff(p.outcome.Output)
				}
				// Kept in the chat's history as a call and its result, so a
				// model that takes over knows what Claude Code did.
				call := ToolCall{ID: b.ToolUseID, Type: "function"}
				call.Function.Name, call.Function.Arguments = p.outcome.Name, p.outcome.Args
				messages = append(messages, Message{Role: "assistant", ToolCalls: []ToolCall{call}},
					Message{Role: "tool", ToolCallID: b.ToolUseID, Content: inputToolOutput(cfg, p.outcome), Images: p.outcome.Images})
				messages = slimHistoryImages(messages, 4)
				emit("tool_result", p.outcome)
				start() // the next ones in Claude Code's queue, if any
			}
			// The result shows Claude Code the text written, not that it is
			// the user's.
			if len(editNotes) > 0 && len(calls) == 0 {
				message := Message{Role: "user", Internal: true, Content: "[1loop] The user edited your proposal before approving it: " + strings.Join(editNotes, ", ") + ". What is in the file is their version: keep it, and read the file again before changing it."}
				editNotes = nil
				messages = append(messages, message)
				send(claudePrompt(message, ""))
				emit("context_note", "Told the model about your edits")
			}
			if cfg.Pause.asked() && len(calls) == 0 {
				failure = ErrPaused // the deferred kill stops it between two steps
				emit("history", append([]Message(nil), messages...))
				return failure
			}
			// The gap between two tool calls: steered messages go in now.
			for _, extra := range inboxValue.Steer() {
				inject(extra)
			}
			if reminder := todo.reminder(cfg); reminder != "" && len(calls) == 0 {
				message := Message{Role: "user", Internal: true, Content: reminder}
				messages = append(messages, message)
				send(claudePrompt(message, ""))
				emit("context_note", "TODO reminder")
			}
		case "result":
			answered = true
			tally.flush()
			// Claude Code says how large the model's window really is.
			for model, u := range claudeEventValue.ModelUsage {
				if u.ContextWindow > 0 && (len(claudeEventValue.ModelUsage) == 1 || strings.Contains(model, cfg.Model)) {
					learnWindow(cfg.ConnectionID, cfg.Model, u.ContextWindow)
				}
			}
			stuck := interrupting
			interrupting = false
			if stuck && (claudeEventValue.IsError || claudeEventValue.Subtype != "success") {
				// The stuck request is over: the model goes on in its session.
				// (A success is a turn that ended by itself just before.)
				dropSearches()
				goOn()
				break
			}
			if !claudeEventValue.IsError {
				sign() // a turn that ended well, whatever was thought of its connection
			}
			if claudeEventValue.IsError && failure == nil && !command && claudeEventValue.APIError == 0 && networkText(claudeEventValue.Result) && watch.turnFailed() {
				platform.Devf("claude", "the turn ended on the connection: %s", platform.DevText(claudeEventValue.Result, 160))
				break // told to go on once the connection is back
			}
			if claudeEventValue.IsError && failure == nil {
				text := claudeEventValue.Result
				if text == "" {
					text = "Claude Code ended the turn with an error (" + claudeEventValue.Subtype + ")"
				}
				failure = errors.New(text)
				if limited, ok := claudeLimit(claudeEventValue.APIError, text); ok {
					failure = &RateLimitError{Cause: failure, Reset: limited}
				}
			}
			emit("history", append([]Message(nil), messages...))
			if failure != nil || claudeEventValue.QueuedTurns > 0 {
				break // more turns are already queued in Claude Code
			}
			// A queued message waits for the task's end (#433): after the
			// TODO check and the background tasks, on the idle tick.
			if extras := inboxValue.Steer(); len(extras) > 0 {
				for _, extra := range extras {
					inject(extra)
				}
			} else if reminder := endCheck(); reminder != "" {
				message := Message{Role: "user", Internal: true, Content: reminder}
				messages = append(messages, message)
				send(claudePrompt(message, ""))
				emit("context_note", "TODO check · steps not completed")
			} else {
				idle, idleSince = true, time.Now()
				waitBackground()
				// "summary": from the last answer's usage and local
				// estimates, without Claude Code's per-category counting calls.
				contextAsked = time.Now()
				send(`{"type":"control_request","request_id":"1loop-context","request":{"subtype":"get_context_usage","detail":"summary"}}`)
			}
		}
	}
	if failure != nil {
		emit("history", append([]Message(nil), messages...))
		var limited *RateLimitError
		if len(calls) > 0 && errors.As(failure, &limited) {
			return fmt.Errorf("Claude Code reached a limit while a tool result was pending; automatic resumption is unsafe. Review the conversation before continuing.")
		}
		return failure // the deferred kill stops it now: nothing more may be spent
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if watch.out() { // it left during an outage
		keepUnfinished()
		emit("history", append([]Message(nil), messages...))
		return errNotResumed
	}
	if lines == nil && process.readErr != nil {
		emit("history", append([]Message(nil), messages...))
		return process.readErr
	}
	if len(messages) == len(history) && !answered {
		// Claude Code left without answering: its own words explain why.
		if text := strings.TrimSpace(stderr.String()); text != "" {
			return errors.New(FirstLine(text))
		}
		return fmt.Errorf("Claude Code stopped without answering")
	}
	return nil
}

// claudeResult is a tool result's text and the pictures it returned (phone,
// browser, terminal or computer screenshots). Claude Code names the file it
// saved each picture to in the text: the picture comes from the result
// itself or, when only the name is there, from that file.
func claudeResult(content json.RawMessage) (string, []core.ImagePart) {
	text, sources := splitImageSources(claudeText(content))
	images := claudeBrowserImages(content)
	if len(images) == 0 {
		for _, source := range sources {
			if part, ok := readImageSource(source); ok {
				images = append(images, part)
			}
		}
	}
	return text, images
}

func claudeBrowserImages(raw json.RawMessage) []core.ImagePart {
	var blocks []struct {
		Type, Data string
		Mime       string `json:"mimeType"`
		Source     struct {
			MediaType string `json:"media_type"`
			Data      string
		}
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	var images []core.ImagePart
	for _, b := range blocks {
		if b.Type != "image" {
			continue
		}
		if b.Source.Data != "" {
			images = append(images, core.ImagePart{Mime: b.Source.MediaType, Data: b.Source.Data})
		} else if b.Data != "" {
			images = append(images, core.ImagePart{Mime: b.Mime, Data: b.Data})
		}
	}
	return images
}

// itemsText is what a chat shows, as text for a model: what Claude Code
// reads of the turns other models took while it was away.
func itemsText(items []ChatItem) string {
	var builder strings.Builder
	for _, item := range items {
		switch item.Kind {
		case "user":
			text := AttachmentText(item.Text, item.Files)
			if len(item.Images) > 0 {
				text += fmt.Sprintf(" [+%d image(s) attached]", len(item.Images))
			}
			builder.WriteString("USER: " + text + "\n\n")
		case "assistant":
			if item.Text != "" {
				builder.WriteString("ASSISTANT: " + item.Text + "\n\n")
			}
		case "tool":
			builder.WriteString(fmt.Sprintf("TOOL %s(%s)\n", item.Tool, item.Args))
			if item.Failed != "" {
				builder.WriteString("FAILED: " + item.Failed + "\n\n")
			} else {
				builder.WriteString("RESULT: " + item.Text + "\n\n")
			}
		case "note":
			builder.WriteString("NOTE: " + item.Text + "\n\n")
		}
	}
	return builder.String()
}

// claudeMachineDir is the empty folder of this computer Claude Code starts
// in for a chat on an SSH machine: one per machine and workspace, kept so
// Claude Code, which keeps sessions by folder, resumes the chat's session.
func claudeMachineDir(cfg Config) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(cfg.MachineID + "\n" + cfg.Workspace))
	dir := filepath.Join(cache, "1loop", "claude-machines", hex.EncodeToString(sum[:8]))
	return dir, os.MkdirAll(dir, 0o700)
}

// machineArgs points a path argument of a 1loop tool that Claude Code gave
// in its local folder (dir, its working directory) at the same place in
// the machine's workspace: Claude Code passes its working directory as the
// shell's workdir, which does not exist on the machine.
func machineArgs(raw json.RawMessage, dir, workspace string) json.RawMessage {
	var args map[string]any
	if json.Unmarshal(raw, &args) != nil {
		return raw
	}
	changed := false
	for _, key := range []string{"workdir", "path", "cwd"} {
		value, ok := args[key].(string)
		if !ok {
			continue
		}
		if value == dir {
			args[key], changed = workspace, true
		} else if rest, ok := strings.CutPrefix(value, dir+string(filepath.Separator)); ok {
			args[key], changed = path.Join(workspace, filepath.ToSlash(rest)), true
		}
	}
	if !changed {
		return raw
	}
	data, err := json.Marshal(args)
	if err != nil {
		return raw
	}
	return data
}
