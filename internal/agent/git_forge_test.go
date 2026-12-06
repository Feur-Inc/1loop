// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"1loop/internal/gitforge"
)

func TestGitForgeAndGitHubHiddenWhenDisabledOrDisconnected(t *testing.T) {
	orig := gitforge.Default
	t.Cleanup(func() { gitforge.Default = orig })
	dir := t.TempDir()
	gitforge.Default = gitforge.NewManager(func() string { return dir })

	// Isolate config dir so GitHub connector is also disconnected.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	cfg := Config{Provider: "compatible", Model: "mock"}
	for _, g := range builtinToolGroups(cfg) {
		if g.name == "git_forge" || g.name == "github" {
			t.Fatalf("unexpected tool group %q when disabled/disconnected", g.name)
		}
	}
	for _, def := range claudeMCPDefinitions(cfg) {
		name, _ := def["function"].(map[string]any)["name"].(string)
		if isGitForgeTool(name) || isGitHubTool(name) {
			t.Fatalf("unexpected MCP tool %q when disabled/disconnected", name)
		}
	}

	// Add a fake Gitea server and enable both the server and global toggle.
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/user/repos" {
			w.Write([]byte(`[{"full_name":"me/demo","private":true,"default_branch":"main"}]`))
			return
		}
		http.NotFound(w, r)
	}))
	defer api.Close()

	if _, err := gitforge.Default.SaveServer(gitforge.ServerInput{
		Name:    "MyGitea",
		Kind:    gitforge.KindGitea,
		URL:     api.URL,
		Auth:    gitforge.AuthToken,
		Token:   "tok-xyz",
		Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := gitforge.Default.SetEnabled(true); err != nil {
		t.Fatal(err)
	}

	// Now exactly one git_forge tool must appear.
	found := 0
	for _, g := range builtinToolGroups(cfg) {
		if g.name == "git_forge" {
			found += len(g.tools())
		}
	}
	if found != 1 {
		t.Fatalf("expected 1 git_forge tool when enabled, got %d", found)
	}

	// Execute action="servers" and action="repos".
	app := &App{}
	ctx := context.Background()
	call := ToolCall{ID: "1"}
	call.Function.Name = gitForgeTool
	call.Function.Arguments = `{"action":"servers"}`
	out := app.executeTool(ctx, t.TempDir(), call, func(string, any) {})
	if out.Err != nil || !strings.Contains(out.Output, "MyGitea") || strings.Contains(out.Output, "tok-xyz") {
		t.Fatalf("servers call unexpected: out=%q err=%v", out.Output, out.Err)
	}

	call.Function.Arguments = `{"action":"repos","server":"MyGitea"}`
	out = app.executeTool(ctx, t.TempDir(), call, func(string, any) {})
	if out.Err != nil || !strings.Contains(out.Output, "me/demo") {
		t.Fatalf("repos call unexpected: out=%q err=%v", out.Output, out.Err)
	}
}

func TestResolveCloneDestAndApprovalPreviews(t *testing.T) {
	ws := t.TempDir()
	for _, bad := range []string{"../outside", "/tmp/outside", "a/../../outside", "."} {
		if _, err := resolveCloneDest(ws, "demo", bad); err == nil {
			t.Fatalf("expected resolveCloneDest(%q) to fail", bad)
		}
	}
	got, err := resolveCloneDest(ws, "me/demo", "sub/demo")
	if err != nil || !strings.HasPrefix(got, ws) {
		t.Fatalf("resolveCloneDest valid failed: (%q, %v)", got, err)
	}

	srv := gitforge.Server{Name: "Home", Kind: gitforge.KindGitea}
	if p := gitForgeApprovalPreview(srv, "issue_comment", "a/b", 42, "", "Hello comment", "", "", ""); !strings.Contains(p, "#42") || !strings.Contains(p, "Hello comment") {
		t.Fatalf("issue_comment preview missing number/body: %q", p)
	}
	if p := gitForgeApprovalPreview(srv, "pull_create", "a/b", 0, "Fix", "PR body", "feat", "main", ""); !strings.Contains(p, "feat -> main") || !strings.Contains(p, "PR body") {
		t.Fatalf("pull_create preview missing branches/body: %q", p)
	}
	if p := gitForgeApprovalPreview(srv, "clone", "a/b", 0, "", "", "", "", got); !strings.Contains(p, got) {
		t.Fatalf("clone preview missing destination: %q", p)
	}
}
