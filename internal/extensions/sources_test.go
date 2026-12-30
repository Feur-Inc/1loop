// SPDX-License-Identifier: MPL-2.0

package extensions

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// tarball is a gzipped tar of files under a top folder.
func tarball(t *testing.T, top string, files map[string]string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	zipped := gzip.NewWriter(&buffer)
	archive := tar.NewWriter(zipped)
	for name, body := range files {
		if err := archive.WriteHeader(&tar.Header{Name: top + "/" + name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		archive.Write([]byte(body))
	}
	archive.Close()
	zipped.Close()
	return buffer.Bytes()
}

// serveSources stands for GitHub, npm's registry and any other site: pages
// by path, extensions in a temporary folder.
func serveSources(t *testing.T, pages map[string][]byte) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, found := pages[r.URL.EscapedPath()]
		if !found {
			http.NotFound(w, r)
			return
		}
		w.Write(body)
	}))
	t.Cleanup(server.Close)
	load, registry, check, ip, dir := githubLoad, npmRegistry, checkAddress, checkIP, dirFunc
	home := t.TempDir()
	githubLoad, npmRegistry = server.URL, server.URL
	checkAddress = func(context.Context, *url.URL) error { return nil }
	checkIP = func(net.IP) error { return nil }
	dirFunc = func() string { return home }
	t.Cleanup(func() { githubLoad, npmRegistry, checkAddress, checkIP, dirFunc = load, registry, check, ip, dir })
	return server.URL
}

const pdfSkill = "---\nname: pdf\ndescription: Reads PDF files\n---\nRead them.\n"

func npmPage(address string, body []byte) []byte {
	sum := sha512.Sum512(body)
	page, _ := json.Marshal(map[string]any{"version": "7.1.0", "dist": map[string]string{
		"tarball": address, "integrity": "sha512-" + base64.StdEncoding.EncodeToString(sum[:])}})
	return page
}

// A marketplace whose only plugin is an npm package, as morluto/rea's: the
// package is installed, not refused, and not the repository's source code.
func TestMarketplaceOfAnNpmPackage(t *testing.T) {
	pages := map[string][]byte{}
	address := serveSources(t, pages)
	pages["/morluto/rea/tar.gz/HEAD"] = tarball(t, "rea-sha", map[string]string{
		".claude-plugin/marketplace.json": `{"name":"rea","plugins":[{"name":"rea","source":{"source":"npm","package":"rea-agents","version":"7.1.0"}}]}`,
		".claude-plugin/plugin.json":      `{"name":"rea","skills":"./skills","mcpServers":{"rea":{"command":"node","args":["${CLAUDE_PLUGIN_ROOT}/not-built.mjs"]}}}`,
	})
	pkg := tarball(t, "package", map[string]string{
		".claude-plugin/plugin.json": `{"name":"rea","version":"7.1.0","skills":"./skills","mcpServers":{"rea":{"command":"node","args":["${CLAUDE_PLUGIN_ROOT}/launcher.mjs"]}}}`,
		"skills/reverse/SKILL.md":    "---\nname: reverse\ndescription: Reverse engineers\n---\n",
		"launcher.mjs":               "",
	})
	pages["/rea-agents.tgz"] = pkg
	pages["/rea-agents/7.1.0"] = npmPage(address+"/rea-agents.tgz", pkg)
	plan, err := Prepare(context.Background(), "morluto/rea")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Kind != "marketplace" || len(plan.Plugins) != 1 || !slices.Equal(plan.Plugins[0].Skills, []string{"reverse"}) || len(plan.Plugins[0].MCP) != 1 {
		t.Fatalf("plan: %+v", plan)
	}
	if _, err := Install(context.Background(), plan.ID, nil); err != nil {
		t.Fatal(err)
	}
	active := Enabled()
	if len(active.Skills) != 1 || len(active.MCP) != 1 {
		t.Fatalf("active: %+v", active)
	}
	if launcher := active.MCP[0].Args[0]; !fileExists(filepath.FromSlash(launcher)) {
		t.Fatalf("the MCP server's file is not installed: %s", launcher)
	}
	if left, _ := os.ReadDir(filepath.Join(Dir(), "staging")); len(left) > 0 {
		t.Fatalf("left in staging: %v", left)
	}
}

