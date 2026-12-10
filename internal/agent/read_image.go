// SPDX-License-Identifier: MPL-2.0

package agent

// read_file on a picture answers with the picture, as Claude Code's Read
// does: every model 1loop runs, and Claude Code and Antigravity through
// 1loop's MCP tools, can then look at the project's images, on this
// computer, an SSH machine or the phone. The file stays where read_file
// allows it: the workspace and the folders the user granted.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "golang.org/x/image/bmp" // a decoder: BMP is sent as PNG

	"1loop/internal/core"
)

// maxReadImage bounds the pictures read_file sends: bigger ones are scaled
// down anyway (compactToolImage), and a file this size is no screenshot.
const maxReadImage = 20 << 20

// readImage answers read_file when its path names a picture; handled is
// false for any other file, which read_file then reads as text.
func (backend *App) readImage(ctx context.Context, root string, call ToolCall, begin func()) (output string, images []core.ImagePart, handled bool, err error) {
	var args struct {
		Path string `json:"path"`
	}
	if json.Unmarshal([]byte(call.Function.Arguments), &args) != nil {
		return "", nil, false, nil
	}
	name := fileURIPath(args.Path)
	if !imageExtensions[strings.ToLower(filepath.Ext(name))] {
		return "", nil, false, nil
	}
	var data []byte
	switch machine := machineOf(ctx); {
	case machine != nil:
		target, perr := MachinePath(ctx, machine, root, name)
		if perr != nil {
			return "", nil, true, perr
		}
		info, serr := machine.Lstat(ctx, target)
		if serr != nil {
			return "", nil, true, serr
		}
		if info.Size() > maxReadImage {
			return "", nil, true, fmt.Errorf("The image is larger than 20 MiB")
		}
		begin()
		data, err = machine.ReadFile(ctx, target)
	default:
		target, perr := toolPath(ctx, root, name)
		if perr != nil {
			return "", nil, true, perr
		}
		begin()
		data, err = readLimited(target)
	}
	if err != nil {
		return "", nil, true, err
	}
	part, width, height, err := imagePart(data)
	if err != nil {
		return "", nil, true, err
	}
	return fmt.Sprintf("Image %s: %d×%d pixels, %d KB", args.Path, width, height, (len(data)+1023)/1024), []core.ImagePart{compactToolImage(part)}, true, nil
}

// readLimited reads a local picture, refused above maxReadImage.
func readLimited(name string) ([]byte, error) {
	info, err := os.Stat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("Expected a regular file")
	}
	if info.Size() > maxReadImage {
		return nil, fmt.Errorf("The image is larger than 20 MiB")
	}
	return os.ReadFile(name)
}

// imagePart is a picture as the models take it: PNG, JPEG and WebP as they
// are, GIF and BMP as PNG.
func imagePart(data []byte) (part core.ImagePart, width, height int, err error) {
	config, _, cerr := image.DecodeConfig(bytes.NewReader(data))
	if cerr != nil || !core.ImageDecodable(data) {
		return part, 0, 0, fmt.Errorf("The file is not a readable image")
	}
	mime := http.DetectContentType(data)
	switch mime {
	case "image/png", "image/jpeg", "image/webp":
	default:
		img, _, derr := image.Decode(bytes.NewReader(data))
		if derr != nil {
			return part, 0, 0, fmt.Errorf("The file is not a readable image")
		}
		var out bytes.Buffer
		if err := png.Encode(&out, img); err != nil {
			return part, 0, 0, err
		}
		data, mime = out.Bytes(), "image/png"
	}
	return core.ImagePart{Mime: mime, Data: base64.StdEncoding.EncodeToString(data)}, config.Width, config.Height, nil
}

// fileURIPath is the path of a file:// URI, as Antigravity names the
// pictures it set aside; any other path as it is.
func fileURIPath(name string) string {
	if !strings.HasPrefix(name, "file://") {
		return name
	}
	parsed, err := url.Parse(name)
	if err != nil {
		return name
	}
	name = parsed.Path
	if len(name) > 2 && name[0] == '/' && name[2] == ':' { // file:///C:/… on Windows
		name = name[1:]
	}
	return filepath.FromSlash(name)
}

// picturePathIn resolves a raw file path or file:// URI (relative to
// workspace when not absolute) and returns it if it has a known image
// extension, else "".
func picturePathIn(workspace, rawPath string) string {
	name := fileURIPath(strings.TrimSpace(rawPath))
	if name == "" {
		return ""
	}
	if !filepath.IsAbs(name) {
		if workspace == "" {
			return ""
		}
		name = filepath.Join(workspace, name)
	}
	if !imageExtensions[strings.ToLower(filepath.Ext(name))] {
		return ""
	}
	return filepath.Clean(name)
}

// agyPicturePath is the picture an Antigravity view_file/read_file call looks
// at, "" when it reads another file.
func agyPicturePath(input json.RawMessage) string {
	return agyPicturePathIn("", input)
}

// agyPicturePathIn is agyPicturePath with optional workspace resolution for
// relative paths.
func agyPicturePathIn(workspace string, input json.RawMessage) string {
	var in agyParameters
	if json.Unmarshal(input, &in) != nil {
		return ""
	}
	return picturePathIn(workspace, in.path())
}

// IsImagePlaceholderText reports whether text is Antigravity's binary-image
// placeholder ("Showing binary file of type image/png") rather than real text
// content to show beside the picture.
func IsImagePlaceholderText(text string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(text)), "showing binary file of type image/")
}

// acpContentImages extracts any inline ACP image content blocks from a
// tool_call_update content payload.
func acpContentImages(raw json.RawMessage) []core.ImagePart {
	if len(raw) == 0 {
		return nil
	}
	type block struct {
		Type     string `json:"type"`
		Data     string `json:"data"`
		MimeType string `json:"mimeType"`
		Content  *struct {
			Type     string `json:"type"`
			Data     string `json:"data"`
			MimeType string `json:"mimeType"`
		} `json:"content,omitempty"`
	}
	var parts []core.ImagePart
	add := func(kind, data string) {
		if kind != "image" || data == "" {
			return
		}
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(data))
		if err != nil || len(decoded) == 0 {
			return
		}
		part, _, _, err := imagePart(decoded)
		if err != nil {
			return
		}
		parts = append(parts, compactToolImage(part))
	}
	var single block
	if json.Unmarshal(raw, &single) == nil {
		if single.Type == "image" {
			add(single.Type, single.Data)
		} else if single.Content != nil {
			add(single.Content.Type, single.Content.Data)
		}
		if len(parts) > 0 {
			return parts
		}
	}
	var list []block
	if json.Unmarshal(raw, &list) == nil {
		for _, item := range list {
			if item.Type == "image" {
				add(item.Type, item.Data)
			} else if item.Content != nil {
				add(item.Content.Type, item.Content.Data)
			}
		}
	}
	return parts
}

// localPicture is a picture of this computer as the call's details show it,
// as Claude Code's Read shows the one it looked at; nil when it is no
// readable picture.
func localPicture(name string) []core.ImagePart {
	data, err := readLimited(name)
	if err != nil {
		return nil
	}
	part, _, _, err := imagePart(data)
	if err != nil {
		return nil
	}
	return []core.ImagePart{compactToolImage(part)}
}
