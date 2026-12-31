// SPDX-License-Identifier: MPL-2.0

package agent

// Antigravity CLI over Agent Client Protocol (ACP v1, JSON-RPC over stdio):
//
//	agy acp --process-per-session --include-default-customizations=false \
//	        --gemini-dir <dir> --agent <profile>
//
// ACP gives 1loop a long-lived isolated session with native in-session
// permission prompts, streaming deltas and thoughts, tool calls, steering,
// cancellation, native images, and host HTTP MCP server wiring.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"1loop/internal/core"
	"1loop/internal/platform"
)

// agyACPCommand prepares an `agy acp` process.
func agyACPCommand(ctx context.Context, dir string, extra ...string) (*exec.Cmd, error) {
	return agyProcess(ctx, dir, append([]string{"acp"}, extra...)...)
}

// acpMessage is any JSON-RPC 2.0 frame exchanged with `agy acp`.
type acpMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *acpRPCError    `json:"error,omitempty"`
}

type acpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *acpRPCError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

type acpConn struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stderr  outputBuffer
	writeMu sync.Mutex
	closed  bool

	nextID atomic.Int64
	respMu sync.Mutex
	resps  map[string]chan acpMessage

	updates   chan acpMessage
	requests  chan acpMessage
	quit      chan struct{}
	quitOnce  sync.Once
	closeOnce sync.Once
	readDone  chan struct{}
	readErr   error
	procDone  chan struct{}
}

func startACPConn(ctx context.Context, cmd *exec.Cmd) (*acpConn, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	conn := &acpConn{
		cmd:      cmd,
		stdin:    stdin,
		resps:    map[string]chan acpMessage{},
		updates:  make(chan acpMessage, 256),
		requests: make(chan acpMessage, 32),
		quit:     make(chan struct{}),
		readDone: make(chan struct{}),
		procDone: make(chan struct{}),
	}
	cmd.Stderr = &conn.stderr
	cmd.Cancel = func() error {
		go conn.closeStdin()
		platform.InterruptProcess(cmd)
		go func() {
			timer := time.NewTimer(3 * time.Second)
			defer timer.Stop()
			select {
			case <-conn.procDone:
			case <-timer.C:
				platform.KillProcessTree(cmd)
			}
		}()
		return nil
	}
	cmd.WaitDelay = 4 * time.Second
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	platform.OOMFirst(cmd)

	go conn.readLoop(stdout)
	return conn, nil
}

func (c *acpConn) readLoop(stdout io.Reader) {
	defer close(c.readDone)
	scanner := core.NewLineReader(stdout, 64<<20)
	for scanner.Scan() {
		raw := scanner.Bytes()
		if len(raw) == 0 {
			continue
		}
		var msg acpMessage
		if json.Unmarshal(raw, &msg) != nil {
			platform.Devf("agy", "acp unreadable line: %s", platform.DevText(string(raw), 160))
			continue
		}
		switch {
		case msg.Method != "" && len(msg.ID) > 0:
			// Agent -> Client request (e.g. session/request_permission).
			select {
			case c.requests <- msg:
			case <-c.quit:
			}
		case msg.Method != "":
			// Agent -> Client notification (e.g. session/update). Never block
			// readLoop while nobody is draining updates (e.g. during initialize,
			// session/resume, or shutdown) or RPC responses behind it deadlock.
			select {
			case c.updates <- msg:
			case <-c.quit:
			default:
				select {
				case <-c.updates:
				default:
				}
				select {
				case c.updates <- msg:
				case <-c.quit:
				default:
				}
			}
		case len(msg.ID) > 0:
			// Response to a Client -> Agent request.
			key := string(msg.ID)
			c.respMu.Lock()
			ch := c.resps[key]
			delete(c.resps, key)
			c.respMu.Unlock()
			if ch != nil {
				ch <- msg
			}
		}
	}
	if err := scanner.Err(); err != nil {
		platform.Devf("agy", "acp output unreadable: %v", err)
		c.readErr = fmt.Errorf("Antigravity's output could not be read: %w", err)
		platform.KillProcessTree(c.cmd)
		io.Copy(io.Discard, stdout)
	}
	// Unblock any pending RPC calls if stdout closed unexpectedly.
	c.respMu.Lock()
	for k, ch := range c.resps {
		close(ch)
		delete(c.resps, k)
	}
	c.respMu.Unlock()
}

func (c *acpConn) writeJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed {
		return io.ErrClosedPipe
	}
	_, err = c.stdin.Write(append(data, '\n'))
	return err
}

func (c *acpConn) closeStdin() {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if !c.closed {
		c.closed = true
		_ = c.stdin.Close()
	}
}

func (c *acpConn) close(forceKill bool) {
	c.closeOnce.Do(func() {
		c.quitOnce.Do(func() { close(c.quit) })
		c.closeStdin()
		if forceKill {
			platform.KillProcessTree(c.cmd)
		}
		done := make(chan struct{})
		go func() {
			_ = c.cmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			platform.KillProcessTree(c.cmd)
			<-done
		}
		close(c.procDone)
	})
}

func (c *acpConn) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	key := fmt.Sprint(id)
	ch := make(chan acpMessage, 1)
	c.respMu.Lock()
	c.resps[key] = ch
	c.respMu.Unlock()

	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
	if err := c.writeJSON(req); err != nil {
		c.respMu.Lock()
		delete(c.resps, key)
		c.respMu.Unlock()
		return nil, err
	}
	select {
	case <-ctx.Done():
		c.respMu.Lock()
		delete(c.resps, key)
		c.respMu.Unlock()
		return nil, ctx.Err()
	case resp, ok := <-ch:
		if !ok {
			if c.readErr != nil {
				return nil, c.readErr
			}
			if text := strings.TrimSpace(c.stderr.String()); text != "" {
				return nil, errors.New(FirstLine(text))
			}
			return nil, fmt.Errorf("Antigravity closed the connection during %s", method)
		}
		if resp.Error != nil {
			return nil, resp.Error
		}
		return resp.Result, nil
	}
}

