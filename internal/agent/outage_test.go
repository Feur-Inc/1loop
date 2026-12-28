// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// cable is the network between 1loop and a server: cut, what is connected
// goes silent without closing and nothing new connects, as when the
// internet goes away.
type cable struct {
	t       *testing.T
	address string
	to      string
	mu      sync.Mutex
	ln      net.Listener
	conns   []net.Conn
	silent  chan struct{} // closed by the cut
}

func newCable(t *testing.T, handler http.Handler) *cable {
	t.Helper()
	server := httptest.NewServer(handler)
	c := &cable{t: t, address: "127.0.0.1:0", to: server.Listener.Addr().String()}
	c.plug()
	t.Cleanup(func() {
		c.cut()
		c.mu.Lock()
		for _, conn := range c.conns {
			conn.Close()
		}
		c.mu.Unlock()
		server.CloseClientConnections()
		server.Close()
	})
	return c
}

func (c *cable) url() string { return "http://" + c.address }

func (c *cable) plug() {
	c.mu.Lock()
	plugged := c.ln != nil
	c.mu.Unlock()
	if plugged {
		return
	}
	var ln net.Listener
	var err error
	for range 100 {
		if ln, err = net.Listen("tcp", c.address); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		c.t.Error(err)
		return
	}
	silent := make(chan struct{})
	c.mu.Lock()
	c.address, c.ln, c.silent = ln.Addr().String(), ln, silent
	c.mu.Unlock()
	go func() {
		for {
			near, err := ln.Accept()
			if err != nil {
				return
			}
			far, err := net.Dial("tcp", c.to)
			if err != nil {
				near.Close()
				return
			}
			c.mu.Lock()
			c.conns = append(c.conns, near, far)
			c.mu.Unlock()
			pass := func(to, from net.Conn) {
				buffer := make([]byte, 32<<10)
				for {
					n, err := from.Read(buffer)
					select {
					case <-silent:
						return // neither a byte nor a close gets through
					default:
					}
					if n > 0 {
						to.Write(buffer[:n])
					}
					if err != nil {
						to.Close()
						return
					}
				}
			}
			go pass(near, far)
			go pass(far, near)
		}
	}()
}

func (c *cable) cut() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ln != nil {
		close(c.silent)
		c.ln.Close()
		c.ln = nil
	}
}

func fastOutages(t *testing.T) {
	t.Helper()
	fastRetries(t)
	streamIdleTimeout = time.Minute
	quiet, every, slow, note, grace, limit, pause := outageQuiet, outageEvery, outageEverySlow, outageNoteAfter, resumeGrace, resumeLimit, restartPause
	outageQuiet, outageEvery, outageEverySlow, outageNoteAfter = 200*time.Millisecond, 50*time.Millisecond, 50*time.Millisecond, 100*time.Millisecond
	resumeGrace, resumeLimit, restartPause = 300*time.Millisecond, 1500*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() {
		outageQuiet, outageEvery, outageEverySlow, outageNoteAfter = quiet, every, slow, note
		resumeGrace, resumeLimit, restartPause = grace, limit, pause
	})
}

// outageRun runs a task and calls on for each of its events.
type outageRun struct {
	mu      sync.Mutex
	text    strings.Builder
	notes   []string
	states  []string
	history []Message
}

func (run *outageRun) do(t *testing.T, ctx context.Context, cfg Config, on func(kind string, value any)) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	return (&App{}).Run(ctx, cfg, []Message{{Role: "user", Content: "count to four"}}, inbox, func(kind string, value any) {
		run.mu.Lock()
		switch kind {
		case "delta":
			run.text.WriteString(value.(string))
		case "note":
			run.notes = append(run.notes, value.(string))
		case "activity":
			run.states = append(run.states, value.(Activity).State)
		case "history":
			run.history = value.([]Message)
		}
		run.mu.Unlock()
		on(kind, value)
	})
}

func (run *outageRun) resumedOnce(t *testing.T) {
	t.Helper()
	states := strings.Join(run.states, " ")
	if !strings.Contains(states, "offline") || !strings.Contains(states, "reconnect") {
		t.Errorf("the chat did not say it was offline, then back: %s", states)
	}
	if len(run.notes) != 2 || !strings.HasPrefix(run.notes[0], "Connection lost: ") || !strings.HasPrefix(run.notes[1], "Connection back after ") {
		t.Errorf("notes: %q", run.notes)
	}
}