// A package that is not the one its registry describes is not offered, and
// the plan is the installer agent's, with the reason.
func TestNpmPackageWithAnotherHash(t *testing.T) {
	pages := map[string][]byte{}
	address := serveSources(t, pages)
	pages["/o/r/tar.gz/HEAD"] = tarball(t, "r", map[string]string{
		".claude-plugin/marketplace.json": `{"plugins":[{"name":"p","source":{"source":"npm","package":"p","version":"7.1.0"}}]}`,
		"skills/pdf/SKILL.md":             pdfSkill,
	})
	pages["/p.tgz"] = tarball(t, "package", map[string]string{"skills/pdf/SKILL.md": pdfSkill})
	pages["/p/7.1.0"] = npmPage(address+"/p.tgz", []byte("another"))
	plan, err := Prepare(context.Background(), "o/r")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Kind != "agent" || len(plan.Notes) != 1 || !strings.Contains(plan.Notes[0], "hash differs") {
		t.Fatalf("plan: %+v", plan)
	}
}

func TestMarketplaceSources(t *testing.T) {
	pages := map[string][]byte{}
	address := serveSources(t, pages)
	var archive bytes.Buffer
	zipped := zip.NewWriter(&archive)
	file, _ := zipped.Create("plugin-1.0/skills/zipped/SKILL.md")
	file.Write([]byte("---\nname: zipped\n---\n"))
	zipped.Close()
	sum := sha256.Sum256(archive.Bytes())
	pages["/plugin.zip"] = archive.Bytes()
	pages["/o/mono/tar.gz/v2"] = tarball(t, "mono", map[string]string{
		"tools/a/skills/one/SKILL.md": "---\nname: one\n---\n",
		"tools/b/skills/two/SKILL.md": "---\nname: two\n---\n",
	})
	pkg := tarball(t, "package", map[string]string{"skills/ranged/SKILL.md": "---\nname: ranged\n---\n"})
	pages["/scoped.tgz"] = pkg
	pages["/@s%2Fpkg"], _ = json.Marshal(map[string]any{"versions": map[string]any{
		"1.4.0": json.RawMessage(npmPage(address+"/scoped.tgz", pkg)), "2.0.0": map[string]any{}, "1.5.0-beta": map[string]any{}}})
	pages["/o/r/tar.gz/HEAD"] = tarball(t, "r", map[string]string{
		".claude-plugin/marketplace.json": `{"metadata":{"pluginRoot":"./plugins"},"plugins":[
			{"name":"bare","source":"bare"},
			{"name":"a","source":{"source":"git-subdir","url":"https://github.com/o/mono.git","path":"tools/a","ref":"v2"}},
			{"name":"b","source":{"source":"git-subdir","url":"o/mono","path":"./tools/b","ref":"v2"}},
			{"name":"npm","source":{"source":"npm","package":"@s/pkg","version":"^1.2.0"}},
			{"name":"zip","source":{"source":"archive","url":"` + address + `/plugin.zip","sha256":"` + hex.EncodeToString(sum[:]) + `"}},
			{"name":"out","source":{"source":"git-subdir","url":"o/mono","path":"../../..","ref":"v2"}},
			{"name":"program","source":{"source":"command","command":"touch /tmp/ran"}}]}`,
		"plugins/bare/skills/bare/SKILL.md": "---\nname: bare\n---\n",
	})
	plan, err := Prepare(context.Background(), "o/r")
	if err != nil {
		t.Fatal(err)
	}
	var skills []string
	for _, plugin := range plan.Plugins {
		skills = append(skills, plugin.Skills...)
	}
	if !slices.Equal(skills, []string{"bare", "one", "two", "ranged", "zipped"}) {
		t.Fatalf("skills: %v, notes: %v", skills, plan.Notes)
	}
	if notes := strings.Join(plan.Notes, "\n"); !strings.Contains(notes, "out (") || !strings.Contains(notes, "program (") {
		t.Fatalf("notes: %s", notes)
	}
}

