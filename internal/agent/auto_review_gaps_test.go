// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// After a review that failed, the next one still reads what the user
// allowed and forbade before it.
func TestReviewAfterAFailureReadsTheChatAgain(t *testing.T) {
	requests, last := 0, ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages json.RawMessage }
		json.NewDecoder(r.Body).Decode(&body)
		last = string(body.Messages)
		if requests++; requests == 1 {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"message":"bad"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"{\\\"outcome\\\":\\\"allow\\\"}\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	cfg := Config{Provider: "compatible", BaseURL: server.URL, Model: "m", Workspace: t.TempDir(), Review: &ReviewSession{}}
	chat := []Message{{Role: "system", Content: "s"}, {Role: "user", Content: "NEVER push to production"}}
	app := &App{Approvals: map[string]chan ApprovalAnswer{}}
	if _, _, err := app.autoReview(context.Background(), cfg, chat, "Run command?", "x\n\n$ git push"); err == nil {
		t.Fatal("the first review should fail")
	}
	if _, _, err := app.autoReview(context.Background(), cfg, chat, "Run command?", "x\n\n$ git push"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(last, "NEVER push") {
		t.Fatal("the second review did not see the user's instructions")
	}
}

func TestObviouslySafe(t *testing.T) {
	for name, want := range map[string]bool{
		"src/main.go": true, "docs/git.md": true, ".gitignore": true, ".github/workflows/ci.yml": true,
		".git/config": false, "sub/.git/hooks/pre-commit": false, ".GIT/config": false,
		"AGENTS.md": false, "agents.md": false, "sub/CLAUDE.md": false, ".mcp.json": false, ".envrc": false,
		".claude/settings.json": false, ".vscode/tasks.json": false,
		"a.go, .git/config": false,
	} {
		if got := obviouslySafe("/ws", "Apply changes to "+name+"?", ""); got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}

// Moving a file out of .git is reviewed as a change to .git.
func TestMoveOutOfGitIsReviewed(t *testing.T) {
	workspace := t.TempDir()
	os.MkdirAll(filepath.Join(workspace, ".git"), 0755)
	os.WriteFile(filepath.Join(workspace, ".git/config"), []byte("[core]\n"), 0644)
	args, _ := json.Marshal(map[string]string{"patch": "*** Begin Patch\n*** Update File: .git/config\n*** Move to: x.txt\n*** End Patch"})
	call := ToolCall{}
	call.Function.Name, call.Function.Arguments = "apply_patch", string(args)
	safe := true
	ctx := context.WithValue(context.Background(), approvalContextKey{}, approvalPolicy{review: func(_ context.Context, _ emitter, title, preview string) (bool, string) {
		safe = obviouslySafe(workspace, title, preview)
		return true, ""
	}})
	if _, _, err := (&App{Approvals: map[string]chan ApprovalAnswer{}}).runTool(ctx, workspace, call, func() {}, func(string, any) {}); err != nil {
		t.Fatal(err)
	}
	if safe {
		t.Fatal("moved without a review")
	}
}

// A review that fails while its history starts over leaves the session as it
// was: the next one starts over too.
func TestReviewAfterAFailedRestartStartsOver(t *testing.T) {
	fail, last := true, ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages json.RawMessage }
		json.NewDecoder(r.Body).Decode(&body)
		last = string(body.Messages)
		if fail {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"message":"bad"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"{\\\"outcome\\\":\\\"allow\\\"}\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	chat := []Message{{Role: "system", Content: "s"}, {Role: "user", Content: "NEVER push to production"}, {Role: "user", Content: "go on"}}
	long := []Message{{Role: "system", Content: "rules"}, {Role: "user", Content: strings.Repeat("word ", 80000)}}
	session := &ReviewSession{messages: long}
	session.reviewed(chat[:2])
	cfg := Config{Provider: "compatible", BaseURL: server.URL, Model: "m", Workspace: t.TempDir(), Review: session}
	app := &App{Approvals: map[string]chan ApprovalAnswer{}}
	if _, _, err := app.autoReview(context.Background(), cfg, chat, "Run command?", "x\n\n$ git push"); err == nil {
		t.Fatal("the first review should fail")
	}
	if len(session.messages) != len(long) {
		t.Fatalf("the failed review left %d messages, want the %d there were", len(session.messages), len(long))
	}
	fail = false
	if _, _, err := app.autoReview(context.Background(), cfg, chat, "Run command?", "x\n\n$ git push"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(last, "NEVER push") {
		t.Fatal("the next review did not see the chat from its start")
	}
}

// What a tool obeys is reviewed when a command creates it too, whatever the
// folder, the case or the link it goes through.
func TestCreatingWhatAToolObeysIsReviewed(t *testing.T) {
	root := t.TempDir()
	for _, folder := range []string{"sub/.git/hooks", ".claude", "src"} {
		os.MkdirAll(filepath.Join(root, folder), 0755)
	}
	os.WriteFile(filepath.Join(root, "tmp"), nil, 0644)
	os.Symlink(".claude", filepath.Join(root, "link"))
	for command, want := range map[string]bool{
		"cp tmp src/b.go": true, "mkdir -p src/new && touch src/new/a.go": true, "mv tmp docs.md": true,
		"cp tmp .claude/settings.json": false, "mkdir -p .cursor": false, "cp tmp AGENTS.md": false, "cp tmp .envrc": false,
		"mv tmp sub/.git/hooks/pre-commit": false, "cp tmp .GIT/config": false, "cp tmp link/settings.json": false,
	} {
		if got := createsOnly(root, command); got != want {
			t.Errorf("%s: %v, want %v", command, got, want)
		}
	}
}