func sayChunk(w http.ResponseWriter, text string) {
	fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%q}}]}\n\n", text)
	w.(http.Flusher).Flush()
}

func countingModel(requests *[]string, mu *sync.Mutex, answer func(call int, w http.ResponseWriter, r *http.Request)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		*requests = append(*requests, string(body))
		call := len(*requests)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		answer(call, w, r)
	})
}

// Cut in the middle of an answer, the task goes on from the words already
// on screen once the connection is back.
func TestOutageInTheMiddleOfAnAnswer(t *testing.T) {
	fastOutages(t)
	var requests []string
	var mu sync.Mutex
	line := newCable(t, countingModel(&requests, &mu, func(call int, w http.ResponseWriter, r *http.Request) {
		if call == 1 {
			sayChunk(w, "one two ")
			<-r.Context().Done() // the rest never gets through
			return
		}
		streamAnswer(w, "three four")
	}))
	run := &outageRun{}
	cfg := Config{Provider: "compatible", BaseURL: line.url() + "/v1", Model: "mock", Workspace: t.TempDir()}
	err := run.do(t, context.Background(), cfg, func(kind string, value any) {
		if kind == "delta" && value == "one two " {
			line.cut()
		}
		if kind == "activity" && value.(Activity).State == "offline" {
			time.AfterFunc(400*time.Millisecond, line.plug)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.text.String() != "one two three four" {
		t.Errorf("on screen: %q", run.text.String())
	}
	run.resumedOnce(t)
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 || !strings.Contains(requests[1], `"content":"one two "`) || !strings.Contains(requests[1], "The connection was lost") {
		t.Fatalf("%d requests, the last: %s", len(requests), requests[len(requests)-1])
	}
	if last := run.history[len(run.history)-1]; last.Role != "assistant" || last.Content != "three four" {
		t.Errorf("history ends with %+v", last)
	}
}

// An outage longer than every retry, between two steps of a task.
func TestOutageOutlastsTheRetries(t *testing.T) {
	fastOutages(t)
	var requests []string
	var mu sync.Mutex
	var line *cable
	line = newCable(t, countingModel(&requests, &mu, func(call int, w http.ResponseWriter, r *http.Request) {
		if call == 1 {
			fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"list_directory","arguments":"{\"path\":\".\"}"}}]}}]}`+"\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		streamAnswer(w, "done")
	}))
	run := &outageRun{}
	cfg := Config{Provider: "vllm", BaseURL: line.url() + "/v1", Model: "mock", Workspace: t.TempDir()}
	err := run.do(t, context.Background(), cfg, func(kind string, value any) {
		if kind == "tool_result" {
			line.cut()
		}
		if kind == "activity" && value.(Activity).State == "offline" {
			time.AfterFunc(2*time.Second, line.plug)
		}
	})
	if err != nil || run.text.String() != "done" {
		t.Fatalf("%q, %v", run.text.String(), err)
	}
	run.resumedOnce(t)
	if len(requests) != 2 || strings.Contains(requests[1], "The connection was lost") {
		t.Errorf("a step nothing was written of is asked again as it was: %d requests", len(requests))
	}
}

// A model that thinks for long without a word is not an outage: its server
// answers. Neither is a broken stream, which the task goes on from.
func TestSilenceIsNotAnOutage(t *testing.T) {
	fastOutages(t)
	var requests []string
	var mu sync.Mutex
	line := newCable(t, countingModel(&requests, &mu, func(call int, w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		if call == 1 {
			time.Sleep(5 * outageQuiet)
			sayChunk(w, "half ")
			return // broken, on a network that works
		}
		streamAnswer(w, "whole")
	}))
	run := &outageRun{}
	cfg := Config{Provider: "compatible", BaseURL: line.url() + "/v1", Model: "mock", Workspace: t.TempDir()}
	if err := run.do(t, context.Background(), cfg, func(string, any) {}); err != nil {
		t.Fatal(err)
	}
	if run.text.String() != "half whole" || len(requests) != 2 || len(run.notes) != 0 || strings.Contains(strings.Join(run.states, " "), "offline") {
		t.Fatalf("%q, %d requests, notes %q, states %q", run.text.String(), len(requests), run.notes, run.states)
	}
}

// Stop and pause end the wait; a server that never answered is an error at
// once (a wrong address, a local server not started).
func TestOutageWaitEnds(t *testing.T) {
	fastOutages(t)
	var requests []string
	var mu sync.Mutex
	line := newCable(t, countingModel(&requests, &mu, func(int, http.ResponseWriter, *http.Request) {}))
	line.cut()
	cfg := Config{Provider: "compatible", BaseURL: line.url() + "/v1", Model: "mock", Workspace: t.TempDir()}
	run := &outageRun{}
	if err := run.do(t, context.Background(), cfg, func(string, any) {}); err == nil || strings.Contains(strings.Join(run.states, " "), "offline") {
		t.Fatalf("a server that never answered was waited for: %v, %q", err, run.states)
	}
	answeredHosts.Store(line.address, true)
	ctx, stop := context.WithCancel(context.Background())
	started := time.Now()
	err := (&outageRun{}).do(t, ctx, cfg, func(kind string, value any) {
		if kind == "activity" && value.(Activity).State == "offline" {
			time.AfterFunc(100*time.Millisecond, stop)
		}
	})
	if !errors.Is(err, context.Canceled) || time.Since(started) > 5*time.Second {
		t.Fatalf("Stop during an outage: %v after %s", err, time.Since(started))
	}
	cfg.Pause = NewPauseSignal()
	if err := (&outageRun{}).do(t, context.Background(), cfg, func(kind string, value any) {
		if kind == "activity" && value.(Activity).State == "offline" {
			cfg.Pause.Ask()
		}
	}); !errors.Is(err, ErrPaused) {
		t.Fatalf("pause during an outage: %v", err)
	}
}

// outageClaude puts on PATH a claude cut in the middle of its first answer.
// how: "stuck" stays silent until it is interrupted, "gives-up" ends its
// turn on the error, "dead" answers nothing more, "late" ends its answer by
// itself as it is interrupted, "search" was searching the web.
func outageClaude(t *testing.T, how string) (dir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake claude is a Python script")
	}
	dir = t.TempDir()
	script := `#!/usr/bin/env python3
import json, os, sys
here, how = ` + fmt.Sprintf("%q, %q", dir, how) + `
def out(**event):
    print(json.dumps(event), flush=True)
def log(name, text):
    with open(os.path.join(here, name), "a") as f:
        f.write(text + "\n")
def delta(text):
    out(type="stream_event", event={"type": "content_block_delta", "index": 0, "delta": {"type": "text_delta", "text": text}})
def said(text, model="claude-x"):
    out(type="assistant", message={"id": "m", "model": model, "content": [{"type": "text", "text": text}]})
log("starts", "--resume s1" if "--resume" in sys.argv else "new")
restarted = "--resume" in sys.argv
prompts = 0
for line in sys.stdin:
    event = json.loads(line)
    request = event.get("request", {}).get("subtype")
    if request == "get_context_usage":
        out(type="control_response", response={"subtype": "success", "request_id": "1loop-context", "response": {}})
    elif request == "interrupt" and how == "stuck":
        said("one two ")
        out(type="user", message={"content": [{"type": "text", "text": "[Request interrupted by user]"}]})
        out(type="result", subtype="error_during_execution", is_error=True, result="", session_id="s1")
    elif request == "interrupt" and how == "late":
        delta("three four")
        said("one two three four")
        out(type="result", subtype="success", is_error=False, result="one two three four", session_id="s1")
    elif event.get("type") == "user":
        prompts += 1
        log("prompts", line)
        out(type="system", subtype="init", session_id="s1", apiKeySource="none")
        if prompts == 1 and not restarted:
            out(type="stream_event", event={"type": "message_start", "message": {"id": "m", "model": "claude-x"}})
            if how == "search":
                out(type="assistant", message={"id": "s", "model": "claude-x", "content": [{"type": "tool_use", "id": "t1", "name": "WebSearch", "input": {"query": "x"}}]})
            delta("one two ")
            if how == "gives-up":
                out(type="system", subtype="api_retry", attempt=1, error_status=None)
                said("API Error: Unable to connect to API (ConnectionRefused)", "<synthetic>")
                out(type="result", subtype="success", is_error=True, result="API Error: Unable to connect to API (ConnectionRefused)", session_id="s1")
        elif how not in ("dead", "search") or restarted:
            delta("three four")
            said("three four")
            out(type="result", subtype="success", is_error=False, result="three four", session_id="s1")
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
	return dir
}

