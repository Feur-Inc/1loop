// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"database/sql"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func protoNumber(field, value uint64) []byte {
	return binary.AppendUvarint(binary.AppendUvarint(nil, field<<3), value)
}

func protoData(field uint64, parts ...[]byte) []byte {
	data := slices.Concat(parts...)
	return append(binary.AppendUvarint(binary.AppendUvarint(nil, field<<3|2), uint64(len(data))), data...)
}

func agyGroup(name string, kind, tokens uint64, parts ...string) []byte {
	group := [][]byte{protoData(1, []byte(name)), protoNumber(2, kind), protoNumber(3, 1), protoNumber(4, tokens)}
	for _, part := range parts {
		group = append(group, protoData(5, protoData(1, []byte(part)), protoNumber(3, tokens/uint64(len(parts)))))
	}
	return protoData(1, group...)
}

// agyCall is a model call's metadata as agy 1.6.4 saves it, with fields
// 1loop does not read around the breakdown.
func agyCall(groups ...[]byte) []byte {
	window := protoData(10, protoNumber(1, 1000), protoData(3, append(groups, protoNumber(2, 1000))...), protoNumber(4, 512000))
	return protoData(1, protoData(8, []byte("a tool")), protoData(9, protoNumber(2, 1<<64-1), window), protoData(10, protoNumber(1, 1)))
}

func saveAgyCalls(t *testing.T, session string, calls ...[]byte) {
	t.Helper()
	dir, err := agyGeminiDir()
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, "antigravity-cli", "conversations")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, session+".db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA journal_mode=WAL; CREATE TABLE gen_metadata (idx integer PRIMARY KEY, data blob, size integer NOT NULL DEFAULT 0)"); err != nil {
		t.Fatal(err)
	}
	for i, call := range calls {
		if _, err := db.Exec("INSERT INTO gen_metadata (idx, data) VALUES (?, ?)", i, call); err != nil {
			t.Fatal(err)
		}
	}
}

func contextTokens(usage *ContextUsage) map[string]int {
	tokens := map[string]int{}
	for _, category := range usage.Categories {
		tokens[category.Name] = category.Tokens
	}
	return tokens
}

// A Gemini chat has its window by category, as a Claude Code one, from the
// last call agy saved.
func TestAntigravityContextByCategory(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "with a space"))
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
	fakeAgyACP(t) // its session is acp-sess-1, and it counts 42 tokens
	saveAgyCalls(t, "acp-sess-1", agyCall(agyGroup("Tools", 2, 999, "old")), agyCall(
		agyGroup("System Prompt", 1, 20, "identity"),
		agyGroup("Mcp Tools", 4, 4, "mcp_servers"),
		agyGroup("Unspecified", 0, 10, "acp_system_prompt"),
		agyGroup("Workflows", 9, 3, "w"),
		agyGroup("Tools", 2, 16, "run_command", "mcp_1loop_todo_recall", "call_mcp_tool"),
		agyGroup("Chat Messages", 7, 31, "0: USER_INPUT")))
	backend := &App{Approvals: map[string]chan ApprovalAnswer{}}
	cfg := Config{Provider: "antigravity", Model: "gemini-4-neon", Workspace: t.TempDir()}
	var counts []ContextUsage
	emit := func(kind string, value any) {
		switch kind {
		case "approval":
			go backend.Approve(value.(map[string]any)["id"].(string), true)
		case "context_usage":
			counts = append(counts, value.(ContextUsage))
		}
	}
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	if err := backend.runAntigravity(context.Background(), cfg, []Message{{Role: "user", Content: "list"}}, inbox, emit); err != nil {
		t.Fatal(err)
	}
	if len(counts) != 2 { // during the turn, then at its end
		t.Fatalf("%d counts, want 2", len(counts))
	}
	// Its own tools by name, and those of 1loop's MCP server, none of which
	// is in the window.
	if got := counts[1].AgyTools; !slices.Equal(got, []string{"call_mcp_tool", "run_command"}) {
		t.Errorf("Antigravity's tools %q", got)
	}
	schemas := 0
	for _, tool := range counts[1].MCPTools {
		if schemas += tool.Tokens; tool.Server != "1loop_todo" || tool.Tokens <= 0 || tool.Loaded {
			t.Errorf("MCP tool %+v", tool)
		}
	}
	if !slices.ContainsFunc(counts[1].MCPTools, func(tool ContextTool) bool { return tool.Name == "mcp__1loop_todo__edit_file" }) {
		t.Errorf("MCP tools %+v", counts[1].MCPTools)
	}
	window := ModelContextWindow(cfg)
	want := []ContextCategory{
		{"messages", "Messages", 16, "used"}, // agy estimates 84 in all: twice the model's count
		{"system_tools", "System tools", 8, "used"},
		{"mcp_tools", "MCP tools", 2, "used"},
		{"system_prompt", "System prompt", 10, "used"},
		{"client_instructions", "1loop instructions", 5, "used"},
		{"workflows", "Workflows", 1, "used"},
		{"free_space", "Free space", window - 42, "free"},
		{"mcp_tools_deferred", "MCP tools (deferred)", schemas, "deferred"},
	}
	if got := counts[1]; got.Used != 42 || got.Window != window || got.Provider != "antigravity" || !slices.Equal(got.Categories, want) {
		t.Errorf("counted %+v\nwant %+v", got, want)
	}

	// The next call's total keeps the categories, in the window of the model
	// in use; another harness's count is not taken for this one's.
	next := counts[1].Counted(cfg, 50)
	if tokens := contextTokens(next); tokens["Messages"] != 24 || tokens["Free space"] != window-50 {
		t.Errorf("after the next call: %v", tokens)
	}
	smaller := counts[1]
	smaller.Window = 1000
	if moved := smaller.Counted(cfg, 42); moved.Window != window || contextTokens(moved)["Free space"] != window-42 {
		t.Errorf("another model's window: %+v", moved)
	}
	claude := ContextUsage{Used: 9, Window: 10, Provider: "claudecode", Categories: want}
	if tokens := contextTokens(claude.Counted(cfg, 42)); tokens["Conversation and tools"] != 42 {
		t.Errorf("Claude Code's count kept: %v", tokens)
	}
}