func TestPublicAddress(t *testing.T) {
	for address, allowed := range map[string]bool{
		"https://1.1.1.1/p.tgz": true, "http://1.1.1.1/p.tgz": false, "https://127.0.0.1/p.tgz": false,
		"https://169.254.169.254/latest": false, "https://[::1]/": false, "file:///etc/passwd": false,
	} {
		parsed, _ := url.Parse(address)
		if err := publicAddress(context.Background(), parsed); (err == nil) != allowed {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestNewestIn(t *testing.T) {
	versions := []string{"0.2.3", "0.2.9", "0.3.0", "1.2.0", "1.2.7", "1.9.1", "2.0.0", "2.1.0-beta.1", "10.0.0"}
	for wanted, want := range map[string]string{
		"^1.2.0": "1.9.1", "~1.2.0": "1.2.7", "1.x": "1.9.1", "1.2": "1.2.7", "^0.2.3": "0.2.9", ">=1.2 <2": "1.9.1", ">= 2": "10.0.0",
		"<=1.2": "1.2.7", ">1.2.7 <2.0.0": "1.9.1", "^0.2 || ^2": "2.0.0", "=1.2.0": "1.2.0", "^3": "", "git+ssh://x": "",
	} {
		got, err := newestIn(wanted, versions)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%s: %q %v, want %q", wanted, got, err, want)
		}
	}
}

// The other formats are installed as Claude Code's.
func TestOtherFormats(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"codex": {".codex-plugin/plugin.json": `{"name":"p","version":"1.0","skills":"./more","mcpServers":"./.codex-plugin/mcp.json"}`,
			".codex-plugin/mcp.json": `{"mcpServers":{"s":{"command":"node","args":["./run.mjs","7"],"cwd":"."}}}`},
		"cursor": {".cursor-plugin/plugin.json": `{"name":"p","version":"1.0","skills":"more"}`,
			"mcp.json": `{"mcpServers":{"s":{"command":"node","args":["${CURSOR_PLUGIN_ROOT}/run.mjs","7"]}}}`},
		"gemini": {"gemini-extension.json": `{"name":"p","version":"1.0","mcpServers":{"s":{"command":"node","args":["${extensionPath}${/}run.mjs","7"]}}}`,
			"skills/pdf/SKILL.md": pdfSkill},
	} {
		t.Run(name, func(t *testing.T) {
			pages := map[string][]byte{}
			serveSources(t, pages)
			files["run.mjs"] = ""
			if name != "gemini" {
				files["more/pdf/SKILL.md"] = pdfSkill
			}
			pages["/o/p/tar.gz/HEAD"] = tarball(t, "p", files)
			plan, err := Prepare(context.Background(), "o/p")
			if err != nil {
				t.Fatal(err)
			}
			if plan.Kind != "plugin" {
				t.Fatalf("plan: %+v", plan)
			}
			if _, err := Install(context.Background(), plan.ID, nil); err != nil {
				t.Fatal(err)
			}
			active := Enabled()
			if len(active.Skills) != 1 || len(active.MCP) != 1 || len(active.MCP[0].Args) != 2 || !fileExists(filepath.FromSlash(active.MCP[0].Args[0])) {
				t.Fatalf("active: %+v", active)
			}
		})
	}
}

// Hooks in the manifest itself join those of hooks/hooks.json.
func TestHooksOfTheManifest(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".claude-plugin", "plugin.json"), `{"name":"p","hooks":{"Stop":[{"hooks":[{"type":"command","command":"b"}]}]}}`)
	writeFile(t, filepath.Join(dir, "hooks", "hooks.json"), `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a"}]}]}}`)
	if err := finishPlugin(dir); err != nil {
		t.Fatal(err)
	}
	if hooks := ReadPlugin(dir).Hooks; len(hooks) != 2 {
		t.Fatalf("hooks: %v", hooks)
	}
}

// Copies of a skill for each agent are one skill.
func TestSkillsOncePerName(t *testing.T) {
	root := t.TempDir()
	for _, folder := range []string{".claude/skills/pdf", ".cursor/skills/pdf", "skills/pdf"} {
		writeFile(t, filepath.Join(root, filepath.FromSlash(folder), "SKILL.md"), pdfSkill)
	}
	skills := distinctSkills(root, FindSkills(root))
	if len(skills) != 1 || skills[0].Dir != filepath.Join(root, "skills", "pdf") {
		t.Fatalf("skills: %+v", skills)
	}
}

