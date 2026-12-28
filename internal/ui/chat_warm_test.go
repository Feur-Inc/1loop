// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"

	"1loop/internal/agent"
	"1loop/internal/palette"
)

// warmAnswers are answers with every kind of block and style.
var warmAnswers = []string{
	"# A title with `code`\n\nA paragraph with **bold**, *italic*, ~~struck~~ and `inline code`, long enough to wrap over " +
		"several lines at the width of a conversation, with a [link](https://example.com) and an issue, #12.\nIts second line.",
	"- first item, " + strings.Repeat("long enough to wrap ", 12) + "\n- second\n  - nested " + strings.Repeat("and wrapped ", 14) +
		"\n    - deeper\n\n  a paragraph in the item\n\n  ```sh\n  make test\n  ```\n",
	"98. a list\n99. that\n100. reaches a long number " + strings.Repeat("and wraps under it ", 12) + "\n\n- [x] done\n- [ ] " + strings.Repeat("to do ", 40),
	"```go\nfunc f() {\n\treturn 42 // " + strings.Repeat("a long line ", 20) + "\n}\n```\n\n    indented code\n",
	"> A quote " + strings.Repeat("that wraps ", 30) + "\n>\n> - with a list\n> - in it\n",
	"| Name | What it is |\n|---|---|\n| `alpha` | " + strings.Repeat("some words ", 20) + "|\n| beta | short |\n",
	"An address " + strings.Repeat("https-very-long-", 30) + " that is cut, an emoji 🚀 in a paragraph, 日本語, and ünïcödé.",
	"A price of $5, a formula $x^2$ and\n\n$$\\frac{1}{2}$$\n\n---\n\n<cite file=\"main.go\" lines=\"3\"/>\n\nend",
	"",
}

// readAll reads items ahead and waits for all of them.
func readAll(t *testing.T, items []agent.ChatItem, width float32) *chatWarm {
	t.Helper()
	warm := warmChat(items, width)
	if warm == nil {
		t.Skip("one core: nothing is read ahead")
	}
	for i := range items {
		if warm.texts[i].text == "" {
			continue
		}
		for end := time.Now().Add(20 * time.Second); warm.reads[i].Load() == nil; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("message %d was not read", i)
			}
		}
	}
	return warm
}

// What is read ahead gives the sizes the interface finds by itself, to the
// last bit, and is used: a paragraph is not laid out again to be measured.
func TestAnswerReadAheadMeasuresTheSame(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(loopTheme{theme.DefaultTheme()})
	var items []agent.ChatItem
	for _, text := range warmAnswers {
		items = append(items, agent.ChatItem{Kind: "assistant", Text: text})
	}
	for _, width := range []float32{712, 431.5} {
		warm := readAll(t, items, width)
		for i, item := range items {
			measure := func(view *markdownView) (fyne.Size, []*flowText) {
				view.box.Hide()
				size := measureRow(view.box, width)
				var texts []*flowText
				flowTexts(view.box, &texts)
				return size, texts
			}
			want, plain := measure(newMarkdownView(item.Text))
			got, read := measure(newReadMarkdownView(item.Text, warm.take(i)))
			if got != want || len(read) != len(plain) {
				t.Fatalf("answer %d at %v: %v with %d paragraphs, want %v with %d", i, width, got, len(read), want, len(plain))
			}
			for n, text := range read {
				if a, b := text, plain[n]; a.width != b.width || a.height != b.height || a.natural != b.natural {
					t.Errorf("answer %d, paragraph %d at %v: %v×%v (%v), want %v×%v (%v)", i, n, width, a.width, a.height, a.natural, b.width, b.height, b.natural)
				}
				if i < 5 && len(text.spans) > 0 {
					if _, ok := text.sizeAt(text.width); !ok {
						t.Errorf("answer %d, paragraph %d: laid out at %v, read ahead at %v", i, n, text.width, text.sizes)
					}
				}
			}
		}
	}
}

// A long chat opens with the same rows, in the same places, whether its
// texts were read ahead or not, and once its words are all known.
func TestLongChatOpensTheSameReadAhead(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	long := &conversation{ID: "varied", Title: "Varied"}
	for i := 0; len(long.Items) < 3*chatLoadThreshold; i++ {
		long.Items = append(long.Items,
			agent.ChatItem{Kind: "user", Text: fmt.Sprintf("Question %d %s\nand 🚀", i, strings.Repeat("with words ", i%40))},
			agent.ChatItem{Kind: "assistant", Text: "Looking."},
			agent.ChatItem{Kind: "tool", Tool: "shell", Args: `{"command":"make"}`, Text: "ok"},
			agent.ChatItem{Kind: "assistant", Text: warmAnswers[i%len(warmAnswers)] + fmt.Sprintf("\n\nEnd%d.", i)},
			agent.ChatItem{Kind: "error", Text: "It failed."})
	}
	ui.chats = append(ui.chats, long)
	open := func(ahead bool) []transcriptRow {
		ui.openLocalChat(ui.chats[0])
		ui.cachedChat = nil
		ui.openLocalChat(long)
		if ui.loadingChat == nil {
			t.Fatal("the chat was not loaded in slices")
		}
		ui.loadingChat.warm.stop()
		ui.loadingChat.warm = nil
		if ahead {
			ui.loadingChat.warm = readAll(t, long.Items, ui.transcriptWidth())
		}
		for ui.loadingChat != nil {
			ui.advanceChatLoad()
		}
		checkTranscript(t, ui, fmt.Sprintf("read ahead: %v", ahead))
		return ui.items.rows
	}
	want := open(false)
	for range 2 {
		got := open(true)
		if len(got) != len(want) {
			t.Fatalf("%d rows, want %d", len(got), len(want))
		}
		for i := range want {
			if got[i].size != want[i].size || got[i].width != want[i].width {
				t.Errorf("row %d: %v at %v, want %v at %v", i, got[i].size, got[i].width, want[i].size, want[i].width)
			}
		}
	}
}