// Without a count it can read, a chat keeps its total alone.
func TestAntigravityContextUnreadable(t *testing.T) {
	home := t.TempDir()
	for _, folder := range []string{"XDG_CONFIG_HOME", "HOME", "AppData"} { // each system's own
		t.Setenv(folder, home)
	}
	cfg := Config{Provider: "antigravity", Model: "gemini-4-neon"}
	good := agyCall(agyGroup("Tools", 2, 8, "read_file"))
	saveAgyCalls(t, "none")
	saveAgyCalls(t, "cut", good[:len(good)-3])
	saveAgyCalls(t, "other", protoData(1, protoData(9, protoNumber(10, 3))))
	saveAgyCalls(t, "good", good)
	for _, session := range []string{"", "missing", "../conversations/good", "none", "cut", "other"} {
		if usage, err := agyContextUsage(context.Background(), cfg, session, 8, nil); err == nil {
			t.Errorf("session %q: %+v", session, usage)
		}
	}
	if usage, err := agyContextUsage(context.Background(), cfg, "good", 8, nil); err != nil || usage.Used != 8 {
		t.Errorf("good: %+v, %v", usage, err)
	}
	for i := range good { // cut anywhere, it never panics
		parseAgyContext(good[:i])
	}
}

// The tools are listed apart from the turn: a GitHub that does not answer
// holds neither the turn nor its Stop, and hides none of 1loop's own tools.
func TestAntigravityToolsListedApart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	answer := make(chan struct{})
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-answer
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer github.Close()
	address, _ := url.Parse(github.URL)
	transport := http.DefaultTransport.(*http.Transport)
	proxy := transport.Proxy
	transport.Proxy = http.ProxyURL(address)
	defer func() { transport.Proxy = proxy }()
	os.MkdirAll(filepath.Join(home, "1loop"), 0o700)
	os.WriteFile(filepath.Join(home, "1loop", "github-connector.json"), []byte(`{"clientId":"c","login":"u","token":"t","refreshToken":"r","expires":"2020-01-01T00:00:00Z","enabled":true}`), 0o600)

	started := time.Now()
	listing := listAgyTools(Config{Provider: "antigravity", Workspace: t.TempDir()})
	select {
	case <-listing.done:
		t.Error("GitHub was not asked")
	default:
	}
	if tools := listing.take(); len(tools) == 0 || time.Since(started) > 5*time.Second {
		t.Errorf("while GitHub does not answer: %d tools after %v", len(tools), time.Since(started))
	}
	close(answer)
	<-listing.done
	if tools := listing.take(); len(tools) == 0 {
		t.Error("no tools once GitHub answered")
	}
}