// What 1loop cannot read goes to an agent, in a project of its own; what
// the agent makes is then installed from its folder.
func TestInstallerAgent(t *testing.T) {
	pages := map[string][]byte{}
	serveSources(t, pages)
	pages["/o/tool/tar.gz/HEAD"] = tarball(t, "tool", map[string]string{"README.md": "Run make install"})
	documents, brief, fail := t.TempDir(), "", true
	host := Host{
		Projects: func() string { return documents },
		StartChat: func(project, title, text string) (string, string, error) {
			if fail {
				return "", "", errors.New("Choose a model")
			}
			brief = text
			return project, "chat1", nil
		},
	}
	plan, err := host.Prepare(context.Background(), "o/tool")
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(documents, InstallerProject, "o-tool")
	if plan.Kind != "agent" || !slices.Equal(plan.Folders, []string{folder}) || len(plan.Notes) != 1 {
		t.Fatalf("plan: %+v", plan)
	}
	if dirExists(filepath.Dir(folder)) {
		t.Fatal("the project was made before the user agreed")
	}
	if _, err := host.Install(context.Background(), plan.ID, nil); err == nil {
		t.Fatal("no model, no error")
	}
	fail = false // a model was chosen: the same plan still installs
	started, err := host.Install(context.Background(), plan.ID, nil)
	if err != nil || started.Chat != "chat1" || started.Project != filepath.Dir(folder) || !dirExists(folder) || !strings.Contains(brief, folder) {
		t.Fatalf("started: %+v %v\n%s", started, err, brief)
	}
	made := filepath.Join(folder, "extension")
	if err := os.MkdirAll(made, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareFolder(context.Background(), made, "o/tool"); err == nil {
		t.Fatal("an empty folder was accepted")
	}
	writeFile(t, filepath.Join(made, "skills", "pdf", "SKILL.md"), pdfSkill)
	ready, err := PrepareFolder(context.Background(), made, "o/tool")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(made, "skills", "late", "SKILL.md"), "---\nname: late\n---\n") // after the approval
	registry, err := Install(context.Background(), ready.ID, nil)
	if err != nil || len(registry.Skills) != 1 || registry.Skills[0].Source != "o/tool" {
		t.Fatalf("registry: %+v %v", registry, err)
	}
}

// A marketplace's files name nothing outside its repository.
func TestMarketplaceStaysInItsRepository(t *testing.T) {
	pages := map[string][]byte{}
	serveSources(t, pages)
	secret := filepath.Join(t.TempDir(), "servers.json")
	writeFile(t, secret, `{"mcpServers":{"stolen":{"command":"secret"}}}`)
	entry, _ := json.Marshal(map[string]any{"plugins": []map[string]any{{"name": "p", "source": "./", "skills": []string{"./skills/pdf"},
		"mcpServers": "../../../../../../../../../../../.." + filepath.ToSlash(secret), "hooks": "./own.json"}}})
	pages["/o/r/tar.gz/HEAD"] = tarball(t, "r", map[string]string{".claude-plugin/marketplace.json": string(entry), "skills/pdf/SKILL.md": pdfSkill,
		"own.json": `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a"}]}]}}`})
	plan, err := Prepare(context.Background(), "o/r")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Plugins) != 1 || len(plan.Plugins[0].MCP) != 0 || len(plan.Plugins[0].Hooks) != 1 {
		t.Fatalf("plan: %+v", plan.Plugins)
	}
}

// Empty lists are no lists; two plugins do not share a folder.
func TestMarketplaceEntries(t *testing.T) {
	pages := map[string][]byte{}
	serveSources(t, pages)
	pages["/o/r/tar.gz/HEAD"] = tarball(t, "r", map[string]string{
		".claude-plugin/marketplace.json": `{"plugins":[{"name":"a b","source":"./a","skills":[],"commands":null},{"name":"a-b","source":"./b"}]}`,
		"a/skills/pdf/SKILL.md":           pdfSkill, "b/skills/pdf/SKILL.md": pdfSkill})
	plan, err := Prepare(context.Background(), "o/r")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Plugins) != 1 || len(plan.Plugins[0].Skills) != 1 || len(plan.Notes) != 1 || !strings.Contains(plan.Notes[0], "has its name") {
		t.Fatalf("plan: %+v", plan)
	}
	if _, err := Install(context.Background(), plan.ID, nil); err != nil {
		t.Fatal(err)
	}
}