// Only the last text of a turn has its Copy button, from the first
// measure on: a row whose button came later would be measured twice.
func TestEndsAnswerAsSyncCopies(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	chat := &conversation{ID: "turns", Items: []agent.ChatItem{
		{Kind: "assistant", Text: "a"}, {Kind: "user", Text: "b"}, {Kind: "assistant", Text: "c"}, {Kind: "tool", Tool: "shell"},
		{Kind: "assistant", Text: "d"}, {Kind: "tool", Tool: "shell"}, {Kind: "user", Text: "e"}, {Kind: "assistant", Text: "f"}, {Kind: "tool", Tool: "shell"},
	}}
	ui.chats = append(ui.chats, chat)
	ui.openLocalChat(chat)
	ui.syncCopies()
	for index, row := range ui.copyRows {
		if got := endsAnswer(chat, index); got != row.Visible() {
			t.Errorf("item %d: endsAnswer = %v, its button shown: %v", index, got, row.Visible())
		}
	}
}

// Leaving a chat while it loads stops what reads it ahead.
func TestReadAheadStopsWithTheLoad(t *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		t.Skip("one core: nothing is read ahead")
	}
	ui, long := perfWindow(t, 1000)
	ui.openLocalChat(&conversation{ID: "other", Items: perfItems(4)})
	ui.cachedChat = nil
	ui.openLocalChat(long)
	warm := ui.loadingChat.warm
	if warm == nil || warm.stopped.Load() {
		t.Fatal("the chat is not read ahead")
	}
	ui.openLocalChat(ui.chats[0])
	ui.openLocalChat(&conversation{ID: "third", Items: perfItems(4)})
	if !warm.stopped.Load() {
		t.Fatal("still reading a chat that was left")
	}
}

// swapFonts makes a theme whose two fonts are the default ones, exchanged.
func swapFonts(t *testing.T) (id string) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string][]byte{
		"text.ttf":  theme.DefaultTextMonospaceFont().Content(),
		"mono.ttf":  theme.DefaultTextFont().Content(),
		"swap.toml": []byte("name = \"Swap\"\nfont = \"text.ttf\"\nfont_mono = \"mono.ttf\"\n"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before := themesDir
	themesDir = dir
	loadThemeFiles()
	t.Cleanup(func() {
		loadThemeFonts(palette.ThemeFonts{})
		forgetMeasures()
		themesDir = before
		loadThemeFiles()
	})
	return "file:swap"
}

// The fonts change while a chat is read ahead: what was measured in those
// before is neither given to the rows still to come nor to the interface.
func TestFontsChangeWhileReadAhead(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	swap := swapFonts(t)
	text := strings.Repeat("iiiiiiiiii ", 50)
	long := &conversation{ID: "long", Title: "Long"}
	for range chatLoadThreshold + 50 {
		long.Items = append(long.Items, agent.ChatItem{Kind: "assistant", Text: text})
	}
	ui.chats = append(ui.chats, long)
	ui.openLocalChat(long)
	ui.loadingChat.warm.stop()
	ui.loadingChat.warm = readAll(t, long.Items, ui.transcriptWidth())
	late := &warmWords{fonts: measuresFonts.Load(), known: map[measureKey]measured{}} // a reader still at work
	word := measureKey{"iiiiiiiiii", 14, fyne.TextStyle{}}
	late.known[word], late.fresh = measured{1, 1, 1}, []measureKey{word}

	ui.setTheme(swap)
	late.share()
	if width, _, _ := measureText(word.text, word.size, word.style); width == 1 {
		t.Error("a size in the old font reached the interface")
	}
	for ui.loadingChat != nil {
		ui.advanceChatLoad()
	}
	fresh := newMarkdownView(text)
	fresh.box.Hide()
	if got, want := ui.items.rows[chatLoadThreshold].size.Height, measureRow(fresh.box, ui.items.width).Height; got != want {
		t.Errorf("a row loaded after the change is %v high, want %v", got, want)
	}
}

// The fonts change once the chat is open: its rows out of sight, measured
// again at another width then at the first one, are as high as new ones.
func TestFontsChangeAfterReadAhead(t *testing.T) {
	ui, _ := perfWindow(t, 4)
	swap := swapFonts(t)
	texts := []string{strings.Repeat("iiiiiiiiii ", 60), "```go\n" + strings.Repeat("iiiiiiiii", 10) + "\n```"}
	long := &conversation{ID: "long", Title: "Long"}
	for i := range chatLoadThreshold + 20 {
		text := "short"
		if i < len(texts) {
			text = texts[i]
		}
		long.Items = append(long.Items, agent.ChatItem{Kind: "assistant", Text: text})
	}
	ui.chats = append(ui.chats, long)
	ui.openLocalChat(long)
	ui.loadingChat.warm.stop()
	ui.loadingChat.warm = readAll(t, long.Items, ui.transcriptWidth())
	for ui.loadingChat != nil {
		ui.advanceChatLoad()
	}
	size := ui.window.Canvas().Size()
	ui.setTheme(swap)
	for _, width := range []float32{size.Width - 100, size.Width} {
		ui.window.Resize(fyne.NewSize(width, size.Height))
		for range chatLoadThreshold {
			ui.remeasure()
		}
		for i, text := range texts {
			fresh := newMarkdownView(text)
			fresh.box.Hide()
			if got, want := ui.items.rows[i].size.Height, measureRow(fresh.box, ui.items.width).Height; got != want {
				t.Errorf("window %v, row %d is %v high, want %v", width, i, got, want)
			}
		}
	}
}
