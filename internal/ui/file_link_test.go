// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"net/url"
	"path/filepath"
	"testing"
)

func TestResolveFileLink(t *testing.T) {
	ws := filepath.Join(string(filepath.Separator), "work", "proj")
	cases := []struct {
		name string
		addr string
		want string
		ok   bool
	}{
		{"relative file", "test.patch", filepath.Join(ws, "test.patch"), true},
		{"relative with hash anchor", "docs/guide.md#L10-L20", filepath.Join(ws, "docs", "guide.md"), true},
		{"relative with line suffix", "src/main.go:42:8", filepath.Join(ws, "src", "main.go"), true},
		{"file url unix", "file:///tmp/test.patch", filepath.FromSlash("/tmp/test.patch"), true},
		{"file url windows drive", "file:///C:/Users/demo/test.patch", filepath.FromSlash("C:/Users/demo/test.patch"), true},
		{"file url encoded spaces", "file:///tmp/my%20file.patch", filepath.FromSlash("/tmp/my file.patch"), true},
		{"reject javascript", "javascript:alert(1)", "", false},
		{"reject ftp", "ftp://example.com/a", "", false},
		{"reject empty", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := resolveFileLink(ws, tc.addr)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("resolveFileLink(%q, %q) = (%q, %v), want (%q, %v)", ws, tc.addr, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestOpenLinkRoutesFileAndWebLinks(t *testing.T) {
	origURL := openURL
	origFile := openFileLink
	t.Cleanup(func() {
		openURL = origURL
		openFileLink = origFile
	})

	var gotURL, gotFile string
	openURL = func(u *url.URL) error {
		gotURL = u.String()
		return nil
	}
	openFileLink = func(link string) {
		gotFile = link
	}

	openLink("https://example.com/docs")
	if gotURL != "https://example.com/docs" || gotFile != "" {
		t.Fatalf("web link routed wrong: url=%q file=%q", gotURL, gotFile)
	}

	gotURL, gotFile = "", ""
	openLink("test.patch")
	if gotFile != "test.patch" || gotURL != "" {
		t.Fatalf("file link routed wrong: url=%q file=%q", gotURL, gotFile)
	}

	gotURL, gotFile = "", ""
	openLink("file:///C:/Users/demo/test.patch")
	if gotFile != "file:///C:/Users/demo/test.patch" || gotURL != "" {
		t.Fatalf("file:// link routed wrong: url=%q file=%q", gotURL, gotFile)
	}
}
