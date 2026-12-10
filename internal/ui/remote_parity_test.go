// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"
)

func TestRemoteFileTargetNormalizesPaths(t *testing.T) {
	cases := []struct {
		workspace string
		address   string
		want      string
		ok        bool
	}{
		{"/srv/project", "/srv/project/internal/app.go#L10-L20", "internal/app.go", true},
		{"/srv/project", "file:///srv/project/README.md#L5", "README.md", true},
		{"/srv/project", "./cmd/main.go:42:3", "cmd/main.go", true},
		{"/srv/project", "https://example.com/doc", "", false},
		{"/srv/project", "mailto:user@example.com", "", false},
	}
	for _, tc := range cases {
		got, ok := remoteFileTarget(tc.workspace, tc.address)
		if ok != tc.ok || got != tc.want {
			t.Errorf("remoteFileTarget(%q, %q) = (%q, %v), want (%q, %v)", tc.workspace, tc.address, got, ok, tc.want, tc.ok)
		}
	}
}
