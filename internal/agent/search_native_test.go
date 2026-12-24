// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// searchTree is a project with what a search must skip or find.
func searchTree(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		".git/info/exclude":    "private.txt\n",
		".gitignore":           "# comment\nbuild/\n*.log\n!keep.log\n/top.txt\ndocs/**/draft-?.md\n\\#odd\n[ab].tmp\ntrailing.txt  \n",
		"main.go":              "package main\n// needle one\n\n// needle two\n",
		"windows.txt":          "first\r\nneedle crlf\r\n",
		"private.txt":          "needle\n",
		"top.txt":              "needle\n",
		"trailing.txt":         "needle\n",
		"#odd":                 "needle\n",
		"a.tmp":                "needle\n",
		"c.tmp":                "needle\n",
		"out.log":              "needle\n",
		"keep.log":             "needle\n",
		"build/out.txt":        "needle\n",
		"sub/build/out.txt":    "needle\n",
		"sub/top.txt":          "needle\n",
		"sub/.gitignore":       "local.txt\n!special.log\n",
		"sub/local.txt":        "needle\n",
		"sub/special.log":      "needle\n",
		"sub/deep/local.txt":   "needle\n",
		"sub/deep/other.txt":   "needle\n",
		"docs/x/y/draft-1.md":  "needle\n",
		"docs/draft-2.md":      "needle\n",
		"docs/x/draft-10.md":   "needle\n",
		"rg/.ignore":           "skipped.txt\n",
		"rg/skipped.txt":       "needle\n",
		"rg/found.txt":         "needle\n",
		".hidden/file.txt":     "needle\n",
		".hidden.txt":          "needle\n",
		"binary.dat":           "needle\x00\n",
		"utf16.txt":            "\xff\xfen\x00e\x00e\x00d\x00l\x00e\x00\r\x00\n\x00",
		"many.txt":             strings.Repeat("needle\n", 150),
		"large.txt":            "needle\n" + strings.Repeat("x", 1<<20),
		"no-newline-at-end.md": "text\nneedle",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func sortedLines(text string) []string {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n")), "\n")
	sort.Strings(lines)
	return lines
}

func TestNativeSearch(t *testing.T) {
	root := searchTree(t)
	search := func(pattern, target string) (int, string) {
		t.Helper()
		var out, errs bytes.Buffer
		code, err := searchNatively(context.Background(), pattern, filepath.Join(root, target), &out, &errs)
		if err != nil {
			t.Fatal(err, errs.String())
		}
		return code, out.String()
	}
	code, text := search("needle", ".")
	found := map[string]int{}
	for _, line := range sortedLines(text) {
		name, _, _ := strings.Cut(strings.TrimPrefix(line, root+string(filepath.Separator)), ":")
		found[filepath.ToSlash(name)]++
	}
	want := map[string]int{"main.go": 2, "windows.txt": 1, "c.tmp": 1, "keep.log": 1, "sub/top.txt": 1, "sub/special.log": 1,
		"sub/deep/other.txt": 1, "docs/x/draft-10.md": 1, "rg/found.txt": 1, "utf16.txt": 1, "many.txt": 100, "no-newline-at-end.md": 1}
	for name, count := range want {
		if found[name] != count {
			t.Errorf("%s: %d matches, want %d", name, found[name], count)
		}
		delete(found, name)
	}
	if len(found) > 0 || code != 0 {
		t.Errorf("exit %d, should have skipped %v", code, found)
	}
	// One file: no path, even when it is ignored. A folder inside: the
	// rules of the folders above still count.
	if code, text := search(`needle\s\w+$`, "main.go"); code != 0 || text != "2:// needle one\n4:// needle two\n" {
		t.Errorf("one file: %d %q", code, text)
	}
	if code, text := search("needle", "top.txt"); code != 0 || text != "1:needle\n" {
		t.Errorf("an ignored file: %d %q", code, text)
	}
	if _, text := search("needle", "sub/deep"); len(sortedLines(text)) != 1 || !strings.Contains(text, "other.txt:1:needle") {
		t.Errorf("a folder: %q", text)
	}
	if code, text := search("absent", "."); code != 1 || text != "" {
		t.Errorf("no match: %d %q", code, text)
	}
	if code, err := searchNatively(context.Background(), "x", filepath.Join(root, "gone"), &bytes.Buffer{}, &bytes.Buffer{}); code != 2 || err == nil {
		t.Errorf("a missing file: %d %v", code, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if code, err := searchNatively(ctx, "needle", root, &bytes.Buffer{}, &bytes.Buffer{}); code != -1 || err == nil {
		t.Errorf("cancelled: %d %v", code, err)
	}
}

// With rg installed, both searches find the same lines.
func TestNativeSearchMatchesRipgrep(t *testing.T) {
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("ripgrep not installed")
	}
	root := searchTree(t)
	for _, target := range []string{".", "sub", "docs", "main.go"} {
		path := filepath.Join(root, target)
		var out bytes.Buffer
		if _, err := searchNatively(context.Background(), "needle", path, &out, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		rg, err := exec.Command("rg", "--no-config", "--line-number", "--no-heading", "--color", "never", "--max-count", "100", "--max-filesize", "1M", "-e", "needle", "--", path).Output()
		if err != nil {
			t.Fatal(err)
		}
		if got, want := sortedLines(out.String()), sortedLines(string(rg)); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s:\n%s\nrg:\n%s", target, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}
