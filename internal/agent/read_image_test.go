// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// machineFiles is an SSH machine whose files are this computer's, read too.
type machineFiles struct{ localMachine }

func (machineFiles) ReadFile(_ context.Context, name string) ([]byte, error) {
	return os.ReadFile(name)
}

func writePicture(t *testing.T, name string, encode func(*os.File, image.Image) error) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 40, 20))
	img.Set(3, 3, color.RGBA{255, 0, 0, 255})
	file, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := encode(file, img); err != nil {
		t.Fatal(err)
	}
}

func readCall(path string) ToolCall {
	args, _ := json.Marshal(map[string]any{"path": path})
	call := ToolCall{ID: "r1"}
	call.Function.Name = "read_file"
	call.Function.Arguments = string(args)
	return call
}

// read_file on a picture answers with the picture, as Claude Code's Read
// does, on this computer and on an SSH machine; text stays text, and the
// workspace's limits hold.
func TestReadFileLooksAtImages(t *testing.T) {
	workspace, outside := t.TempDir(), t.TempDir()
	workspace, _ = filepath.EvalSymlinks(workspace)
	writePicture(t, filepath.Join(workspace, "shot.png"), func(f *os.File, img image.Image) error { return png.Encode(f, img) })
	writePicture(t, filepath.Join(workspace, "anim.gif"), func(f *os.File, img image.Image) error { return gif.Encode(f, img, nil) })
	writePicture(t, filepath.Join(outside, "secret.png"), func(f *os.File, img image.Image) error { return png.Encode(f, img) })
	os.WriteFile(filepath.Join(workspace, "notes.txt"), []byte("hello\n"), 0o644)
	os.WriteFile(filepath.Join(workspace, "fake.png"), []byte("not a picture"), 0o644)

	backend := &App{}
	for _, where := range []struct {
		name    string
		machine Machine
	}{{"this computer", nil}, {"an SSH machine", machineFiles{}}} {
		if where.machine != nil && runtime.GOOS == "windows" {
			continue // a machine's paths are POSIX ones: this computer's files cannot stand for them here
		}
		ctx := context.Background()
		if where.machine != nil {
			ctx = context.WithValue(ctx, machineContextKey{}, where.machine)
		}
		read := func(path string) (string, int, bool, error) {
			text, images, handled, err := backend.readImage(ctx, workspace, readCall(path), func() {})
			return text, len(images), handled, err
		}
		if text, images, handled, err := read("shot.png"); !handled || err != nil || images != 1 || !strings.Contains(text, "40×20") {
			t.Errorf("%s: a PNG of the project: %q, %d images, handled %v, %v", where.name, text, images, handled, err)
		}
		_, images, _, err := backend.readImage(ctx, workspace, readCall("anim.gif"), func() {})
		if err != nil || len(images) != 1 || images[0].Mime == "image/gif" {
			t.Errorf("%s: a GIF is sent as PNG or JPEG: %v %v", where.name, images, err)
		}
		if _, _, handled, _ := read("notes.txt"); handled {
			t.Errorf("%s: a text file was taken for a picture", where.name)
		}
		if _, images, handled, err := read("fake.png"); !handled || err == nil || images != 0 {
			t.Errorf("%s: a .png that is no picture: handled %v, %v", where.name, handled, err)
		}
		if _, images, _, err := read(filepath.Join(outside, "secret.png")); err == nil || images != 0 {
			t.Errorf("%s: a picture outside the project was read without the user's access", where.name)
		}
	}
}

// Antigravity looks at pictures with its own view_file, as Claude Code with
// Read: allowed without asking, and the picture shown in the call's details.
func TestAntigravityViewsPictures(t *testing.T) {
	for _, profile := range []string{agyProfileLocal, agyProfileRemote} {
		if !strings.Contains(agyProfileFiles[profile+".md"], "view_file") {
			t.Errorf("%s: view_file is not offered", profile)
		}
		for _, name := range []string{"view_file", "read_file"} { // read_file: how agy asks for a read outside the workspace
			if action, _, _ := acpPermissionDecision(Config{}, profile, name, json.RawMessage(`{"Path":"/x.png"}`)); action != acpPermAllow {
				t.Errorf("%s: %s is not allowed: %v", profile, name, action)
			}
		}
	}
	dir := t.TempDir()
	picture := filepath.Join(dir, "media_0.png")
	writePicture(t, picture, func(f *os.File, img image.Image) error { return png.Encode(f, img) })
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("hello"), 0o644)
	uri := "file://" + filepath.ToSlash(picture)
	if !strings.HasPrefix(filepath.ToSlash(picture), "/") { // C:/… on Windows
		uri = "file:///" + filepath.ToSlash(picture)
	}
	for _, path := range []string{picture, uri} {
		input, _ := json.Marshal(map[string]string{"Path": path})
		if got := agyPicturePath(input); got != picture {
			t.Errorf("the picture of %s: %q", path, got)
		}
	}
	if got := agyPicturePath(json.RawMessage(`{"Path":"` + filepath.ToSlash(filepath.Join(dir, "notes.txt")) + `"}`)); got != "" {
		t.Errorf("a text file was taken for a picture: %q", got)
	}
	if images := localPicture(picture); len(images) != 1 || images[0].Data == "" {
		t.Errorf("the picture is not shown: %v", images)
	}
	if images := localPicture(filepath.Join(dir, "notes.txt")); images != nil {
		t.Errorf("a text file was shown as a picture")
	}
	// Relative path inside workspace and alternate parameter names resolve cleanly.
	if got := agyPicturePathIn(dir, json.RawMessage(`{"file_path":"media_0.png"}`)); got != picture {
		t.Errorf("relative file_path = %q, want %q", got, picture)
	}
	// Inline ACP image blocks (both flat and wrapped) are extracted.
	rawPNG, err := os.ReadFile(picture)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString(rawPNG)
	wrapped, _ := json.Marshal([]map[string]any{
		{"type": "content", "content": map[string]any{"type": "text", "text": "Showing binary file of type image/png"}},
		{"type": "content", "content": map[string]any{"type": "image", "mimeType": "image/png", "data": b64}},
	})
	if imgs := acpContentImages(wrapped); len(imgs) != 1 || imgs[0].Data == "" {
		t.Errorf("acpContentImages(wrapped) = %d images, want 1", len(imgs))
	}
	if !IsImagePlaceholderText("Showing binary file of type image/png") {
		t.Error("expected IsImagePlaceholderText to match agy placeholder")
	}
	if IsImagePlaceholderText("line 1 of real file") {
		t.Error("IsImagePlaceholderText matched normal text")
	}
}