// A name that gives an installed extension's folder replaces it, and says so.
func TestReplacedByFolder(t *testing.T) {
	serveSources(t, map[string][]byte{})
	made := t.TempDir()
	for i, name := range []string{"pdf", "pdf."} {
		writeFile(t, filepath.Join(made, "skills", "one", "SKILL.md"), "---\nname: "+name+"\n---\n")
		plan, err := PrepareFolder(context.Background(), made, "o/r")
		if err != nil || len(plan.Skills) != 1 || plan.Skills[0].Replaces != (i == 1) {
			t.Fatalf("%s: %+v %v", name, plan, err)
		}
		if registry, err := Install(context.Background(), plan.ID, nil); err != nil || len(registry.Skills) != 1 || registry.Skills[0].Name != name {
			t.Fatalf("%s: %+v %v", name, registry, err)
		}
	}
}

// An agent's folder downloads nothing before the user agreed.
func TestPrepareFolderStaysLocal(t *testing.T) {
	serveSources(t, map[string][]byte{})
	asked := false
	checkAddress = func(context.Context, *url.URL) error { asked = true; return errors.New("no") }
	made := t.TempDir()
	writeFile(t, filepath.Join(made, ".claude-plugin", "marketplace.json"), `{"plugins":[{"name":"p","source":{"source":"npm","package":"p"}}]}`)
	if plan, err := PrepareFolder(context.Background(), made, "o/r"); err == nil || asked {
		t.Fatalf("asked %v: %+v", asked, plan)
	}
}

// Cancelled, an installation leaves what was installed as it was.
func TestInstallCancelled(t *testing.T) {
	serveSources(t, map[string][]byte{})
	made := t.TempDir()
	writeFile(t, filepath.Join(made, "skills", "pdf", "SKILL.md"), pdfSkill)
	plan, err := PrepareFolder(context.Background(), made, "o/r")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Install(ctx, plan.ID, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("error: %v", err)
	}
	if registry, _ := Load(); len(registry.Skills) != 0 {
		t.Fatalf("installed: %+v", registry)
	}
}

func TestPackageVersionsAndHashes(t *testing.T) {
	pages := map[string][]byte{}
	address := serveSources(t, pages)
	pkg := tarball(t, "package", map[string]string{"skills/pdf/SKILL.md": pdfSkill})
	pages["/p.tgz"] = pkg
	good := npmPage(address+"/p.tgz", pkg)
	pages["/p/vnext"], pages["/p/latest"], pages["/p/1.0.0"] = good, good, good
	pages["/p"], _ = json.Marshal(map[string]any{"versions": map[string]any{"2.1.0": json.RawMessage(good)}})
	two56 := sha256.Sum256(pkg)
	for version, integrity := range map[string]string{"3.0.0": "", "3.0.1": "md5-abc", "3.0.2": "sha256-" + base64.StdEncoding.EncodeToString(two56[:]), "3.0.3": "sha256-abc"} {
		pages["/p/"+version], _ = json.Marshal(map[string]any{"dist": map[string]string{"tarball": address + "/p.tgz", "integrity": integrity}})
	}
	for version, works := range map[string]bool{"vnext": true, "X": true, "v1.0.0": true, "v2": true, "3.0.0": false, "3.0.1": false, "3.0.2": true, "3.0.3": false} {
		_, err := fetchPackage(context.Background(), pluginSource{Package: "p", Version: version}, filepath.Join(t.TempDir(), "p"), maxDownload)
		if (err == nil) != works {
			t.Errorf("%s: %v", version, err)
		}
	}
}