func fileLines(path string) []string {
	data, _ := os.ReadFile(path)
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestClaudeCodeResumesAfterAnOutage(t *testing.T) {
	for _, c := range []struct {
		how    string
		starts int
	}{{"stuck", 1}, {"gives-up", 1}, {"dead", 2}, {"late", 1}, {"search", 2}} {
		t.Run(c.how, func(t *testing.T) {
			fastOutages(t)
			dir := outageClaude(t, c.how)
			line := newCable(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			t.Setenv("ANTHROPIC_BASE_URL", line.url()) // known from the answer it was giving
			run := &outageRun{}
			cfg := Config{Provider: "claudecode", ConnectionID: "claude", Model: "sonnet", Workspace: t.TempDir(), ContextKey: "outage-" + c.how}
			t.Cleanup(func() { DropClaudeProcess(cfg.ContextKey) })
			searching := 0
			err := run.do(t, context.Background(), cfg, func(kind string, value any) {
				switch kind {
				case "tool":
					searching++
				case "tool_result":
					searching--
				}
				if kind == "delta" && value == "one two " {
					line.cut()
				}
				if kind == "activity" && value.(Activity).State == "offline" {
					time.AfterFunc(400*time.Millisecond, line.plug)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if run.text.String() != "one two three four" {
				t.Errorf("on screen: %q", run.text.String())
			}
			run.resumedOnce(t)
			if searching != 0 {
				t.Error("a search cut off still shows as running")
			}
			if starts := fileLines(filepath.Join(dir, "starts")); len(starts) != c.starts || c.starts == 2 && !strings.Contains(starts[1], "--resume s1") {
				t.Errorf("claude started %d times, want %d: %q", len(starts), c.starts, starts)
			}
			prompts := fileLines(filepath.Join(dir, "prompts"))
			if c.how == "late" {
				if len(prompts) != 1 {
					t.Errorf("a turn that had ended was asked for again: %q", prompts)
				}
			} else if last := prompts[len(prompts)-1]; !strings.Contains(last, "The connection was lost") {
				t.Errorf("the model was not told to go on: %s", last)
			}
		})
	}
}

func TestAntigravityResumesAfterAnOutage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}
	for _, how := range []string{"stuck", "gives-up", "dead", "late", "leaves", "gives-up and leaves"} {
		t.Run(how, func(t *testing.T) {
			fastOutages(t)
			dir := t.TempDir()
			script := `#!/usr/bin/env python3
import json, os, sys, time
here, how = ` + fmt.Sprintf("%q, %q", dir, how) + `
def send(**frame):
    print(json.dumps(dict(jsonrpc="2.0", **frame)), flush=True)
def say(text):
    send(method="session/update", params={"sessionId": "g1", "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": text}}})
stuck, restarted = None, False
for line in sys.stdin:
    frame = json.loads(line)
    method, id = frame.get("method"), frame.get("id")
    with open(os.path.join(here, "log"), "a") as f:
        f.write(line)
    if method == "initialize":
        send(id=id, result={"protocolVersion": 1, "agentCapabilities": {}})
    elif method in ("session/new", "session/resume"):
        restarted = method == "session/resume"
        send(id=id, result={"sessionId": "g1"})
    elif method == "session/cancel":
        if stuck and how == "stuck":
            send(id=stuck, result={"stopReason": "cancelled"})
        elif stuck and how == "late":
            say("three four")
            send(id=stuck, result={"stopReason": "end_turn"})
    elif method == "session/prompt":
        if "connection was lost" in line and (how in ("stuck", "gives-up") or restarted):
            say("three four")
            send(id=id, result={"stopReason": "end_turn"})
        else:
            stuck = id
            say("one two ")
            if how.startswith("gives-up"):
                send(id=id, error={"code": -32603, "message": "Post https://x: dial tcp: lookup x: no such host"})
            if how.endswith("leaves"):
                time.sleep(0.6 if how == "leaves" else 0)
                sys.exit(0)
    elif id is not None:
        send(id=id, result={})
`
			if err := os.WriteFile(filepath.Join(dir, "agy"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("HOME", t.TempDir())
			line := newCable(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			answeredHosts.Store(line.address, true)
			old := agyCheckURL
			agyCheckURL = line.url()
			t.Cleanup(func() { agyCheckURL = old })
			run := &outageRun{}
			cfg := Config{Provider: "antigravity", Workspace: t.TempDir(), Model: "gemini-test"}
			err := run.do(t, context.Background(), cfg, func(kind string, value any) {
				if kind == "delta" && value == "one two " {
					line.cut()
				}
				if kind == "activity" && value.(Activity).State == "offline" {
					time.AfterFunc(400*time.Millisecond, line.plug)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if run.text.String() != "one two three four" {
				t.Errorf("on screen: %q", run.text.String())
			}
			run.resumedOnce(t)
			log, _ := os.ReadFile(filepath.Join(dir, "log"))
			if resumes := strings.Count(string(log), `"session/resume"`); resumes != map[string]int{"dead": 1, "leaves": 1, "gives-up and leaves": 1}[how] {
				t.Errorf("%d restarts of the session", resumes)
			}
			if asked := strings.Count(string(log), `"session/prompt"`); how == "late" && asked != 1 {
				t.Errorf("a turn that had ended was asked for again: %s", log)
			}
		})
	}
}

func TestOutageTargets(t *testing.T) {
	t.Setenv("ANTHROPIC_BASE_URL", "")
	for _, c := range []struct {
		cfg   Config
		host  string
		local bool
	}{
		{Config{Provider: "openai"}, "chatgpt.com", false},
		{Config{Provider: "openrouter"}, "openrouter.ai", false},
		{Config{Provider: "claudecode"}, "api.anthropic.com", false},
		{Config{Provider: "antigravity"}, "www.gstatic.com", false},
		{Config{Provider: "vllm"}, "localhost:8000", true},
		{Config{Provider: "compatible", BaseURL: "http://192.168.1.20:11434/v1"}, "192.168.1.20:11434", true},
		{Config{Provider: "compatible", BaseURL: "https://api.deepseek.com/v1"}, "api.deepseek.com", false},
	} {
		if target := outageTarget(c.cfg); target.host() != c.host || target.local() != c.local {
			t.Errorf("%s: %q, local %v", c.cfg.Provider, target.host(), target.local())
		}
	}
	if (netTarget{"http://localhost:1"}).worthWaiting() || !(netTarget{"https://chatgpt.com"}).worthWaiting() {
		t.Error("what is worth waiting for")
	}
	if addressGone(net.IPv4(127, 0, 0, 1)) || !addressGone(net.IPv4(203, 0, 113, 7)) {
		t.Error("addressGone")
	}
}

func TestOutageWords(t *testing.T) {
	for text, want := range map[string]bool{
		"API Error: Unable to connect to API (ECONNREFUSED)": true,
		"API Error: Request timed out.":                      true,
		"dial tcp: lookup x: no such host":                   true,
		"API Error: 529 Overloaded":                          false,
		"Claude Code is not signed in":                       false,
	} {
		if networkText(text) != want {
			t.Errorf("%q: %v", text, !want)
		}
	}
	now := time.Now()
	for want, activity := range map[string]Activity{
		"Connection lost, waiting for the internet: 2 min 05 s": {State: "offline", Since: now.Add(-125 * time.Second)},
		"Connection lost, waiting for 192.168.1.20:8000":        {State: "offline", Detail: "192.168.1.20:8000"},
		"Connection back, resuming the task":                    {State: "reconnect"},
	} {
		if got := ActivityLabel(activity, now); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	long, _ := json.Marshal(continueAfterOutage(strings.Repeat("é", 5000)).Content)
	if !json.Valid(long) || strings.Count(string(long), "é") != 2000 {
		t.Error("the unfinished text is cut to its end")
	}
}

// A server that never answered (an address with a mistake, a proxy not
// started) is an error to show, not an outage to wait for.
func TestClaudeCodeServerNeverSeen(t *testing.T) {
	fastOutages(t)
	outageClaude(t, "gives-up")
	line := newCable(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	line.cut()
	t.Setenv("ANTHROPIC_BASE_URL", line.url())
	script := filepath.Join(os.Getenv("PATH")[:strings.IndexByte(os.Getenv("PATH"), os.PathListSeparator)], "claude")
	data, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	silent := strings.Replace(string(data), `            delta("one two ")`, "", 1) // the model never said a word
	silent = strings.Replace(silent, `            out(type="stream_event", event={"type": "message_start", "message": {"id": "m", "model": "claude-x"}})`, "", 1)
	if err := os.WriteFile(script, []byte(silent), 0o755); err != nil {
		t.Fatal(err)
	}
	run := &outageRun{}
	cfg := Config{Provider: "claudecode", ConnectionID: "claude", Model: "sonnet", Workspace: t.TempDir(), ContextKey: "outage-never"}
	t.Cleanup(func() { DropClaudeProcess(cfg.ContextKey) })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = run.do(t, ctx, cfg, func(string, any) {})
	if err == nil || !strings.Contains(err.Error(), "Unable to connect") || strings.Contains(strings.Join(run.states, " "), "offline") {
		t.Errorf("ended with %v, after %q", err, run.states)
	}
}

// Paused during an outage, the chat keeps what the model had written.
func TestClaudeCodePausedDuringAnOutage(t *testing.T) {
	fastOutages(t)
	outageClaude(t, "stuck")
	line := newCable(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Setenv("ANTHROPIC_BASE_URL", line.url())
	run := &outageRun{}
	cfg := Config{Provider: "claudecode", ConnectionID: "claude", Model: "sonnet", Workspace: t.TempDir(), ContextKey: "outage-pause", Pause: NewPauseSignal()}
	t.Cleanup(func() { DropClaudeProcess(cfg.ContextKey) })
	err := run.do(t, context.Background(), cfg, func(kind string, value any) {
		if kind == "delta" {
			line.cut()
		}
		if kind == "activity" && value.(Activity).State == "offline" {
			cfg.Pause.Ask()
		}
	})
	if last := run.history[len(run.history)-1]; !errors.Is(err, ErrPaused) || last.Role != "assistant" || last.Content != "one two " {
		t.Errorf("ended with %v, history %+v", err, run.history)
	}
}

// Lost again before the model answered, the chat says so again.
func TestOutageAgainBeforeTheAnswer(t *testing.T) {
	fastOutages(t)
	var requests []string
	var mu sync.Mutex
	var line *cable
	line = newCable(t, countingModel(&requests, &mu, func(call int, w http.ResponseWriter, r *http.Request) {
		switch call {
		case 1:
			sayChunk(w, "one ")
		case 2:
			line.cut()
			time.AfterFunc(400*time.Millisecond, line.plug)
		default:
			streamAnswer(w, "two")
			return
		}
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	run := &outageRun{}
	cfg := Config{Provider: "compatible", BaseURL: line.url() + "/v1", Model: "mock", Workspace: t.TempDir()}
	var once sync.Once
	if err := run.do(t, context.Background(), cfg, func(kind string, value any) {
		if kind == "delta" && value == "one " {
			line.cut()
		}
		if kind == "activity" && value.(Activity).State == "offline" {
			once.Do(func() { time.AfterFunc(250*time.Millisecond, line.plug) })
		}
	}); err != nil {
		t.Fatal(err)
	}
	states := strings.Join(run.states, " ")
	if _, after, _ := strings.Cut(states, "reconnect"); !strings.Contains(after, "offline") {
		t.Errorf("the second loss was not told: %s", states)
	}
}

// A review cut off by an outage is made again once it is over, with all the
// chat; one the server refuses is not asked again and again.
func TestReviewAfterAnOutage(t *testing.T) {
	fastOutages(t)
	var bodies []string
	var mu sync.Mutex
	server := httptest.NewServer(countingModel(&bodies, &mu, func(call int, w http.ResponseWriter, r *http.Request) {
		if call == 1 {
			http.Error(w, `{"error":{"message":"bad request"}}`, http.StatusBadRequest)
			return
		}
		streamAnswer(w, `{"outcome":"allow"}`)
	}))
	defer server.Close()
	cfg := Config{Provider: "compatible", BaseURL: server.URL + "/v1", Model: "mock", Workspace: t.TempDir(), Review: &ReviewSession{}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ctx = withOutages(ctx, cfg, func(string, any) {})
	outagesOf(ctx).lost(outageTarget(cfg)) // the server is back, the model has not answered yet
	review := (&App{}).autoReviewer(cfg, func() []Message { return []Message{{Role: "user", Content: "keep the database"}} })
	if allow, _ := review(ctx, func(string, any) {}, "Run command?", "workspace\n\n$ dropdb"); allow || len(bodies) != 1 {
		t.Errorf("refused by the server: allowed %v after %d requests", allow, len(bodies))
	}
	allow, _ := review(ctx, func(string, any) {}, "Run command?", "workspace\n\n$ dropdb")
	if !allow || len(bodies) != 2 || !strings.Contains(bodies[1], "keep the database") {
		t.Errorf("the next review: allowed %v, sent %q", allow, bodies[1:])
	}
}
