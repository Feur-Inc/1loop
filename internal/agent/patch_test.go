// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestApplyHunksKeepsLineEndings(t *testing.T) {
	hunks := []patchHunk{{old: []string{"one", "two", "three"}, fresh: []string{"one", "TWO", "three"}}}
	for _, test := range []struct{ name, before, want string }{
		{"lf", "one\ntwo\nthree\n", "one\nTWO\nthree\n"},
		{"crlf", "zero\r\none\r\ntwo\r\nthree\r\nfour\r\n", "zero\r\none\r\nTWO\r\nthree\r\nfour\r\n"},
		{"crlf without a final newline", "one\r\ntwo\r\nthree", "one\r\nTWO\r\nthree\r\n"},
		{"one stray lf in a crlf file", "one\r\ntwo\nthree\r\n", "one\r\nTWO\r\nthree\r\n"},
	} {
		got, err := applyHunks("file.txt", test.before, hunks)
		if err != nil || got != test.want {
			t.Errorf("%s: got %q, %v; want %q", test.name, got, err, test.want)
		}
	}
}

func TestApplyPatchCRLF(t *testing.T) {
	workspace := t.TempDir()
	path := filepath.Join(workspace, "main.go")
	os.WriteFile(path, []byte("package main\r\n\r\nfunc main() {\r\n\tprintln(1)\r\n}\r\n"), 0644)
	patch := "*** Begin Patch\n*** Update File: main.go\n@@ func main() {\n-\tprintln(1)\n+\tprintln(2)\n }\n*** End Patch"
	args, _ := json.Marshal(map[string]string{"patch": patch})
	call := ToolCall{}
	call.Function.Name, call.Function.Arguments = "apply_patch", string(args)
	ctx := context.WithValue(context.Background(), approvalContextKey{}, approvalPolicy{yolo: true})
	_, diff, err := (&App{}).runTool(ctx, workspace, call, func() {}, func(string, any) {})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if want := "package main\r\n\r\nfunc main() {\r\n\tprintln(2)\r\n}\r\n"; string(data) != want {
		t.Fatalf("file = %q, want %q", data, want)
	}
	var changed []string
	for _, line := range strings.Split(diff, "\n") {
		if (strings.HasPrefix(line, "-") || strings.HasPrefix(line, "+")) && !strings.HasPrefix(line, "---") && !strings.HasPrefix(line, "+++") {
			changed = append(changed, line)
		}
	}
	if len(changed) != 2 {
		t.Fatalf("the diff changes %d lines, want 2:\n%s", len(changed), diff)
	}
}

func applyTestPatch(t *testing.T, workspace, patch string) (string, error) {
	t.Helper()
	args, _ := json.Marshal(map[string]string{"patch": patch})
	call := ToolCall{}
	call.Function.Name, call.Function.Arguments = "apply_patch", string(args)
	ctx := context.WithValue(context.Background(), approvalContextKey{}, approvalPolicy{yolo: true})
	out, _, err := (&App{}).runTool(ctx, workspace, call, func() {}, func(string, any) {})
	return out, err
}

// Two sections for one file are both written, wherever the second one is.
func TestApplyPatchSameFileTwice(t *testing.T) {
	for name, patch := range map[string]string{
		"further down": "*** Begin Patch\n*** Update File: a.txt\n@@\n-one\n+ONE\n*** Update File: ./a.txt\n@@\n-four\n+FOUR\n*** End Patch",
		"further up":   "*** Begin Patch\n*** Update File: a.txt\n@@\n-four\n+FOUR\n*** Update File: a.txt\n@@\n-one\n+ONE\n*** End Patch",
	} {
		workspace := t.TempDir()
		file := filepath.Join(workspace, "a.txt")
		os.WriteFile(file, []byte("one\ntwo\nthree\nfour\n"), 0644)
		if _, err := applyTestPatch(t, workspace, patch); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if data, _ := os.ReadFile(file); string(data) != "ONE\ntwo\nthree\nFOUR\n" {
			t.Errorf("%s: file = %q", name, data)
		}
	}
}

// What has no clear order is refused, and nothing is written.
func TestApplyPatchRefusesOneFileTwice(t *testing.T) {
	workspace := t.TempDir()
	file := filepath.Join(workspace, "a.txt")
	os.WriteFile(file, []byte("one\n"), 0644)
	os.WriteFile(filepath.Join(workspace, "b.txt"), []byte("one\n"), 0644)
	for _, patch := range []string{
		"*** Begin Patch\n*** Update File: a.txt\n@@\n-one\n+ONE\n*** Delete File: a.txt\n*** End Patch",
		"*** Begin Patch\n*** Update File: a.txt\n*** Move to: c.txt\n*** Update File: b.txt\n*** Move to: c.txt\n*** End Patch",
	} {
		if _, err := applyTestPatch(t, workspace, patch); err == nil || !strings.Contains(err.Error(), "twice") {
			t.Errorf("error = %v for\n%s", err, patch)
		}
	}
	if data, _ := os.ReadFile(file); string(data) != "one\n" {
		t.Errorf("file = %q", data)
	}
}

func TestApplyPatchEmptyFile(t *testing.T) {
	workspace := t.TempDir()
	file := filepath.Join(workspace, "empty.txt")
	os.WriteFile(file, nil, 0644)
	if _, err := applyTestPatch(t, workspace, "*** Begin Patch\n*** Update File: empty.txt\n@@\n+hello\n*** End Patch"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(file); string(data) != "hello\n" {
		t.Fatalf("file = %q", data)
	}
}

func TestApplyPatchMoveKeepsMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no executable bit")
	}
	workspace := t.TempDir()
	file := filepath.Join(workspace, "run.sh")
	os.WriteFile(file, []byte("one\n"), 0755)
	os.Chmod(file, 0755)
	if _, err := applyTestPatch(t, workspace, "*** Begin Patch\n*** Update File: run.sh\n*** Move to: bin/run.sh\n@@\n-one\n+two\n*** End Patch"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(workspace, "bin/run.sh"))
	if err != nil || info.Mode().Perm() != 0755 {
		t.Fatalf("mode = %v, %v", info, err)
	}
}
