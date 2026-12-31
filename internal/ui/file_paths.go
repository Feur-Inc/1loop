// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"fyne.io/fyne/v2"

	"1loop/internal/agent"
	"1loop/internal/platform"
	"1loop/internal/remoteapi"
	"1loop/internal/sshmachine"
)

// The Files tab's paths. A file of the project is relative to it; one the
// model cites can be absolute, outside the project too (a temporary file).
// The project may be on another system than this one: a Linux server driven
// from Windows, or the reverse, so package filepath, which follows this
// computer's rules, cannot join them.

// windowsPath says p is absolute on Windows: C:\… or \\server\share.
func windowsPath(p string) bool {
	return strings.HasPrefix(p, `\\`) ||
		len(p) >= 3 && (p[0]|0x20 >= 'a' && p[0]|0x20 <= 'z') && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}

// absoluteOn says file has a full path on its own system.
func absoluteOn(file string) bool { return strings.HasPrefix(file, "/") || windowsPath(file) }

// fullPath is the whole path, from / or C:\, of a file of the project root,
// as root's own system writes it.
func fullPath(root, file string) string {
	full := file
	if !absoluteOn(file) {
		if root == "" {
			return file
		}
		full = strings.TrimRight(root, "/") + "/" + file
		if windowsPath(root) {
			full = strings.TrimRight(root, `/\`) + "/" + file
		}
	}
	if !windowsPath(full) {
		return path.Clean(full)
	}
	// The drive, or the server and its share, stays whatever ".." follows.
	full = strings.ReplaceAll(full, `\`, "/")
	volume, rest := full[:2], full[2:]
	if strings.HasPrefix(full, "//") {
		parts := strings.SplitN(strings.TrimLeft(full, "/"), "/", 3)
		volume, rest = "//"+strings.Join(parts[:min(2, len(parts))], "/"), ""
		if len(parts) == 3 {
			rest = parts[2]
		}
		if rest = path.Clean("/" + rest); rest == "/" {
			rest = ""
		}
	} else {
		rest = path.Clean("/" + rest)
	}
	return strings.ReplaceAll(volume+rest, "/", `\`)
}

// networkPath says file names another computer (\\server\share, //server) or
// a Windows device. Windows signs in to that server as soon as a program
// looks at the path, so one the model writes is refused before any look.
func networkPath(file string) bool {
	file = strings.ReplaceAll(file, `\`, "/")
	return strings.HasPrefix(file, "//") || strings.HasPrefix(file, "/??/")
}

var errNetworkPath = errors.New("This file is on another computer: open it from your system's file manager")

// fileName is the last element of file, as its own system splits it.
func fileName(file string) string {
	if windowsPath(file) {
		file = strings.ReplaceAll(file, `\`, "/")
	}
	return path.Base(file)
}

// projectFile is file relative to root when it is inside, as the project's
// file routes take it; another path is kept as it is.
func projectFile(root, file string) string {
	if root == "" || !absoluteOn(file) {
		return file
	}
	whole, inside := fullPath(root, file), strings.TrimRight(fullPath(root, "."), `/\`)
	if len(whole) > len(inside)+1 && (whole[len(inside)] == '/' || whole[len(inside)] == '\\') &&
		(whole[:len(inside)] == inside || windowsPath(root) && strings.EqualFold(whole[:len(inside)], inside)) {
		rest := whole[len(inside)+1:]
		if windowsPath(root) {
			rest = strings.ReplaceAll(rest, `\`, "/")
		}
		return rest
	}
	return file
}

// citedFile is a file the model cites or links to, as the Files tab of the
// project root takes it: relative to the project when it is inside, else its
// full path. "/src/main.go" may also mean the project's own src: it does
// when this computer has no such file.
func (ui *desktopUI) citedFile(root, file string) string {
	file = projectFile(root, file)
	if ui.cfg.MachineID == "" && strings.HasPrefix(file, "/") && !networkPath(file) {
		if _, err := os.Stat(file); err != nil {
			return strings.TrimPrefix(file, "/")
		}
	}
	return file
}

// localFile is where a file of the Files tab is on this computer. A file of
// the project stays inside it, links followed; one named by its full path is
// a file the model gave the user to see, wherever it is.
func localFile(root, file string) (string, error) {
	if networkPath(file) {
		return "", errNetworkPath
	}
	if filepath.IsAbs(file) {
		return filepath.Clean(file), nil
	}
	return agent.WorkspacePath(root, filepath.FromSlash(file))
}

// openLocal opens a file of this computer with its system's program for it.
// Windows takes the path: in a file: address made of one, the drive reads as
// a server's name and nothing opens.
func openLocal(file string) error {
	if runtime.GOOS == "windows" {
		return platform.OpenExternal(file)
	}
	return fyne.CurrentApp().OpenURL(&url.URL{Scheme: "file", Path: file})
}

// localPreview is remoteapi.ReadPreview for localFile's files.
func localPreview(root, file string) (remoteapi.FilePreview, error) {
	if networkPath(file) {
		return remoteapi.FilePreview{}, errNetworkPath
	}
	if !filepath.IsAbs(file) {
		return remoteapi.ReadPreview(root, file)
	}
	target, err := filepath.EvalSymlinks(file) // a link may lead to another folder
	if err != nil {
		target = file
	}
	preview, err := remoteapi.ReadPreview(filepath.Dir(target), filepath.Base(target))
	preview.Path = file
	return preview, err
}

// machineFile is localFile on an SSH machine.
func machineFile(ctx context.Context, machine *sshmachine.Machine, root, file string) (string, error) {
	if path.IsAbs(file) {
		if real, err := machine.RealPath(ctx, path.Clean(file)); err == nil {
			if _, err := machine.Lstat(ctx, real); err == nil {
				return real, nil
			}
		}
	}
	file = strings.TrimPrefix(path.Clean("/"+file), "/")
	if file == "" {
		return root, nil
	}
	return agent.MachinePath(ctx, machine, root, file)
}

// downloaded says how a Download ended.
func (ui *desktopUI) downloaded(text string, err error) {
	if err != nil {
		text = "The file was not saved: " + err.Error()
	}
	ui.notice("Download", text)
}
