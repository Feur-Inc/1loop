// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"1loop/internal/platform"
)

// openFileLink opens a local file link from chat in the file manager (set by the desktop).
var openFileLink = func(link string) {}

// resolveFileLink resolves a file:// URL or a workspace-relative / absolute
// file path from a Markdown link. It strips common line anchors (#L10, :10).
func resolveFileLink(workspace, address string) (string, bool) {
	address = strings.TrimSpace(address)
	if address == "" {
		return "", false
	}
	if strings.HasPrefix(strings.ToLower(address), "file:") {
		parsed, err := url.Parse(address)
		if err != nil {
			return "", false
		}
		p := parsed.Path
		if parsed.Host != "" && !strings.EqualFold(parsed.Host, "localhost") {
			return `\\` + parsed.Host + filepath.FromSlash(p), true
		}
		if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		if p == "" {
			return "", false
		}
		return filepath.Clean(filepath.FromSlash(p)), true
	}
	if strings.Contains(address, "://") {
		return "", false
	}
	// Reject non-file URI schemes such as javascript:, data:, mailto:, etc.
	if idx := strings.IndexByte(address, ':'); idx > 1 {
		prefix := address[:idx]
		if !strings.ContainsAny(prefix, `/\.`) {
			return "", false
		}
	}
	// Strip #L10-L20 fragment and trailing :line[:col].
	if hash := strings.IndexByte(address, '#'); hash >= 0 {
		address = address[:hash]
	}
	address = stripLineSuffix(address)
	if unescaped, err := url.PathUnescape(address); err == nil {
		address = unescaped
	}
	if address == "" {
		return "", false
	}
	if isAbsolutePath(address) {
		return filepath.Clean(filepath.FromSlash(address)), true
	}
	if workspace == "" {
		return "", false
	}
	return filepath.Clean(filepath.Join(workspace, filepath.FromSlash(address))), true
}

func stripLineSuffix(path string) string {
	for range 2 {
		colon := strings.LastIndexByte(path, ':')
		if colon <= 1 {
			break
		}
		tail := path[colon+1:]
		if tail == "" {
			break
		}
		digits := true
		for i := 0; i < len(tail); i++ {
			if tail[i] < '0' || tail[i] > '9' {
				digits = false
				break
			}
		}
		if !digits {
			break
		}
		path = path[:colon]
	}
	return path
}

func isAbsolutePath(p string) bool {
	if filepath.IsAbs(p) {
		return true
	}
	return len(p) >= 3 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}

func remoteFileTarget(workspace, address string) (string, bool) {
	address = strings.TrimSpace(address)
	if address == "" {
		return "", false
	}
	if strings.HasPrefix(strings.ToLower(address), "file:") {
		parsed, err := url.Parse(address)
		if err != nil {
			return "", false
		}
		address = parsed.Path
		if len(address) >= 3 && address[0] == '/' && address[2] == ':' {
			address = address[1:]
		}
	} else if strings.Contains(address, "://") {
		return "", false
	} else if idx := strings.IndexByte(address, ':'); idx > 1 {
		prefix := address[:idx]
		if !strings.ContainsAny(prefix, `/\.`) {
			return "", false
		}
	}
	if hash := strings.IndexByte(address, '#'); hash >= 0 {
		address = address[:hash]
	}
	address = stripLineSuffix(address)
	if unescaped, err := url.PathUnescape(address); err == nil {
		address = unescaped
	}
	address = strings.TrimSpace(filepath.ToSlash(address))
	if address == "" {
		return "", false
	}
	root := strings.TrimRight(filepath.ToSlash(strings.TrimSpace(workspace)), "/")
	if root != "" && strings.HasPrefix(address, root+"/") {
		address = strings.TrimPrefix(address, root+"/")
	}
	address = strings.TrimPrefix(address, "./")
	return address, address != ""
}

func (ui *desktopUI) openFileLink(address string) {
	if ui.server != nil {
		if target, ok := remoteFileTarget(ui.server.workspace(), address); ok {
			ui.server.openFileAt(target, 0, 0)
			return
		}
		platform.Devf("ui", "remote link not opened (unrecognized address): %s", address)
		return
	}
	if ui.cfg.MachineID != "" {
		if target, ok := remoteFileTarget(ui.cfg.Workspace, address); ok {
			ui.panel.openFileAt(target, 0, 0)
			return
		}
		platform.Devf("ui", "ssh link not opened (unrecognized address): %s", address)
		return
	}
	resolved, ok := resolveFileLink(ui.cfg.Workspace, address)
	if !ok {
		platform.Devf("ui", "link not opened (unrecognized address): %s", address)
		return
	}
	if _, err := os.Stat(resolved); err != nil {
		platform.Devf("ui", "file link not found: %s (%v)", resolved, err)
		return
	}
	platform.Devf("ui", "reveal file %s", resolved)
	if err := platform.RevealPath(resolved); err != nil {
		platform.Devf("ui", "could not reveal %s: %v", resolved, err)
	}
}
