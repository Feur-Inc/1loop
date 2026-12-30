// SPDX-License-Identifier: MPL-2.0

package remoteapi

// Projects on SSH machines (internal/sshmachine), as the desktop and a
// headless server both serve them to the phone: the folders a project is
// chosen from, and the files attached to a message.

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/sshmachine"
)

// MachineFolder is a folder of the machine within its projects folder, ~/
// resolved, made first when create.
func MachineFolder(ctx context.Context, machine *sshmachine.Machine, requested string, create bool) (string, string, error) {
	base, err := machine.ProjectsFolder(ctx)
	if err != nil {
		return "", "", err
	}
	folder := base
	if requested != "" {
		folder = path.Clean(machine.Path(requested))
		if !path.IsAbs(folder) {
			folder = path.Join(base, folder)
		}
	}
	if folder != base && !strings.HasPrefix(folder, strings.TrimSuffix(base, "/")+"/") {
		return "", "", fmt.Errorf("Choose a folder in %s", base)
	}
	if create {
		if _, err := machine.Lstat(ctx, folder); err == nil {
			return "", "", fmt.Errorf("%s already exists", path.Base(folder))
		}
		if err := machine.MkdirAll(ctx, folder); err != nil {
			return "", "", err
		}
	}
	info, err := machine.Lstat(ctx, folder)
	if err == nil && info.Mode()&fs.ModeSymlink != 0 {
		var real string
		if real, err = machine.RealPath(ctx, folder); err == nil {
			folder = real
			_, err = machine.Lstat(ctx, folder)
		}
		if err == nil && folder != base && !strings.HasPrefix(folder, strings.TrimSuffix(base, "/")+"/") {
			return "", "", fmt.Errorf("Choose a folder in %s", base)
		}
		if err == nil {
			info, err = machine.Lstat(ctx, folder)
		}
	}
	if err != nil {
		return "", "", err
	}
	if !info.IsDir() {
		return "", "", fmt.Errorf("Choose a folder")
	}
	return folder, base, nil
}

// MachineProjectFolders lists a machine's folders as GET /api/projects does
// the server's own.
func MachineProjectFolders(ctx context.Context, machine *sshmachine.Machine, requested string) (map[string]any, error) {
	folder, base, err := MachineFolder(ctx, machine, requested, false)
	if err != nil {
		return nil, err
	}
	entries, err := machine.ReadDir(ctx, folder)
	if err != nil {
		return nil, err
	}
	folders := []string{}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".") && entry.IsDir() {
			folders = append(folders, path.Join(folder, entry.Name()))
		}
	}
	sort.Strings(folders)
	parent := ""
	if folder != base {
		parent = path.Dir(folder)
	}
	return map[string]any{"path": folder, "parent": parent, "base": base, "separator": "/", "folders": folders}, nil
}

// MachineAttachedMessage checks a machine project's attachments as
// AttachedMessage does the server's own.
func MachineAttachedMessage(ctx context.Context, machine agent.Machine, workspace, text string, files []agent.FileAttachment) (agent.Message, error) {
	if len(files) > 20 {
		return agent.Message{Role: "user", Content: text}, fmt.Errorf("Attach at most 20 files per message")
	}
	validated := make([]agent.FileAttachment, 0, len(files))
	var images []core.ImagePart
	imageBytes := 0
	for _, file := range files {
		if path.Clean(file.Workspace) != path.Clean(workspace) {
			return agent.Message{}, fmt.Errorf("Attached files belong to another workspace")
		}
		name, err := agent.MachinePath(ctx, machine, workspace, file.Path)
		if err != nil {
			return agent.Message{}, err
		}
		info, err := machine.Lstat(ctx, name)
		if err != nil {
			return agent.Message{}, err
		}
		if !info.Mode().IsRegular() {
			return agent.Message{}, fmt.Errorf("Choose a regular file")
		}
		file.Path, file.Name = name, path.Base(strings.ReplaceAll(file.Name, `\`, "/"))
		if strings.ContainsAny(file.Name, "\r\n\x00") {
			return agent.Message{}, fmt.Errorf("Invalid filename")
		}
		validated = append(validated, file)
		// As on the server's own projects, a small picture is shown to the model.
		if info.Size() <= 8<<20 && imageBytes+int(info.Size()) <= 16<<20 {
			data, err := machine.ReadFile(ctx, name)
			if err != nil {
				return agent.Message{}, err
			}
			if part, ok := AttachmentImage(data); ok {
				imageBytes += len(data)
				images = append(images, part)
				validated[len(validated)-1].Image = true
			}
		}
	}
	return agent.PromptMessage(text, images, validated), nil
}

// UploadMachineAttachment puts a file the phone attached in the machine
// project's tmp folder.
func UploadMachineAttachment(w http.ResponseWriter, r *http.Request, machine agent.Machine, workspace string) {
	r.Body = http.MaxBytesReader(w, r.Body, AttachmentLimit)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	file, err := agent.CopyAttachmentTo(ctx, machine, workspace, r.URL.Query().Get("name"), r.Body)
	if err != nil {
		core.Fail(w, 400, err.Error())
		return
	}
	core.WriteJSON(w, 200, file)
}