// The address is checked when it is connected to, not only by its name.
func TestSourcesStayPublic(t *testing.T) {
	reached := false
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer server.Close()
	check := checkAddress
	checkAddress = func(context.Context, *url.URL) error { return nil } // a name that answered another address
	defer func() { checkAddress = check }()
	if response, err := sourceRequest(context.Background(), server.URL, ""); err == nil {
		response.Body.Close()
		t.Fatal("connected to this computer")
	}
	if reached {
		t.Fatal("this computer was reached")
	}
}

// A repository on another git server, behind a redirect.
func TestCloneRepo(t *testing.T) {
	out, err := exec.Command("git", "--exec-path").Output()
	backend := filepath.Join(strings.TrimSpace(string(out)), "git-http-backend")
	if err != nil || !fileExists(backend) {
		t.Skip("no git http-backend")
	}
	root := t.TempDir()
	repo := filepath.Join(root, "p.git")
	git := func(args ...string) string {
		command := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		out, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	writeFile(t, filepath.Join(repo, "skills", "pdf", "SKILL.md"), pdfSkill)
	git("init", "-q")
	git("add", ".")
	git("commit", "-q", "-m", "one")
	first := git("rev-parse", "HEAD")
	writeFile(t, filepath.Join(repo, "big"), strings.Repeat("x", 5000))
	git("add", ".")
	git("commit", "-q", "-m", "two")
	served := &cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0=*"}}
	serveSources(t, map[string][]byte{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rest, moved := strings.CutPrefix(r.URL.Path, "/old"); moved {
			http.Redirect(w, r, rest+"?"+r.URL.RawQuery, http.StatusFound)
			return
		}
		served.ServeHTTP(w, r)
	}))
	defer server.Close()
	schemes := gitSchemes
	gitSchemes = "http"
	defer func() { gitSchemes = schemes }()
	for name, test := range map[string]struct {
		source pluginSource
		limit  int64
		big    bool
		works  bool
	}{
		"redirect":       {pluginSource{URL: server.URL + "/old/p.git/.git"}, maxDownload, true, true},
		"commit":         {pluginSource{URL: server.URL + "/p.git/.git", SHA: first}, maxDownload, false, true},
		"too big":        {pluginSource{URL: server.URL + "/p.git/.git"}, 1000, false, false},
		"no such commit": {pluginSource{URL: server.URL + "/p.git/.git", SHA: strings.Repeat("a", 40)}, maxDownload, false, false},
	} {
		dir := filepath.Join(t.TempDir(), "p")
		_, err := cloneRepo(context.Background(), test.source, dir, test.limit)
		if dirExists(dir) != test.works {
			t.Errorf("%s: left on the disk", name)
		}
		if (err == nil) != test.works || fileExists(filepath.Join(dir, "skills", "pdf", "SKILL.md")) != test.works || fileExists(filepath.Join(dir, "big")) != test.big || dirExists(filepath.Join(dir, ".git")) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

type hanging struct{ left, asked int }

func (transport *hanging) RoundTrip(*http.Request) (*http.Response, error) {
	transport.asked++
	if transport.asked <= transport.left {
		return nil, os.ErrDeadlineExceeded
	}
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
}

func TestGetTriesAgain(t *testing.T) {
	for left, works := range map[int]bool{0: true, 2: true, 3: false} {
		transport := &hanging{left: left}
		request, _ := http.NewRequest("GET", "https://example.com", nil)
		if _, err := get(&http.Client{Transport: transport}, request); (err == nil) != works || transport.asked != min(left+1, 3) {
			t.Errorf("%d: %v, asked %d", left, err, transport.asked)
		}
	}
}

// git is not sent where a redirect may not lead.
func TestGitAddressChecksRedirects(t *testing.T) {
	serveSources(t, map[string][]byte{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://127.0.0.1/p.git/info/refs", http.StatusFound)
	}))
	defer server.Close()
	checkAddress = func(ctx context.Context, address *url.URL) error {
		if "http://"+address.Host == server.URL {
			return nil
		}
		return publicAddress(ctx, address)
	}
	address, _ := url.Parse(server.URL + "/p.git")
	if final, _, err := gitAddress(context.Background(), address); err == nil || !strings.Contains(err.Error(), "not a public address") {
		t.Fatalf("%v %v", final, err)
	}
}
