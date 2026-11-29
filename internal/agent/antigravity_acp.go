// SPDX-License-Identifier: MPL-2.0

package agent

// Antigravity CLI over Agent Client Protocol (ACP v1, JSON-RPC over stdio):
//
//	agy acp [--dangerously-skip-permissions] [--process-per-session]
//
// ACP gives 1loop a long-lived session with native in-session permission
// prompts, streaming deltas and thoughts, tool calls with diffs, steering,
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

// agyACPArgs builds the CLI flags for `agy acp`.
func agyACPArgs(cfg Config, hasMCP bool) []string {
	var args []string
	if cfg.ApprovalMode == "yolo" {
		args = append(args, "--dangerously-skip-permissions")
	}
	if hasMCP {
		args = append(args, "--process-per-session")
	}
	return args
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

	updates  chan acpMessage
	requests chan acpMessage
	readDone chan struct{}
	readErr  error
	procDone chan struct{}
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
			c.requests <- msg
		case msg.Method != "":
			// Agent -> Client notification (e.g. session/update).
			c.updates <- msg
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
	c.closeStdin()
	_ = c.cmd.Wait()
	close(c.procDone)
	if forceKill {
		platform.KillProcessTree(c.cmd)
	}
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
	Used          int             `json:"used,omitempty"`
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
		InputTokens      int `json:"inputTokens"`
		OutputTokens     int `json:"outputTokens"`
		CachedReadTokens int `json:"cachedReadTokens"`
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

// acpAutoApproveMCP reports whether name is one of 1loop's own 1loop_todo MCP
// tools (including Loopy's AssistantTools) that should run without an extra
// harness permission prompt (matching claudecode.go).
func acpAutoApproveMCP(cfg Config, name string) bool {
	tool, ok := strings.CutPrefix(name, "mcp_1loop_todo_")
	if !ok {
		tool, ok = strings.CutPrefix(name, "mcp__1loop_todo__")
	}
	if !ok {
		return false
	}
	if cfg.Assistant != nil && cfg.Assistant.has(tool) {
		return true
	}
	switch tool {
	case "update_todo", "wrap_up", "memory", "settings", "subchat", "chats", "change_directory", "request_directory":
		return true
	}
	return isGoalTool(tool) || strings.HasPrefix(tool, "browser_")
}

// runAntigravityACP runs one task in `agy acp`: establishes an ACP v1 stdio
// session, streams thoughts/deltas/tool calls, handles in-session permission
// prompts without restarting the process, and supports steering and queued
// follow-ups on the same session.
func (backend *App) runAntigravityACP(ctx context.Context, cfg Config, history []Message, inboxValue Inbox, emit emitter) error {
	if len(history) == 0 {
		return fmt.Errorf("Nothing to send")
	}
	if cfg.Machine != nil || cfg.MachineID != "" {
		return fmt.Errorf("Antigravity works on this computer's projects only")
	}
	if os.Getenv("ONELOOP_PROJECT_LAUNCHER") != "" {
		return fmt.Errorf("Antigravity is not available in the phone's local runtime yet: its tools would not stay inside the project")
	}
	ctx = toolContext(ctx, cfg)

	var mcpServers []map[string]any
	var stopMCP func()
	if cfg.Todo != nil || cfg.Assistant != nil {
		binding := newTodoMCPBinding(ctx, cfg, emit)
		endpoint, token, stop, err := backend.startTodoMCPServer(binding)
		if err != nil {
			return err
		}
		stopMCP = stop
		defer stopMCP()
		mcpServers = []map[string]any{{
			"type": "http",
			"name": "1loop_todo",
			"url":  endpoint,
			"headers": []map[string]string{
				{"name": "Authorization", "value": "Bearer " + token},
			},
		}}
	} else {
		mcpServers = []map[string]any{}
	}

	processCtx, stopProcess := context.WithCancel(ctx)
	defer stopProcess()

	cwd := cfg.Workspace
	if cwd == "" {
		cwd = os.TempDir()
	}

	args := agyACPArgs(cfg, len(mcpServers) > 0)
	cmd, err := agyACPCommand(processCtx, cwd, args...)
	if err != nil {
		return err
	}
	platform.Devf("agy", "start acp in %s: %s", cwd, strings.Join(cmd.Args, " "))
	conn, err := startACPConn(processCtx, cmd)
	if err != nil {
		return err
	}
	defer func() {
		conn.close(ctx.Err() != nil)
	}()

	emit("activity", Activity{State: "wait"})

	// 1. ACP initialize handshake.
	initRaw, err := conn.call(ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
		"clientInfo":         map[string]any{"name": "1loop", "version": "1"},
	})
	if err != nil {
		return err
	}
	var initResp struct {
		AgentCapabilities struct {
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
	supportsSystemAppend := initResp.AgentCapabilities.Meta.Antigravity.SystemPrompt.Append

	// 2. Build session metadata and recap preface.
	messages := append([]Message(nil), history...)
	prompt := messages[len(messages)-1]
	session := HarnessSession(cfg)
	budget := RecapBudget(cfg)

	systemAppend := ""
	if cfg.Assistant != nil {
		systemAppend = cfg.Assistant.Prompt + "\n\nYou are not a coding agent in this session: what the prompt above says of software tasks does not apply. Your tools are the mcp_1loop_todo_ ones."
	} else if strings.TrimSpace(cfg.UserInstructions) != "" {
		systemAppend = cfg.UserInstructions
	}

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
		return preface
	}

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

	resumed := false
	var sessRaw json.RawMessage
	if session != "" {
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
			return err
		}
	}
	var sessResp struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(sessRaw, &sessResp); err != nil || sessResp.SessionID == "" {
		return fmt.Errorf("Antigravity did not return a session id")
	}
	if sessResp.SessionID != session {
		session = sessResp.SessionID
		emit("session", agySessionPrefix+session)
	}

	// 3. Configure model, effort, and approval mode.
	if cfg.Model != "" && cfg.Model != "default" {
		if _, err := conn.call(ctx, "session/set_config_option", map[string]any{
			"sessionId": session, "configId": "model", "value": cfg.Model,
		}); err != nil {
			modelID := cfg.Model
			if cfg.Effort != "" {
				modelID = cfg.Model + "-" + cfg.Effort
			}
			_, _ = conn.call(ctx, "session/set_model", map[string]any{
				"sessionId": session, "modelId": modelID,
			})
		} else if cfg.Effort != "" {
			_, _ = conn.call(ctx, "session/set_config_option", map[string]any{
				"sessionId": session, "configId": "thought_level", "value": cfg.Effort,
			})
		}
	}
	switch cfg.ApprovalMode {
	case "auto":
		_, _ = conn.call(ctx, "session/set_mode", map[string]any{"sessionId": session, "modeId": "auto"})
	case "yolo":
		// Already started with --dangerously-skip-permissions.
	default:
		_, _ = conn.call(ctx, "session/set_mode", map[string]any{"sessionId": session, "modeId": "default"})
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
		outcome ToolOutcome
		tool    string
		started time.Time
	}
	calls := map[string]*pendingCall{}
	status := &announcer{emit: emit}
	text := ""
	usage := 0

	flushText := func() {
		if strings.TrimSpace(text) != "" {
			answered = true
			messages = append(messages, Message{Role: "assistant", Content: text, Usage: usage})
			emit("message_end", nil)
		}
		text = ""
	}
	recordTool := func(p *pendingCall) {
		call := ToolCall{ID: p.outcome.ID, Type: "function"}
		call.Function.Name, call.Function.Arguments = p.outcome.Name, p.outcome.Args
		messages = append(messages, Message{Role: "assistant", ToolCalls: []ToolCall{call}},
			Message{Role: "tool", ToolCallID: p.outcome.ID, Content: p.outcome.modelText()})
		emit("tool_result", p.outcome)
	}

	type promptDone struct {
		raw json.RawMessage
		err error
	}
	promptCh := make(chan promptDone, 8)
	inFlight := 0
	sendPrompt := func(msg Message, preface string) {
		inFlight++
		blocks := acpPromptBlocks(msg, preface)
		go func() {
			raw, perr := conn.call(ctx, "session/prompt", map[string]any{
				"sessionId": session,
				"prompt":    blocks,
			})
			promptCh <- promptDone{raw: raw, err: perr}
		}()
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
			if text == "" {
				status.set(Activity{State: "think"})
			}
		case "agent_message_chunk":
			if delta := acpTextContent(u.Content); delta != "" {
				text += delta
				status.last = Activity{State: "write"}
				emit("delta", delta)
			}
		case "usage_update":
			if u.Used > 0 {
				usage = u.Used
				emit("usage", usage)
			}
		case "tool_call", "tool_call_update":
			id := u.ToolCallID
			if id == "" {
				return
			}
			p := calls[id]
			if p == nil {
				flushText()
				name := cmp.Or(u.Name, u.Title, u.Kind, "tool")
				input := acpToolInput(u.RawInput, u.Args)
				tool, toolArgs := agyTool(cfg.Workspace, name, input)
				p = &pendingCall{
					outcome: ToolOutcome{ID: id, Name: tool, Args: toolArgs},
					tool:    name,
					started: time.Now(),
				}
				calls[id] = p
				status.set(Activity{State: "call", Tool: tool, Detail: claudeTarget(cfg.Workspace, toolArgs)})
				emit("tool", p.outcome)
				emit("tool_exec", p.outcome)
			}
			if u.Status == "completed" || u.Status == "failed" {
				delete(calls, id)
				answered = true
				p.outcome.Elapsed = time.Since(p.started)
				p.outcome.Output = acpToolOutput(u.RawOutput, u.Content)
				if u.Status == "failed" && p.outcome.Err == nil {
					errText := strings.TrimSpace(p.outcome.Output)
					if errText == "" {
						errText = "Tool call failed"
					}
					p.outcome.Err = errors.New(FirstLine(errText))
				}
				recordTool(p)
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
		name := cmp.Or(req.ToolCall.Name, req.ToolCall.Title, "action")
		if cfg.ApprovalMode == "yolo" || acpAutoApproveMCP(cfg, name) {
			conn.reply(msg.ID, map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": allowOpt}})
			return
		}
		input := acpToolInput(req.ToolCall.RawInput, req.ToolCall.Args)
		tool, toolArgs := agyTool(cfg.Workspace, name, input)
		var title, preview string
		if tool == "shell" {
			_, command, _ := ToolArgs(toolArgs)
			title, preview = "Run command?", cfg.Workspace+"\n\n$ "+command
		} else {
			title, preview = "Allow "+name+"?", cmp.Or(toolArgs, req.ToolCall.Title)
		}
		go func() {
			approved := backend.confirm(ctx, emit, title, preview)
			if ctx.Err() != nil {
				conn.reply(msg.ID, map[string]any{"outcome": map[string]any{"outcome": "cancelled"}})
				return
			}
			chosen := denyOpt
			if approved {
				chosen = allowOpt
			}
			conn.reply(msg.ID, map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": chosen}})
		}()
	}

	sendPrompt(prompt, buildPreface(resumed))

	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()

	for inFlight > 0 {
		select {
		case <-ctx.Done():
			conn.notify("session/cancel", map[string]any{"sessionId": session})
			return ctx.Err()
		case <-tick.C:
			for _, extra := range inboxValue.Steer() {
				messages = append(messages, extra)
				emit("injected", extra)
				sendPrompt(extra, "")
			}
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
				if limited, ok := claudeLimit(0, res.err.Error()); ok {
					failure = &RateLimitError{Cause: failure, Reset: limited}
				}
				return failure
			}
			var pr acpPromptResult
			_ = json.Unmarshal(res.raw, &pr)
			if pr.Usage != nil {
				recordUsage(cfg, spentTokens{tokens: usageTokens(pr.Usage.InputTokens, pr.Usage.OutputTokens, pr.Usage.CachedReadTokens)})
			}
			flushText()
			if pr.StopReason == "cancelled" {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return fmt.Errorf("Antigravity canceled the turn before finishing")
			}
			if inFlight == 0 {
				if next, ok := inboxValue.Next(); ok {
					messages = append(messages, next)
					emit("injected", next)
					sendPrompt(next, "")
				}
			}
		}
	}

	if !answered && ctx.Err() == nil {
		return fmt.Errorf("Antigravity stopped without answering")
	}
	return ctx.Err()
}

// agyHandoffNote asks agy for a handoff summary or chat name over ACP, in its
// conversation when the chat has one, in plan mode so it changes nothing.
func agyHandoffNote(ctx context.Context, cfg Config, prompt string) (string, error) {
	dir := cfg.Workspace
	if cfg.MachineID != "" || dir == "" {
		dir = os.TempDir()
	}
	cmd, err := agyACPCommand(ctx, dir)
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
		if raw, rerr := conn.call(ctx, "session/resume", map[string]any{
			"sessionId":  session,
			"cwd":        dir,
			"mcpServers": []map[string]any{},
		}); rerr == nil {
			sessRaw = raw
		}
	}
	if len(sessRaw) == 0 {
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
