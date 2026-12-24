// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/test"
)

// A draft too long for the prompt is attached, never laid out: a 440 KB one
// kept 1loop from opening (#238).
func TestOversizedDraftIsAttached(t *testing.T) {
	test.NewTempApp(t)
	huge := strings.Repeat(strings.Repeat("a", 1100)+"\n", 400)
	drafts := loadPromptDrafts(filepath.Join(t.TempDir(), "drafts.json"))
	drafts.set("new:/project", huge)
	drafts.set("chat", "short draft")

	entry := newChatEntry()
	entry.Resize(fyne.NewSize(600, 40))
	var attached []string
	entry.oversize = func(text string) { attached = append(attached, text) }
	entry.bindDrafts(drafts)

	start := time.Now()
	entry.switchDraft("new:/project")
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("restoring took %v", elapsed)
	}
	if entry.Text != "" || len(attached) != 1 || attached[0] != huge {
		t.Fatalf("prompt %d bytes, attached %d texts", len(entry.Text), len(attached))
	}
	if drafts.get("new:/project") != "" {
		t.Error("the draft was kept: it would be attached again at every start")
	}

	entry.switchDraft("chat")
	if entry.Text != "short draft" || len(attached) != 1 {
		t.Fatalf("a short draft: prompt %q, %d attached", entry.Text, len(attached))
	}

	// Typing past the limit (a key held down) attaches what was typed.
	entry.SetText(strings.Repeat("b", promptMaxLine+1))
	if entry.Text != "" || len(attached) != 2 || drafts.get("chat") != "" {
		t.Fatalf("typed past the limit: prompt %d bytes, %d attached", len(entry.Text), len(attached))
	}
}

func TestTextTooBig(t *testing.T) {
	for text, want := range map[string]bool{
		"":                                           false,
		strings.Repeat("a\n", promptMaxBytes/2):      false,
		strings.Repeat("a\n", promptMaxBytes):        true,
		strings.Repeat("a", promptMaxLine):           false,
		"x\n" + strings.Repeat("a", promptMaxLine+1): true,
	} {
		if got := textTooBig(text); got != want {
			t.Errorf("textTooBig(%d bytes) = %v", len(text), got)
		}
	}
}

// Ctrl+Shift+V puts the clipboard's text in the prompt whatever its size,
// and the draft comes back whole after a visit to another chat.
func TestPasteAsTextNeverAttaches(t *testing.T) {
	app := test.NewTempApp(t)
	entry := newChatEntry()
	entry.Resize(fyne.NewSize(600, 40))
	attached := 0
	entry.oversize = func(string) { attached++ }
	entry.bindDrafts(loadPromptDrafts(filepath.Join(t.TempDir(), "drafts.json")))
	entry.switchDraft("chat")

	long := strings.Repeat("a line of a long text\n", 2*promptMaxBytes/22)
	app.Clipboard().SetContent(long)
	start := time.Now()
	entry.TypedShortcut(&desktop.CustomShortcut{KeyName: fyne.KeyV, Modifier: fyne.KeyModifierControl | fyne.KeyModifierShift})
	t.Logf("%d bytes pasted in %v", len(long), time.Since(start))
	if entry.Text != long || attached != 0 {
		t.Fatalf("prompt %d bytes of %d, %d attached", len(entry.Text), len(long), attached)
	}
	entry.TypedRune('b')
	if entry.Text != long+"b" || attached != 0 {
		t.Fatalf("typing after it: prompt %d bytes, %d attached", len(entry.Text), attached)
	}
	entry.switchDraft("other")
	entry.switchDraft("chat")
	if entry.Text != long+"b" || attached != 0 {
		t.Fatalf("back in the chat: prompt %d bytes, %d attached", len(entry.Text), attached)
	}
	entry.TypedShortcut(&fyne.ShortcutPaste{Clipboard: app.Clipboard()})
	if entry.Text != long+"b" || attached != 1 {
		t.Fatalf("Ctrl+V: prompt %d bytes, %d attached", len(entry.Text), attached)
	}
}

// A pasted text's chip opens it in the side panel's Files tab.
func TestPastedTextOpensInThePanel(t *testing.T) {
	test.NewTempApp(t)
	ui := &desktopUI{desktopApp: &desktopApp{}}
	if _, clickable := ui.fileLabel(fileAttachment{Name: "notes.pdf"}, 180).(*fyne.Container); clickable {
		t.Error("another file is clickable")
	}
	if _, clickable := ui.fileLabel(fileAttachment{Name: pastedTextName}, 180).(*fyne.Container); !clickable {
		t.Error("a pasted text is not clickable")
	}
}

// Ctrl+Shift+V in the middle of a draft: a line made too long by it stays in
// the prompt too, and a draft it leaves short enough keeps the usual rule.
func TestPasteAsTextInsideADraft(t *testing.T) {
	app := test.NewTempApp(t)
	entry := newChatEntry()
	entry.Resize(fyne.NewSize(600, 40))
	attached := 0
	entry.oversize = func(string) { attached++ }
	entry.bindDrafts(loadPromptDrafts(filepath.Join(t.TempDir(), "drafts.json")))
	entry.switchDraft("chat")
	paste := &desktop.CustomShortcut{KeyName: fyne.KeyV, Modifier: fyne.KeyModifierControl | fyne.KeyModifierShift}

	first := strings.Repeat("a", 3000)
	entry.SetText(first + "\nshort")
	entry.CursorRow, entry.CursorColumn = 0, len(first)
	app.Clipboard().SetContent(strings.Repeat("b", 2000))
	entry.TypedShortcut(paste)
	if want := first + strings.Repeat("b", 2000) + "\nshort"; entry.Text != want || attached != 0 {
		t.Fatalf("prompt %d bytes of %d, %d attached", len(entry.Text), len(want), attached)
	}

	entry.switchDraft("other")
	app.Clipboard().SetContent("a few words")
	entry.TypedShortcut(paste)
	if entry.Text != "a few words" || entry.long["other"] {
		t.Fatalf("prompt %q, long %v", entry.Text, entry.long["other"])
	}
	app.Clipboard().SetContent(strings.Repeat("b", promptMaxLine))
	entry.TypedShortcut(&fyne.ShortcutPaste{Clipboard: app.Clipboard()})
	if attached != 1 {
		t.Errorf("Ctrl+V past the limit: %d attached", attached)
	}
}

// A file attached on a Windows server is named from its project on every
// client; elsewhere a name may have a backslash.
func TestAttachmentNamedFromItsWorkspace(t *testing.T) {
	for _, test := range []struct{ path, workspace, want string }{
		{"/srv/app/.1loop/pasted.txt", "/srv/app", ".1loop/pasted.txt"},
		{`C:\Users\me\app\.1loop\pasted.txt`, `C:\Users\me\app`, ".1loop/pasted.txt"},
		{`\\nas\app\.1loop\pasted.txt`, `\\nas\app\`, ".1loop/pasted.txt"},
		{"/elsewhere/pasted.txt", "/srv/app", "/elsewhere/pasted.txt"},
	} {
		if got := pathInWorkspace(fileAttachment{Path: test.path, Workspace: test.workspace}); got != test.want {
			t.Errorf("%s in %s: %q, want %q", test.path, test.workspace, got, test.want)
		}
	}
	if filepath.Separator == '/' {
		if got := pathInWorkspace(fileAttachment{Path: `/srv/app/a\b.txt`, Workspace: "/srv/app"}); got != `a\b.txt` {
			t.Errorf("a name with a backslash: %q", got)
		}
	}
}
