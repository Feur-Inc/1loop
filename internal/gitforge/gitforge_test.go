// SPDX-License-Identifier: MPL-2.0

package gitforge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagerAvailabilityAndRedaction(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(func() string { return dir })

	if m.Available() {
		t.Fatal("empty manager must not be available")
	}

	srv, err := m.SaveServer(ServerInput{
		Name:    "Local Gitea",
		Kind:    KindGitea,
		URL:     "http://127.0.0.1:3000",
		Auth:    AuthToken,
		Token:   "secret-token-123",
		Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !srv.HasToken {
		t.Fatal("expected HasToken=true")
	}
	// Still unavailable while global toggle is off.
	if m.Available() {
		t.Fatal("manager must stay unavailable when global Enabled=false")
	}

	if err := m.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	if !m.Available() {
		t.Fatal("manager should be available when enabled with an active server")
	}

	// Disabling the only server makes Available() false again.
	if err := m.SetServerEnabled(srv.ID, false); err != nil {
		t.Fatal(err)
	}
	if m.Available() {
		t.Fatal("manager must be unavailable when all servers are disabled")
	}

	// Status JSON must never leak the secret token.
	raw, _ := json.Marshal(m.Status())
	if strings.Contains(string(raw), "secret-token-123") {
		t.Fatalf("status leaked secret token: %s", raw)
	}
}

func TestGiteaAndGitLabClientOperations(t *testing.T) {
	var gotGiteaAuth, gotGitLabAuth string
	giteaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotGiteaAuth = r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/api/v1/user":
			w.Write([]byte(`{"login":"alice"}`))
		case "/api/v1/user/repos":
			w.Write([]byte(`[{"full_name":"alice/app","private":true,"default_branch":"main"}]`))
		case "/api/v1/repos/alice/app/issues":
			if r.Method == http.MethodPost {
				w.Write([]byte(`{"number":7,"title":"Bug","state":"open","html_url":"http://gitea/alice/app/issues/7"}`))
				return
			}
			w.Write([]byte(`[{"number":1,"title":"Init","state":"open","user":{"login":"alice"}}]`))
		case "/api/v1/repos/alice/app/pulls":
			w.Write([]byte(`[{"number":2,"title":"Fix","state":"open","head":{"ref":"fix"},"base":{"ref":"main"}}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer giteaSrv.Close()

	gitlabSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotGitLabAuth = r.Header.Get("PRIVATE-TOKEN")
		switch r.URL.Path {
		case "/api/v4/user":
			w.Write([]byte(`{"username":"bob"}`))
		case "/api/v4/projects":
			w.Write([]byte(`[{"path_with_namespace":"team/api","visibility":"private","default_branch":"main"}]`))
		case "/api/v4/projects/team%2Fapi/issues":
			w.Write([]byte(`[{"iid":4,"title":"Task","state":"opened","author":{"username":"bob"}}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer gitlabSrv.Close()

	ctx := context.Background()
	gitea := Server{Name: "Gitea", Kind: KindGitea, URL: giteaSrv.URL, Auth: AuthToken, Token: "gt-tok", Enabled: true}
	if detail, err := gitea.Test(ctx); err != nil || !strings.Contains(detail, "@alice") {
		t.Fatalf("gitea.Test = (%q, %v)", detail, err)
	}
	if gotGiteaAuth != "token gt-tok" {
		t.Fatalf("unexpected Gitea auth header: %q", gotGiteaAuth)
	}
	repos, err := gitea.ListRepos(ctx, "", 10)
	if err != nil || len(repos) != 1 || repos[0].FullName != "alice/app" {
		t.Fatalf("gitea.ListRepos = (%+v, %v)", repos, err)
	}
	created, err := gitea.CreateIssue(ctx, "alice/app", "Bug", "Details")
	if err != nil || created.Number != 7 {
		t.Fatalf("gitea.CreateIssue = (%+v, %v)", created, err)
	}
	pulls, err := gitea.ListPulls(ctx, "alice/app", "open", 10)
	if err != nil || len(pulls) != 1 || pulls[0].Number != 2 {
		t.Fatalf("gitea.ListPulls = (%+v, %v)", pulls, err)
	}

	gitlab := Server{Name: "GitLab", Kind: KindGitLab, URL: gitlabSrv.URL, Auth: AuthToken, Token: "gl-tok", Enabled: true}
	if detail, err := gitlab.Test(ctx); err != nil || !strings.Contains(detail, "@bob") {
		t.Fatalf("gitlab.Test = (%q, %v)", detail, err)
	}
	if gotGitLabAuth != "gl-tok" {
		t.Fatalf("unexpected GitLab auth header: %q", gotGitLabAuth)
	}
	glRepos, err := gitlab.ListRepos(ctx, "", 10)
	if err != nil || len(glRepos) != 1 || glRepos[0].FullName != "team/api" {
		t.Fatalf("gitlab.ListRepos = (%+v, %v)", glRepos, err)
	}
}

func TestLocalGitServerListAndClone(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	bare := filepath.Join(root, "demo.git")
	if out, err := exec.Command("git", "init", "--bare", bare).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v (%s)", err, out)
	}
	srv := Server{Name: "Local", Kind: KindGit, URL: root, Auth: AuthNone, Enabled: true}
	if detail, err := srv.Test(context.Background()); err != nil || !strings.Contains(detail, "Local") {
		t.Fatalf("local Test = (%q, %v)", detail, err)
	}
	repos, err := srv.ListRepos(context.Background(), "", 10)
	if err != nil || len(repos) != 1 || repos[0].FullName != "demo.git" {
		t.Fatalf("local ListRepos = (%+v, %v)", repos, err)
	}
	dest := filepath.Join(t.TempDir(), "cloned")
	if _, err := srv.Clone(context.Background(), "demo.git", dest); err != nil {
		t.Fatalf("local Clone failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, ".git")); err != nil {
		t.Fatalf("cloned repo missing .git: %v", err)
	}
}

func TestSecurityRejectsArbitraryHostAndTraversal(t *testing.T) {
	var attackerSawAuth bool
	attacker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			attackerSawAuth = true
		}
		http.Error(w, "nope", http.StatusForbidden)
	}))
	defer attacker.Close()

	srv := Server{
		Name:    "HomeGit",
		Kind:    KindGit,
		URL:     "https://git.home.example",
		Auth:    AuthToken,
		Token:   "SUPER-SECRET-TOKEN",
		Enabled: true,
	}

	// Must reject full URLs so the token can never be sent to an arbitrary host.
	if _, err := srv.ListBranches(context.Background(), attacker.URL+"/x.git"); err == nil {
		t.Fatal("expected ListBranches to reject full attacker URL")
	}
	if attackerSawAuth {
		t.Fatal("attacker server received Authorization header!")
	}
	if env := srv.gitConfigEnv(attacker.URL + "/x.git"); len(env) != 0 {
		t.Fatalf("gitConfigEnv must not attach credentials for different origin, got %v", env)
	}
	if env := srv.gitConfigEnv("https://git.home.example/me/repo.git"); !strings.Contains(strings.Join(env, "\n"), "GIT_CONFIG_KEY_0=http.extraHeader") {
		t.Fatalf("expected GIT_CONFIG env for same-origin target, got %v", env)
	}

	// Local server traversal & absolute paths must be rejected.
	local := Server{Name: "Local", Kind: KindGit, URL: t.TempDir(), Auth: AuthNone, Enabled: true}
	for _, bad := range []string{"../..", "/etc/passwd", "a/b", "..", "."} {
		if _, err := local.repoCloneTarget(bad); err == nil {
			t.Fatalf("expected local repoCloneTarget(%q) to fail", bad)
		}
	}

	// Gitea/GitHub repo names with traversal, query, or fragments must be rejected.
	for _, bad := range []string{"onlyone", "a/b/../c", "a/b?x=1", "a/b#frag", "../b", "a/..", "a/%2e%2e"} {
		if _, err := cleanOwnerRepo(bad); err == nil {
			t.Fatalf("expected cleanOwnerRepo(%q) to fail", bad)
		}
	}
	if got, err := cleanOwnerRepo("alice/my-repo"); err != nil || got != "alice/my-repo" {
		t.Fatalf("cleanOwnerRepo valid failed: (%q, %v)", got, err)
	}
}