func (c *acpConn) notify(method string, params any) {
	_ = c.writeJSON(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (c *acpConn) reply(id json.RawMessage, result any) {
	_ = c.writeJSON(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

// acpPromptBlocks converts a 1loop Message into ACP content blocks, using
// native base64 image blocks when images are attached.
func acpPromptBlocks(messageValue Message, preface string) []map[string]any {
	var blocks []map[string]any
	text := preface + messageValue.Content
	if text == "" && len(messageValue.Images) == 0 {
		text = " "
	}
	if text != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": text})
	}
	for _, img := range messageValue.Images {
		if img.Data == "" {
			continue
		}
		blocks = append(blocks, map[string]any{
			"type":     "image",
			"data":     img.Data,
			"mimeType": cmp.Or(img.Mime, "image/png"),
		})
	}
	return blocks
}

// acpSessionUpdate models the subset of ACP session/update payloads 1loop renders.
type acpSessionUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	Content       json.RawMessage `json:"content,omitempty"`
	ToolCallID    string          `json:"toolCallId,omitempty"`
	Name          string          `json:"name,omitempty"`
	Title         string          `json:"title,omitempty"`
	Kind          string          `json:"kind,omitempty"`
	Status        string          `json:"status,omitempty"`
	Args          json.RawMessage `json:"args,omitempty"`
	RawInput      json.RawMessage `json:"rawInput,omitempty"`
	RawOutput     json.RawMessage `json:"rawOutput,omitempty"`
	Locations     []struct {
		Path string `json:"path"`
	} `json:"locations,omitempty"`
	Used int `json:"used,omitempty"`
	Size int `json:"size,omitempty"`
}

type acpPermissionParams struct {
	SessionID string `json:"sessionId"`
	ToolCall  struct {
		ToolCallID string          `json:"toolCallId"`
		Name       string          `json:"name"`
		Title      string          `json:"title"`
		Kind       string          `json:"kind"`
		Args       json.RawMessage `json:"args"`
		RawInput   json.RawMessage `json:"rawInput"`
	} `json:"toolCall"`
	Options []struct {
		OptionID string `json:"optionId"`
		Name     string `json:"name"`
		Kind     string `json:"kind"`
	} `json:"options"`
}

type acpPromptResult struct {
	StopReason string `json:"stopReason"`
	Usage      *struct {
		InputTokens       int `json:"inputTokens"`
		OutputTokens      int `json:"outputTokens"`
		CachedReadTokens  int `json:"cachedReadTokens"`
		CachedWriteTokens int `json:"cachedWriteTokens"`
		ThoughtTokens     int `json:"thoughtTokens"`
	} `json:"usage,omitempty"`
}

func acpTextContent(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var single struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &single) == nil && single.Text != "" {
		return single.Text
	}
	var list []struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Content *struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content,omitempty"`
	}
	if json.Unmarshal(raw, &list) == nil {
		var parts []string
		for _, item := range list {
			if item.Text != "" {
				parts = append(parts, item.Text)
			} else if item.Content != nil && item.Content.Text != "" {
				parts = append(parts, item.Content.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func acpToolOutput(rawOutput, content json.RawMessage) string {
	if len(rawOutput) > 0 {
		var str string
		if json.Unmarshal(rawOutput, &str) == nil {
			return str
		}
		var obj struct {
			Output string `json:"output"`
			Stdout string `json:"stdout"`
			Stderr string `json:"stderr"`
			Result string `json:"result"`
			Error  string `json:"error"`
		}
		if json.Unmarshal(rawOutput, &obj) == nil {
			switch {
			case obj.Output != "":
				return obj.Output
			case obj.Stdout != "" || obj.Stderr != "":
				return strings.TrimSpace(obj.Stdout + "\n" + obj.Stderr)
			case obj.Result != "":
				return obj.Result
			case obj.Error != "":
				return obj.Error
			}
		}
	}
	if text := acpTextContent(content); text != "" {
		return text
	}
	if len(rawOutput) > 0 && string(rawOutput) != "null" {
		return string(rawOutput)
	}
	return ""
}

func acpToolInput(rawInput, args json.RawMessage) json.RawMessage {
	if len(rawInput) > 0 && string(rawInput) != "null" {
		return rawInput
	}
	return args
}

type acpPermAction int

const (
	acpPermAllow acpPermAction = iota
	acpPermDeny
	acpPermAsk
)

// acpPermissionDecision enforces 1loop's per-profile whitelist and approval
// policy for ACP session/request_permission calls.
//
//   - 1loop_todo MCP tools are allowed at ACP (when cfg.toolAvailable permits
//     them) because todoMCPBinding.selfApprove enforces 1loop's own approvals
//     and editable diff reviews inside the MCP server.
//   - search_web and view_file are always allowed (matching Claude Code's
//     WebSearch and Read).
//   - run_command and manage_task are allowed only in oneloop-local (asked in
//     approval mode, allowed in yolo).
//   - Everything else (unknown MCP servers, native file/subagent tools, or
//     run_command in oneloop-remote) is denied fail-closed, even in yolo mode.
func acpPermissionDecision(cfg Config, profile, rawName string, input json.RawMessage) (action acpPermAction, title, preview string) {
	if mcp, ok := unwrapACPMCPCall(rawName, input); ok {
		if mcp.Server != "1loop_todo" || !cfg.toolAvailable(mcp.Tool) {
			return acpPermDeny, "", ""
		}
		return acpPermAllow, "", ""
	}
	if rawName == "call_mcp_tool" {
		return acpPermDeny, "", ""
	}
	switch rawName {
	case "search_web", "view_file", "read_file": // as Claude Code's WebSearch and Read; agy asks for view_file's reads outside the workspace as read_file
		return acpPermAllow, "", ""
	case "run_command":
		if profile != agyProfileLocal {
			return acpPermDeny, "", ""
		}
		if cfg.ApprovalMode == "yolo" {
			return acpPermAllow, "", ""
		}
		_, toolArgs := agyTool(cfg.Workspace, rawName, input)
		_, command, _ := ToolArgs(toolArgs)
		dir := cfg.Workspace
		if dir == "" {
			dir = os.TempDir()
		}
		return acpPermAsk, "Run command?", dir + "\n\n$ " + command
	case "manage_task":
		if profile != agyProfileLocal {
			return acpPermDeny, "", ""
		}
		if cfg.ApprovalMode == "yolo" {
			return acpPermAllow, "", ""
		}
		var in agyParameters
		_ = json.Unmarshal(input, &in)
		switch strings.ToLower(in.Action) {
		case "list", "status":
			return acpPermAllow, "", ""
		}
		_, toolArgs := agyTool(cfg.Workspace, rawName, input)
		return acpPermAsk, "Manage background task?", toolArgs
	default:
		return acpPermDeny, "", ""
	}
}

// agyGuidance settles where agy's native tools and 1loop's MCP tools meet,
// paralleling claudeCodeGuidance.
func agyGuidance(cfg Config, profile string) string {
	var guidance []string
	if memoryInstructions(cfg) != "" {
		guidance = append(guidance, "Memory: Save what you learn about the user with 1loop_todo's memory tool (via call_mcp_tool), which every model 1loop runs reads, and project facts in AGENTS.md.")
	}
	if cfg.Machine != nil {
		guidance = append(guidance, "Antigravity's own shell tool is off in this chat: it would run on the user's computer, not on "+cfg.Machine.Label()+". The project is "+cfg.Workspace+" on the machine; the working directory Antigravity reports is an empty folder of the user's computer that stands for it. Use 1loop_todo's MCP tools (via call_mcp_tool) for all project work: shell, background_task, command_output, read_file, list_directory, search_files, edit_file, apply_patch and the terminals run on the machine. Use recall to retrieve older conversation details. Your own context compaction remains managed by Antigravity.")
	} else {
		if profile == agyProfileLocal {
			guidance = append(guidance, "Project tools: Use 1loop_todo's MCP tools (via call_mcp_tool) for reading, searching and editing files (read_file, list_directory, search_files, edit_file, apply_patch) and asking the user questions (request_user_input). Use run_command for local shell commands (and manage_task only for background commands started by run_command, never as a TODO list), and search_web for web search.")
			if cfg.toolAvailable("terminal_command") {
				guidance = append(guidance, "Shells: run_command and 1loop's terminals run in the same environment. Use run_command for commands whose output you need; use a terminal when the user should see or reach the program: interactive programs, TUIs, servers and long watches. Neither is a way around the other's refusal.")
			}
		} else {
			guidance = append(guidance, "Project tools: Use 1loop_todo's MCP tools (via call_mcp_tool) for project work and search_web for web search.")
		}
	}
	if cfg.Machine != nil {
		guidance = append(guidance, "Images: view_file shows you a picture of this computer, never one of the machine: for the project's pictures, call 1loop_todo's read_file, which returns the image. When a tool's picture comes back as \"[Resource offloaded to file:///…]\", call view_file on that path to look at it.")
	} else {
		guidance = append(guidance, "Images: to look at a picture, call view_file on it. When a tool's picture (a screenshot of the browser, the phone or the screen) comes back as \"[Resource offloaded to file:///…]\", call view_file on that path to look at it.")
	}
	guidance = append(guidance, "1loop's tools on the 1loop_todo MCP server (update_todo, wrap_up, read_file, list_directory, search_files, edit_file, apply_patch, request_user_input, recall, memory, settings, subchat, chats, browser, terminals, phone, computer, GitHub, git forge) are invoked with call_mcp_tool (ServerName: \"1loop_todo\"). Each tool's description carries its rules.")
	schemas := "Core 1loop_todo tool schemas (use exact field names in call_mcp_tool Arguments; never run shell commands to read schema files):\n" +
		"- read_file: {path, offset: int|null, limit: int|null}\n" +
		"- list_directory: {path}\n" +
		"- search_files: {pattern, path: string|null, max_output_tokens: int|null}\n" +
		"- edit_file: {path, old_text, new_text} (old_text=\"\" creates a new file)\n" +
		"- apply_patch: {patch}\n" +
		"- update_todo: {add: string[], updates: [{id, status, text}], remove: string[], order: string[], clear: bool, advance: bool}\n" +
		"- wrap_up: {recap, ask: string|null, actions: [{label, message}]|null, blocked: bool|null}\n" +
		"- request_user_input: {questions: [{id, header, question, options: [{label, description}]}]}"
	if cfg.Machine != nil {
		schemas += "\n- shell: {command, workdir: string|null, max_output_tokens: int|null, timeout_ms: int|null, run_in_background: bool|null, title: string|null (names a background command for the user, 2 to 6 words), escalate: bool|null, justification: string|null}\n" +
			"- background_task: {action: \"list\"|\"output\"|\"wait\"|\"stop\", id: string|null}\n" +
			"- command_output: {id, stream: \"stdout\"|\"stderr\", offset: int|null, limit: int|null}"
	}
	guidance = append(guidance, schemas)
	guidance = append(guidance, "Tools: prefer a dedicated tool (read_file, search_files, edit_file, apply_patch, the GitHub and browser tools…) to a shell command doing the same, and send independent calls together in one response, where they run side by side.")
	if skills := skillInstructions(cfg); skills != "" {
		guidance = append(guidance, strings.TrimSpace(skills))
	}
	return "\n\n" + strings.Join(guidance, "\n")
}

// agySystemAppend composes the system prompt appendix passed to agy via
// _meta.antigravity.systemPrompt.append, mirroring runClaudeCode.
func agySystemAppend(cfg Config, profile string) string {
	if cfg.Assistant != nil {
		return "\n\n" + cfg.Assistant.Prompt + "\n\nYou are not a coding agent in this session: what the prompt above says of software tasks does not apply. Your tools are the 1loop_todo MCP tools (via call_mcp_tool) and search_web."
	}
	appendPrompt := harnessBaseInstructions(cfg) + agyGuidance(cfg, profile)
	if appendPrompt == "" && strings.TrimSpace(cfg.UserInstructions) == "" {
		return ""
	}
	return "\n\n# 1loop\nYou run inside 1loop, an app that drives Antigravity CLI. Its rules for this session:" + appendPrompt + userPreferenceInstructions(cfg)
}

// runAntigravityACP runs one task in `agy acp`: establishes an isolated ACP v1
// stdio session, streams thoughts/deltas/tool calls, enforces 1loop's own
// approvals and diff reviews over MCP, and supports steering and queued
// follow-ups on the same session.
func (backend *App) runAntigravityACP(ctx context.Context, cfg Config, history []Message, inboxValue Inbox, emit emitter) error {
	if len(history) == 0 {
		return fmt.Errorf("Nothing to send")
	}
	if err := machineErr(cfg); err != nil {
		return err
	}
	if os.Getenv("ONELOOP_PROJECT_LAUNCHER") != "" {
		return fmt.Errorf("Antigravity is not available in the phone's local runtime yet: its tools would not stay inside the project")
	}

	// Pick the profile before wrapping cfg.ToolAllowed so a user who disabled
	// shell in settings gets oneloop-remote (without native run_command).
	profile := agyProfile(cfg)

	machineDir := ""
	if cfg.Machine != nil {
		var err error
		if machineDir, err = agyMachineDir(cfg); err != nil {
			return err
		}
	}

	var binding *todoMCPBinding
	if cfg.Assistant == nil {
		if cfg.Machine == nil {
			// Locally, agy runs shell commands via native run_command and
			// manages its own background commands via manage_task; 1loop's
			// shell/background_task/command_output are hidden and blocked.
			prevAllowed := cfg.ToolAllowed
			cfg.ToolAllowed = func(name string) bool {
				if name == "shell" || name == "background_task" || name == "command_output" {
					return false
				}
				return prevAllowed == nil || prevAllowed(name)
			}
		}
		cfg.ProjectTools = func(operation context.Context, name string, raw json.RawMessage) (PanelToolResult, error) {
			execRaw := raw
			if machineDir != "" {
				execRaw = machineArgs(raw, machineDir, cfg.Workspace)
			}
			call := ToolCall{ID: core.Identifier()}
			call.Function.Name, call.Function.Arguments = name, string(execRaw)
			outcome := backend.executeTool(operation, cfg.Workspace, call, func(event string, value any) {
				if event != "tool" && event != "tool_exec" && event != "tool_output" {
					emit(event, value)
				}
			})
			if len(outcome.Images) > 0 {
				compacted := make([]core.ImagePart, len(outcome.Images))
				for i, img := range outcome.Images {
					compacted[i] = compactToolImage(img)
				}
				outcome.Images = compacted
			}
			if binding != nil {
				binding.recordOutcome(name, raw, outcome)
			}
			return PanelToolResult{Text: outcome.Output, Images: outcome.Images}, outcome.Err
		}
	}

	ctx = toolContext(ctx, cfg)

	cwd := cfg.Workspace
	if machineDir != "" {
		cwd = machineDir
	} else if cwd == "" {
		cwd = os.TempDir()
	}

	messages := append([]Message(nil), history...)
	prompt := messages[len(messages)-1]
	session := HarnessSession(cfg)
	budget := RecapBudget(cfg)
	systemAppend := agySystemAppend(cfg, profile)
	keep := cfg.ContextKey != "" && cfg.Assistant == nil
	processKey := agyProcessKey(cfg, profile, cwd, systemAppend)

	var (
		stopMCP              func()
		stopProcess          context.CancelFunc
		conn                 *acpConn
		supportsSystemAppend bool
		resumed              bool
		parked               *agyParkedProcess
	)

	if keep {
		if reused := takeAgyProcess(cfg.ContextKey, processKey, session); reused != nil {
			platform.Devf("agy", "reusing parked acp process (%s) for chat %s session %s", profile, cfg.ContextKey, reused.session)
			binding = reused.binding
			binding.set(ctx, cfg, emit)
			stopMCP = reused.stopMCP
			stopProcess = reused.stopProcess
			conn = reused.conn
			supportsSystemAppend = reused.supportsSystemAppend
			session = reused.session
			resumed = true
		}
	}

	if conn == nil {
		// Always start 1loop's MCP server for isolated Antigravity sessions so
		// project and 1loop tools are available and self-approved by 1loop.
		binding = newTodoMCPBinding(ctx, cfg, emit)
		binding.selfApprove = true
		endpoint, token, stop, err := backend.startTodoMCPServer(binding)
		if err != nil {
			return err
		}
		stopMCP = stop
		mcpServers := []map[string]any{{
			"type": "http",
			"name": "1loop_todo",
			"url":  endpoint,
			"headers": []map[string]string{
				{"name": "Authorization", "value": "Bearer " + token},
			},
		}}

		// Derive processCtx from Background so a cleanly completed turn can
		// park the subprocess for the chat's next prompt.
		var processCtx context.Context
		processCtx, stopProcess = context.WithCancel(context.Background())

		args, err := agyIsolatedArgs(profile)
		if err != nil {
			stopProcess()
			stopMCP()
			return err
		}
		cmd, err := agyACPCommand(processCtx, cwd, args...)
		if err != nil {
			stopProcess()
			stopMCP()
			return err
		}
		platform.Devf("agy", "start acp (%s) in %s: %s", profile, cwd, strings.Join(cmd.Args, " "))
		conn, err = startACPConn(processCtx, cmd)
		if err != nil {
			stopProcess()
			stopMCP()
			return err
		}

		emit("activity", Activity{State: "wait"})

		// 1. ACP initialize handshake.
		initRaw, err := conn.call(ctx, "initialize", map[string]any{
			"protocolVersion":    1,
			"clientCapabilities": map[string]any{},
			"clientInfo":         map[string]any{"name": "1loop", "version": "1"},
		})
		if err != nil {
			stopProcess()
			conn.close(true)
			stopMCP()
			return err
		}
		var initResp struct {
			AgentCapabilities struct {
				SessionCapabilities *struct {
					Resume *json.RawMessage `json:"resume"`
				} `json:"sessionCapabilities"`
				Meta struct {
					Antigravity struct {
						SystemPrompt struct {
							Append bool `json:"append"`
						} `json:"systemPrompt"`
					} `json:"antigravity"`
				} `json:"_meta"`
			} `json:"agentCapabilities"`
		}
		_ = json.Unmarshal(initRaw, &initResp)
		supportsSystemAppend = initResp.AgentCapabilities.Meta.Antigravity.SystemPrompt.Append
		supportsResume := initResp.AgentCapabilities.SessionCapabilities == nil || initResp.AgentCapabilities.SessionCapabilities.Resume != nil

		sessionParams := map[string]any{
			"cwd":        cwd,
			"mcpServers": mcpServers,
		}
		if supportsSystemAppend && systemAppend != "" {
			sessionParams["_meta"] = map[string]any{
				"antigravity": map[string]any{
					"systemPrompt": map[string]any{"append": systemAppend},
				},
			}
		}

		var sessRaw json.RawMessage
		if session != "" && supportsResume {
			resumeParams := map[string]any{
				"sessionId":  session,
				"cwd":        cwd,
				"mcpServers": mcpServers,
			}
			if meta, ok := sessionParams["_meta"]; ok {
				resumeParams["_meta"] = meta
			}
			if raw, rerr := conn.call(ctx, "session/resume", resumeParams); rerr == nil {
				sessRaw = raw
				resumed = true
			} else {
				platform.Devf("agy", "acp session/resume %s failed (%v); starting new session", session, rerr)
			}
		}
		if !resumed {
			sessRaw, err = conn.call(ctx, "session/new", sessionParams)
			if err != nil {
				stopProcess()
				conn.close(true)
				stopMCP()
				return err
			}
		}
		var sessResp struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(sessRaw, &sessResp); err != nil || sessResp.SessionID == "" {
			stopProcess()
			conn.close(true)
			stopMCP()
			return fmt.Errorf("Antigravity did not return a session id")
		}
		if sessResp.SessionID != session {
			session = sessResp.SessionID
			emit("session", agySessionPrefix+session)
		}
	} else {
		emit("activity", Activity{State: "wait"})
	}

	defer func() {
		if parked != nil {
			canceled, cancel := context.WithCancel(context.Background())
			cancel()
			binding.set(canceled, cfg, func(string, any) {})
			parkAgyProcess(cfg.ContextKey, parked)
			return
		}
		if stopProcess != nil {
			stopProcess()
		}
		if conn != nil {
			conn.close(ctx.Err() != nil)
		}
		if stopMCP != nil {
			stopMCP()
		}
	}()

	buildPreface := func(resumed bool) string {
		preface := ""
		if !resumed && len(messages) > 1 {
			preface = "[Earlier conversation in this chat, for context]\n" + core.TruncateText(levelText(messages[:len(messages)-1], LevelEverything, ModelContextWindow(cfg)), budget) + "\n[End of the earlier conversation]\n\n"
		} else if resumed && cfg.HandoffSummary != "" {
			preface = "[Since your last turn in this chat, the user continued with another model. Summary of what happened meanwhile]\n" + cfg.HandoffSummary + "\n[End of the summary]\n\n"
		} else if resumed && cfg.SessionMark > 0 && cfg.Recall != nil {
			if items, err := cfg.Recall(ctx); err == nil {
				end := len(items)
				if end > 0 && items[end-1].Kind == "user" {
					end--
				}
				if cfg.SessionMark < end {
					preface = "[Since your last turn in this chat, the user continued with another model. What happened meanwhile]\n" + itemsText(items[cfg.SessionMark:end]) + "\n[End of what happened meanwhile]\n\n"
				}
			}
		}
		if !supportsSystemAppend && systemAppend != "" {
			preface = "[The user's preferences: they supplement your instructions]\n" + systemAppend + "\n[End of the user's preferences]\n\n" + preface
		}
		preface += claudeTurnNote(cfg, prompt)
		return preface
	}

	// 3. Configure model, effort, and default mode (permissions enforced by
	// 1loop in handleRequest and todoMCPBinding.selfApprove).
	usedLegacyModelEffort := false
	if cfg.Model != "" && cfg.Model != "default" {
		if _, err := conn.call(ctx, "session/set_config_option", map[string]any{
			"sessionId": session, "configId": "model", "value": cfg.Model,
		}); err != nil {
			platform.Devf("agy", "acp set_config_option model=%s failed (%v); trying session/set_model", cfg.Model, err)
			modelID := cfg.Model
			if cfg.Effort != "" {
				modelID = cfg.Model + "-" + cfg.Effort
				usedLegacyModelEffort = true
			}
			if _, serr := conn.call(ctx, "session/set_model", map[string]any{
				"sessionId": session, "modelId": modelID,
			}); serr != nil {
				platform.Devf("agy", "acp session/set_model %s failed: %v", modelID, serr)
			}
		}
	}
	if cfg.Effort != "" && !usedLegacyModelEffort {
		if _, err := conn.call(ctx, "session/set_config_option", map[string]any{
			"sessionId": session, "configId": "thought_level", "value": cfg.Effort,
		}); err != nil {
			platform.Devf("agy", "acp set_config_option thought_level=%s failed: %v", cfg.Effort, err)
		}
	}
	if _, err := conn.call(ctx, "session/set_mode", map[string]any{"sessionId": session, "modeId": "default"}); err != nil {
		platform.Devf("agy", "acp session/set_mode default failed: %v", err)
	}

	answered := false
	defer func() {
		emit("history", append([]Message(nil), messages...))
		if answered && ctx.Err() == nil {
			emit("session_synced", nil)
		}
	}()

	// 4. Prompt turn loop with live updates, permissions, steering, and queue.
	type pendingCall struct {
		outcome    ToolOutcome
		tool       string
		started    time.Time
		emitted    bool
		execSent   bool
		observed   bool
		isMCP1loop bool
		mcpTool    string
		mcpArgs    json.RawMessage
		picture    string // view_file's picture, shown in the call's details
		// run_command: when it started running (zero while it waits for an
		// approval), and how long agy waits for it before going on without it.
		runs       time.Time
		foreground time.Duration
		adopted    bool   // in the background tasks' list
		summary    string // what agy's model calls it
	}
	calls := map[string]*pendingCall{}
	doneCalls := map[string]bool{}
	var confirmMu sync.Mutex
	var denialMu sync.Mutex
	var denialNotes []string
	status := &announcer{emit: emit}
	var text strings.Builder
	usage := 0
	todoSent := todoSnapshot(cfg)
	var todo todoWatch

	flushText := func() {
		if s := text.String(); strings.TrimSpace(s) != "" {
			answered = true
			messages = append(messages, Message{Role: "assistant", Content: s, Usage: usage})
			emit("message_end", nil)
		}
		text.Reset()
	}
	recordTool := func(p *pendingCall) {
		call := ToolCall{ID: p.outcome.ID, Type: "function"}
		call.Function.Name, call.Function.Arguments = p.outcome.Name, p.outcome.Args
		historyImgs := p.outcome.Images
		if len(historyImgs) > 0 {
			compacted := make([]core.ImagePart, len(historyImgs))
			for i, img := range historyImgs {
				compacted[i] = compactToolImage(img)
			}
			historyImgs = compacted
		}
		messages = append(messages, Message{Role: "assistant", ToolCalls: []ToolCall{call}},
			Message{Role: "tool", ToolCallID: p.outcome.ID, Content: inputToolOutput(cfg, p.outcome), Images: historyImgs})
		messages = slimHistoryImages(messages, 4)
		emit("tool_result", p.outcome)
	}

	type promptDone struct {
		seq int
		raw json.RawMessage
		err error
	}
	promptCh := make(chan promptDone, 8)
	inFlight := 0
	latestPromptSeq := 0
	sendPrompt := func(msg Message, preface string) {
		inFlight++
		latestPromptSeq++
		seq := latestPromptSeq
		blocks := acpPromptBlocks(msg, preface)
		go func() {
			raw, perr := conn.call(ctx, "session/prompt", map[string]any{
				"sessionId": session,
				"prompt":    blocks,
			})
			promptCh <- promptDone{seq: seq, raw: raw, err: perr}
		}()
	}
	injectUser := func(msg Message) {
		messages = append(messages, msg)
		emit("injected", msg)
		preface := ""
		if snap := todoSnapshot(cfg); snap != todoSent {
			preface, todoSent = "[1loop TODO list now]"+snap+"\n[End of the TODO list]\n\n", snap
		}
		sendPrompt(msg, preface)
	}
	pollSteer := func() bool {
		if inboxValue.Steer == nil {
			return false
		}
		extras := inboxValue.Steer()
		for _, extra := range extras {
			injectUser(extra)
		}
		return len(extras) > 0
	}

	// agy says nothing when a command goes on in the background: its call just
	// stays in progress past the wait the model asked for, until it ends.
	// Its turn lasts as long as they do: none outlives this run.
	defer cfg.Tasks.EndEveryAdopted()
	adoptCommands := func() {
		for id, p := range calls {
			if !p.adopted && p.foreground > 0 && !p.runs.IsZero() && time.Since(p.runs) > p.foreground+time.Second {
				_, command, _ := ToolArgs(p.outcome.Args)
				cfg.Tasks.Adopt(BackgroundTaskInfo{ID: id, Title: p.summary, Command: command, Started: p.runs}, nil)
				p.adopted = true
				// Its row says so from now on, with its title.
				p.outcome.Args = shellArgs(command, p.summary, true)
				emit("tool_args", p.outcome)
			}
		}
	}

	handleUpdate := func(raw json.RawMessage) {
		var envelope struct {
			Update acpSessionUpdate `json:"update"`
		}
		if json.Unmarshal(raw, &envelope) != nil {
			return
		}
		u := envelope.Update
		switch u.SessionUpdate {
		case "agent_thought_chunk":
			status.set(Activity{State: "think"})
		case "agent_message_chunk":
			if delta := acpTextContent(u.Content); delta != "" {
				text.WriteString(delta)
				status.last = Activity{State: "write"}
				emit("delta", delta)
			}
		case "usage_update":
			if u.Size > 0 {
				learnWindow(cfg.ConnectionID, cfg.Model, u.Size)
			}
			if u.Used > 0 {
				usage = u.Used
				emit("usage", usage)
			}
		case "tool_call", "tool_call_update":
			id := u.ToolCallID
			if id == "" || doneCalls[id] {
				return
			}
			p := calls[id]
			rawName := cmp.Or(u.Name, u.Title, u.Kind, "tool")
			if p != nil && u.Name == "" && p.tool != "" {
				rawName = p.tool
			}
			input := acpToolInput(u.RawInput, u.Args)
			mcp, isMCP := unwrapACPMCPCall(rawName, input)
			isMCP1loop := isMCP && mcp.Server == "1loop_todo"
			if p == nil {
				flushText()
				tool, toolArgs := agyTool(cfg.Workspace, rawName, input)
				p = &pendingCall{
					outcome:    ToolOutcome{ID: id, Name: tool, Args: toolArgs},
					tool:       rawName,
					started:    time.Now(),
					isMCP1loop: isMCP1loop,
					mcpTool:    mcp.Tool,
					mcpArgs:    mcp.Args,
				}
				if tool == "read_file" && !isMCP {
					p.picture = agyPicturePathIn(cfg.Workspace, input)
					if p.picture == "" {
						for _, loc := range u.Locations {
							if pic := picturePathIn(cfg.Workspace, loc.Path); pic != "" {
								p.picture = pic
								break
							}
						}
					}
				}
				calls[id] = p
				// Defer emitting the UI row if agy sent an empty call_mcp_tool
				// shell whose rawInput will arrive on the next tool_call_update.
				if rawName != "call_mcp_tool" || isMCP {
					p.emitted = true
					p.observed = true
					todo.observe(p.outcome.Name)
					status.set(Activity{State: "call", Tool: p.outcome.Name, Detail: claudeTarget(cfg.Workspace, p.outcome.Args)})
					emit("tool", p.outcome)
					if u.Status != "pending" {
						p.execSent = true
						emit("tool_exec", p.outcome)
					}
				} else {
					status.set(Activity{State: "call", Tool: tool})
				}
			} else if !p.emitted && isMCP {
				// Late rawInput arrived for an unresolved call_mcp_tool.
				tool, toolArgs := agyTool(cfg.Workspace, rawName, input)
				p.outcome.Name, p.outcome.Args = tool, toolArgs
				p.isMCP1loop, p.mcpTool, p.mcpArgs = isMCP1loop, mcp.Tool, mcp.Args
				p.emitted = true
				if !p.observed {
					p.observed = true
					todo.observe(p.outcome.Name)
				}
				status.set(Activity{State: "call", Tool: p.outcome.Name, Detail: claudeTarget(cfg.Workspace, p.outcome.Args)})
				emit("tool", p.outcome)
				if u.Status != "pending" {
					p.started = time.Now()
					p.execSent = true
					emit("tool_exec", p.outcome)
				}
			} else if p.emitted && !p.execSent && u.Status == "in_progress" {
				p.started = time.Now()
				p.execSent = true
				emit("tool_exec", p.outcome)
			}
			if p.tool == "run_command" {
				if wait := agyForeground(input); wait > 0 { // said once, often before the approval
					p.foreground = wait
				}
				if summary := agySummary(input); summary != "" {
					p.summary = summary
				}
				switch {
				case u.Status == "pending":
					p.runs = time.Time{}
				case u.Status == "in_progress" && p.runs.IsZero():
					p.runs = time.Now()
				}
			}
			if p.picture == "" && p.outcome.Name == "read_file" && !p.isMCP1loop {
				if pic := agyPicturePathIn(cfg.Workspace, input); pic != "" {
					p.picture = pic
				} else {
					for _, loc := range u.Locations {
						if pic := picturePathIn(cfg.Workspace, loc.Path); pic != "" {
							p.picture = pic
							break
						}
					}
				}
			}
			if u.Status == "completed" || u.Status == "failed" {
				if !p.emitted {
					p.emitted = true
					if !p.observed {
						p.observed = true
						todo.observe(p.outcome.Name)
					}
					emit("tool", p.outcome)
				}
				delete(calls, id)
				doneCalls[id] = true
				answered = true
				p.outcome.Elapsed = time.Since(p.started)
				p.outcome.Output = acpToolOutput(u.RawOutput, u.Content)
				code := agyExitCode(u.RawOutput)
				if u.Status == "failed" && code == 0 {
					code = 1 // it does not say
				}
				cfg.Tasks.EndAdopted(id, code, false, p.outcome.Output)
				if p.isMCP1loop && binding != nil {
					if recorded, ok := binding.popOutcome(p.mcpTool, p.mcpArgs); ok {
						if recorded.Diff != "" {
							p.outcome.Diff = recorded.Diff
						}
						if len(recorded.Images) > 0 {
							p.outcome.Images = recorded.Images
						}
						if p.outcome.Output == "" && recorded.Output != "" {
							p.outcome.Output = recorded.Output
						}
						if recorded.Err != nil && p.outcome.Err == nil {
							p.outcome.Err = recorded.Err
						}
					}
				}
				if u.Status == "completed" && len(p.outcome.Images) == 0 {
					if imgs := acpContentImages(u.Content); len(imgs) > 0 {
						p.outcome.Images = imgs
					} else if p.picture != "" {
						p.outcome.Images = localPicture(p.picture)
					}
				}
				if p.outcome.Name == "read_file" && len(p.outcome.Images) > 0 && IsImagePlaceholderText(p.outcome.Output) {
					p.outcome.Output = ""
				}
				if p.outcome.Name == "memory" && p.outcome.Diff == "" {
					p.outcome.Diff = memoryDiff(p.outcome.Output)
				}
				if u.Status == "failed" && p.outcome.Err == nil {
					errText := strings.TrimSpace(p.outcome.Output)
					if errText == "" {
						errText = "Tool call failed"
					}
					p.outcome.Err = errors.New(FirstLine(errText))
				}
				recordTool(p)
				pollSteer()
			}
		}
	}

	handleRequest := func(msg acpMessage) {
		if msg.Method != "session/request_permission" {
			conn.reply(msg.ID, map[string]any{})
			return
		}
		var req acpPermissionParams
		if json.Unmarshal(msg.Params, &req) != nil {
			conn.reply(msg.ID, map[string]any{"outcome": map[string]any{"outcome": "cancelled"}})
			return
		}
		allowOpt, denyOpt := "allow", "deny"
		for _, opt := range req.Options {
			switch opt.Kind {
			case "allow_once":
				allowOpt = opt.OptionID
			case "allow_always":
				if allowOpt == "allow" {
					allowOpt = opt.OptionID
				}
			case "reject_once":
				denyOpt = opt.OptionID
			case "reject_always":
				if denyOpt == "deny" {
					denyOpt = opt.OptionID
				}
			}
		}
		rawName := cmp.Or(req.ToolCall.Name, req.ToolCall.Title, "action")
		input := acpToolInput(req.ToolCall.RawInput, req.ToolCall.Args)
		decision, title, preview := acpPermissionDecision(cfg, profile, rawName, input)
		switch decision {
		case acpPermAllow:
			conn.reply(msg.ID, map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": allowOpt}})
			return
		case acpPermDeny:
			platform.Devf("agy", "denied tool %s under profile %s", rawName, profile)
			conn.reply(msg.ID, map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": denyOpt}})
			return
		}
		go func() {
			confirmMu.Lock()
			answer := backend.confirmAnswer(ctx, emit, title, preview, nil)
			confirmMu.Unlock()
			if ctx.Err() != nil {
				conn.reply(msg.ID, map[string]any{"outcome": map[string]any{"outcome": "cancelled"}})
				return
			}
			chosen := denyOpt
			if answer.Allow {
				chosen = allowOpt
			} else if note := strings.TrimSpace(answer.Note); note != "" {
				denialMu.Lock()
				denialNotes = append(denialNotes, note)
				denialMu.Unlock()
			}
			conn.reply(msg.ID, map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": chosen}})
		}()
	}

	sendPrompt(prompt, buildPreface(resumed))

	// Poll Steer while a prompt is in flight: agy supports concurrent ACP
	// session/prompt steering natively (verified live against agy 1.5.32), and
	// if a version answers the superseded prompt with stopReason "cancelled"
	// while inFlight > 0, the handler below treats it as replaced instead of
	// aborting the turn (avoiding the failure mode noted in #831/#840).
	steerTick := time.NewTicker(100 * time.Millisecond)
	defer steerTick.Stop()

	for inFlight > 0 {
		select {
		case <-ctx.Done():
			conn.notify("session/cancel", map[string]any{"sessionId": session})
			return ctx.Err()
		case <-steerTick.C:
			pollSteer()
			adoptCommands()
		case upd := <-conn.updates:
			handleUpdate(upd.Params)
		case req := <-conn.requests:
			handleRequest(req)
		case res := <-promptCh:
			// Drain any updates already queued before processing end of turn.
		drain:
			for {
				select {
				case upd := <-conn.updates:
					handleUpdate(upd.Params)
				default:
					break drain
				}
			}
			inFlight--
			if res.err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				failure := res.err
				if limited, ok := agyRateLimit(res.err.Error()); ok {
					failure = &RateLimitError{Cause: failure, Reset: limited}
				}
				return failure
			}
			var pr acpPromptResult
			_ = json.Unmarshal(res.raw, &pr)
			if pr.Usage != nil {
				tokens := usageTokens(pr.Usage.InputTokens, pr.Usage.OutputTokens, pr.Usage.CachedReadTokens)
				tokens.CacheWrite = pr.Usage.CachedWriteTokens
				tokens.Reasoning = pr.Usage.ThoughtTokens
				recordUsage(cfg, spentTokens{tokens: tokens})
			}
			flushText()
			if pr.StopReason == "cancelled" {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if res.seq < latestPromptSeq {
					// Superseded by a newer steered session/prompt, even if this
					// cancelled response arrived on promptCh after the newer one.
					if inFlight > 0 {
						continue
					}
				} else if inFlight > 0 {
					continue
				} else {
					return fmt.Errorf("Antigravity canceled the turn before finishing")
				}
			}
			if inFlight == 0 {
				denialMu.Lock()
				notes := denialNotes
				denialNotes = nil
				denialMu.Unlock()
				if len(notes) > 0 {
					noteMsg := Message{Role: "user", Internal: true, Content: "User note on denied tool call: " + strings.Join(notes, "\n")}
					messages = append(messages, noteMsg)
					sendPrompt(noteMsg, "")
				} else if pollSteer() {
					// steered: the new prompt continues the turn
				} else if reminder := todo.endReminder(cfg); reminder != "" {
					message := Message{Role: "user", Internal: true, Content: reminder}
					messages = append(messages, message)
					emit("context_note", "TODO check · steps not completed")
					sendPrompt(message, "")
				} else if inboxValue.Next != nil {
					if next, ok := inboxValue.Next(); ok {
						injectUser(next)
					}
				}
			}
		}
	}

	if !answered && ctx.Err() == nil {
		return fmt.Errorf("Antigravity stopped without answering")
	}
	if ctx.Err() == nil && answered && keep && session != "" {
		parked = &agyParkedProcess{
			key:                  processKey,
			session:              session,
			supportsSystemAppend: supportsSystemAppend,
			conn:                 conn,
			stopProcess:          stopProcess,
			binding:              binding,
			stopMCP:              stopMCP,
		}
	}
	return ctx.Err()
}

// agyForeground is how long agy waits for a command before it goes on
// without it, 0 when the call does not say.
func agyForeground(input json.RawMessage) time.Duration {
	var args struct {
		Wait *float64 `json:"WaitMsBeforeAsync"`
	}
	if json.Unmarshal(input, &args) != nil || args.Wait == nil {
		return 0
	}
	return max(time.Millisecond, time.Duration(*args.Wait*float64(time.Millisecond)))
}

// agySummary is what the model says a call does: agy asks it for a few
// words with each one, unless that is turned off.
func agySummary(input json.RawMessage) string {
	var args struct {
		Summary string `json:"toolSummary"`
		Action  string `json:"toolAction"`
	}
	_ = json.Unmarshal(input, &args)
	return cmp.Or(oneLine(unquoted(args.Summary)), oneLine(unquoted(args.Action)))
}

// agyExitCode is a finished command's exit code.
func agyExitCode(output json.RawMessage) int {
	var result struct {
		Code int `json:"exit_code"`
	}
	_ = json.Unmarshal(output, &result)
	return result.Code
}

// agyRateLimit detects Google / Antigravity quota and rate-limit errors in ACP
// error text, falling back to claudeLimit's reset-time parser when present.
func agyRateLimit(text string) (time.Time, bool) {
	if reset, ok := claudeLimit(0, text); ok {
		return reset, true
	}
	lower := strings.ToLower(text)
	for _, needle := range []string{"resource_exhausted", "quota exceeded", "quota_exceeded", "rate limit", "rate_limit", "too many requests", "status 429", "code 429", "http 429"} {
		if strings.Contains(lower, needle) {
			return time.Time{}, true
		}
	}
	return time.Time{}, false
}

// agyHandoffNote asks agy for a handoff summary or chat name over ACP, in its
// isolated session when the chat has one, in plan mode so it changes nothing.
func agyHandoffNote(ctx context.Context, cfg Config, prompt string) (string, error) {
	dir := cfg.Workspace
	if cfg.MachineID != "" {
		var err error
		if dir, err = agyMachineDir(cfg); err != nil {
			return "", err
		}
	} else if dir == "" {
		dir = os.TempDir()
	}
	args, err := agyIsolatedArgs(agyProfileRemote)
	if err != nil {
		return "", err
	}
	cmd, err := agyACPCommand(ctx, dir, args...)
	if err != nil {
		return "", err
	}
	conn, err := startACPConn(ctx, cmd)
	if err != nil {
		return "", err
	}
	defer conn.close(ctx.Err() != nil)

	if _, err := conn.call(ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
		"clientInfo":         map[string]any{"name": "1loop", "version": "1"},
	}); err != nil {
		return "", err
	}

	session := HarnessSession(cfg)
	var sessRaw json.RawMessage
	if session != "" {
		raw, rerr := conn.call(ctx, "session/resume", map[string]any{
			"sessionId":  session,
			"cwd":        dir,
			"mcpServers": []map[string]any{},
		})
		if rerr != nil {
			return "", fmt.Errorf("Antigravity could not resume session %s: %w", session, rerr)
		}
		sessRaw = raw
	} else {
		sessRaw, err = conn.call(ctx, "session/new", map[string]any{
			"cwd":        dir,
			"mcpServers": []map[string]any{},
		})
		if err != nil {
			return "", err
		}
	}
	var sessResp struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(sessRaw, &sessResp); err != nil || sessResp.SessionID == "" {
		return "", fmt.Errorf("Antigravity did not return a session id")
	}
	session = sessResp.SessionID

	_, _ = conn.call(ctx, "session/set_mode", map[string]any{"sessionId": session, "modeId": "plan"})
	if cfg.Model != "" && cfg.Model != "default" {
		if _, err := conn.call(ctx, "session/set_config_option", map[string]any{
			"sessionId": session, "configId": "model", "value": cfg.Model,
		}); err != nil {
			_, _ = conn.call(ctx, "session/set_model", map[string]any{
				"sessionId": session, "modelId": cfg.Model,
			})
		}
	}

	done := make(chan error, 1)
	go func() {
		_, perr := conn.call(ctx, "session/prompt", map[string]any{
			"sessionId": session,
			"prompt":    acpPromptBlocks(Message{Role: "user", Content: prompt}, ""),
		})
		done <- perr
	}()

	var out strings.Builder
	collect := func(raw json.RawMessage) {
		var envelope struct {
			Update acpSessionUpdate `json:"update"`
		}
		if json.Unmarshal(raw, &envelope) != nil {
			return
		}
		if envelope.Update.SessionUpdate == "agent_message_chunk" {
			out.WriteString(acpTextContent(envelope.Update.Content))
		}
	}

	for {
		select {
		case <-ctx.Done():
			conn.notify("session/cancel", map[string]any{"sessionId": session})
			return "", ctx.Err()
		case upd := <-conn.updates:
			collect(upd.Params)
		case req := <-conn.requests:
			// Plan mode should not ask to run tools; deny any unexpected request.
			conn.reply(req.ID, map[string]any{"outcome": map[string]any{"outcome": "cancelled"}})
		case perr := <-done:
		drain:
			for {
				select {
				case upd := <-conn.updates:
					collect(upd.Params)
				default:
					break drain
				}
			}
			if perr != nil {
				return "", fmt.Errorf("Antigravity did not write the summary: %s", core.TruncateText(perr.Error(), 300))
			}
			if strings.TrimSpace(out.String()) == "" {
				return "", fmt.Errorf("Antigravity ended without an answer")
			}
			return out.String(), nil
		}
	}
}
