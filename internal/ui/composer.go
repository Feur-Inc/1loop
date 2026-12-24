// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	xdraw "golang.org/x/image/draw"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/platform"
	"1loop/internal/remoteapi"
)

// ---------------------------------------------------------------------------
// chatEntry is the prompt: Enter sends (or queues while a task runs),
// Ctrl+Enter steers the running task, Shift+Enter starts a new line. It
// grows with its text, up to a few lines, like a web chat input.

type chatEntry struct {
	widget.Entry
	send     func()                    // Enter
	steer    func()                    // Ctrl+Enter
	escape   func()                    // Escape
	keys     func(*fyne.KeyEvent) bool // the command menu's keys, true when it took one
	onFocus  func(bool)
	shortcut func(fyne.Shortcut) bool
	paste    func() bool           // image-aware paste (Ctrl+V), true when it handled the key
	oversize func(string)          // takes a text too long for the prompt (textTooBig) as an attachment
	switched func(from, to string) // another conversation's draft is about to show
	rows     int
	measure  *widget.RichText
	resized  func()
	typing   func() // the text changed
	sent     func() // the text was sent: the editor goes back to its place
	fitting  bool
	// placeholders, longest first: the entry shows the first that fits on
	// its one line, so a narrow pane does not wrap and cut it (#285).
	placeholders []string
	// Drafts (prompt_drafts.go): the conversation whose draft is shown, its
	// undo history, and the last text seen.
	drafts                *promptDrafts
	histories             map[string]*promptHistory
	draftKey, previous    string
	draftBound, restoring bool
	// long are the drafts that Ctrl+Shift+V made longer than textTooBig
	// allows: they stay in the prompt.
	long map[string]bool
}

const promptMaxRows = 10

// A text past these sizes goes as an attached file rather than into the
// prompt: Fyne wraps each line again on every refresh, in time that grows
// with the square of the line's length, so a 440 KB draft kept 1loop from
// opening (#238).
const promptMaxBytes, promptMaxLine = 64 << 10, 4096

func textTooBig(text string) bool {
	if len(text) > promptMaxBytes {
		return true
	}
	for len(text) > promptMaxLine {
		line, rest, _ := strings.Cut(text, "\n")
		if len(line) > promptMaxLine {
			return true
		}
		text = rest
	}
	return false
}

func newChatEntry() *chatEntry {
	entry := &chatEntry{rows: 1, measure: widget.NewRichTextWithText("")}
	entry.measure.Wrapping = fyne.TextWrapWord
	entry.MultiLine = true
	entry.Wrapping = fyne.TextWrapWord
	entry.ExtendBaseWidget(entry)
	entry.SetMinRowsVisible(1)
	entry.OnChanged = func(text string) {
		entry.changed(text)
		entry.fit()
		if entry.typing != nil {
			entry.typing()
		}
	}
	return entry
}

// fit sizes the entry to its wrapped text so the composer grows as the
// prompt does, then scrolls past promptMaxRows.
func (entry *chatEntry) fit() {
	if entry.fitting || entry.Size().Width <= 0 {
		return
	}
	entry.fitting = true
	defer func() { entry.fitting = false }()
	th := entry.Theme()
	width := entry.Size().Width - 2*th.Size(theme.SizeNameInputBorder)
	segment := entry.measure.Segments[0].(*widget.TextSegment)
	segment.Text = entry.Text
	segment.Style.TextStyle = entry.TextStyle
	entry.measure.Refresh()
	entry.measure.Resize(fyne.NewSize(width, 1))
	entry.fitPlaceholder(width - 2*th.Size(theme.SizeNameInnerPadding))
	line := textSize("M", th.Size(theme.SizeNameText), entry.TextStyle).Height
	rows := max(1, min(promptMaxRows, int(math.Round(float64((entry.measure.MinSize().Height-2*th.Size(theme.SizeNameInnerPadding))/line)))))
	if rows != entry.rows {
		entry.rows = rows
		entry.SetMinRowsVisible(rows)
		if entry.resized != nil {
			entry.resized()
		}
	}
}

// fitPlaceholder shows the longest of the placeholders that fits in width,
// else the shortest.
func (entry *chatEntry) fitPlaceholder(width float32) {
	if len(entry.placeholders) == 0 {
		return
	}
	size := entry.Theme().Size(theme.SizeNameText)
	text := pickPlaceholder(entry.placeholders, width, func(s string) float32 { return textSize(s, size, entry.TextStyle).Width })
	if text != entry.PlaceHolder {
		entry.SetPlaceHolder(text)
	}
}

// pickPlaceholder is the first of texts, longest first, at most width wide
// as measure measures it, else the last.
func pickPlaceholder(texts []string, width float32, measure func(string) float32) string {
	for _, text := range texts {
		if measure(text) <= width {
			return text
		}
	}
	return texts[len(texts)-1]
}

func (entry *chatEntry) Resize(size fyne.Size) {
	entry.Entry.Resize(size)
	entry.fit()
}

// The composer card shows focus itself, so the entry's own outline is hidden.
// Its width cannot be themed to zero: Fyne sizes the text cursor with it.
func (entry *chatEntry) CreateRenderer() fyne.WidgetRenderer {
	return &borderlessRenderer{WidgetRenderer: entry.Entry.CreateRenderer()}
}

type borderlessRenderer struct{ fyne.WidgetRenderer }

func (renderer *borderlessRenderer) hide() {
	for _, object := range renderer.WidgetRenderer.Objects() {
		if rect, ok := object.(*canvas.Rectangle); ok && rect.StrokeWidth > 0 {
			rect.StrokeColor = color.Transparent
		}
	}
}

func (renderer *borderlessRenderer) Refresh() { renderer.WidgetRenderer.Refresh(); renderer.hide() }
func (renderer *borderlessRenderer) Layout(size fyne.Size) {
	renderer.WidgetRenderer.Layout(size)
	renderer.hide()
}

// App shortcuts must work while typing: Fyne hands every shortcut to the
// focused entry, which ignores the ones it does not know. Ctrl+Enter also
// arrives here, as a shortcut rather than a key.
func (entry *chatEntry) TypedShortcut(s fyne.Shortcut) {
	if c, ok := s.(*desktop.CustomShortcut); ok && c.Modifier == fyne.KeyModifierControl &&
		(c.KeyName == fyne.KeyReturn || c.KeyName == fyne.KeyEnter) {
		entry.steer()
		return
	}
	if entry.historyShortcut(s) {
		return
	}
	if c, ok := s.(*desktop.CustomShortcut); ok && c.KeyName == fyne.KeyV && c.Modifier == fyne.KeyModifierControl|fyne.KeyModifierShift {
		entry.pasteAsText(fyne.CurrentApp().Clipboard())
		return
	}
	if paste, ok := s.(*fyne.ShortcutPaste); ok {
		if entry.paste != nil && entry.paste() {
			return // an image was staged as an attachment
		}
		if entry.oversize != nil && paste.Clipboard != nil {
			if text := paste.Clipboard.Content(); textTooBig(text) || !entry.long[entry.draftKey] && textTooBig(entry.Text+text) {
				entry.oversize(text)
				return
			}
		}
	}
	if entry.shortcut != nil && entry.shortcut(s) {
		return
	}
	entry.Entry.TypedShortcut(s)
}

// pasteAsText is Ctrl+Shift+V: the clipboard's text goes in the prompt
// whatever its size, never in an attachment.
func (entry *chatEntry) pasteAsText(clipboard fyne.Clipboard) {
	text := clipboard.Content()
	if text == "" {
		return
	}
	if entry.long == nil {
		entry.long = map[string]bool{}
	}
	// The cursor may be anywhere in the text: only the result says whether
	// it is too big.
	was := entry.long[entry.draftKey]
	entry.long[entry.draftKey] = true
	entry.Entry.TypedShortcut(&fyne.ShortcutPaste{Clipboard: clipboard})
	if !was && !textTooBig(entry.Text) {
		delete(entry.long, entry.draftKey)
	}
}

func (entry *chatEntry) TypedKey(key *fyne.KeyEvent) {
	if entry.keys != nil && entry.keys(key) {
		return
	}
	if key.Name == fyne.KeyEscape && entry.escape != nil {
		entry.escape()
		return
	}
	if key.Name == fyne.KeyReturn || key.Name == fyne.KeyEnter {
		shift := false
		if driver, ok := fyne.CurrentApp().Driver().(desktop.Driver); ok {
			shift = driver.CurrentKeyModifiers()&fyne.KeyModifierShift != 0
		}
		if !shift {
			entry.send()
			return
		}
	}
	entry.Entry.TypedKey(key) // Shift+Enter: a new line
}

func (entry *chatEntry) FocusGained() {
	entry.Entry.FocusGained()
	if entry.onFocus != nil {
		entry.onFocus(true)
	}
}

func (entry *chatEntry) FocusLost() {
	entry.Entry.FocusLost()
	if entry.onFocus != nil {
		entry.onFocus(false)
	}
}

// composerControlsLayout puts the settings on the left and the run controls
// on the right of one line.
type composerControlsLayout struct{}

// composerActionsLayout lines up the run controls, Steer first. Where there
// is no room for all of them, the first go out of sight (Steer keeps its
// shortcut), so that none is drawn over the settings (#429).
type composerActionsLayout struct{}

const composerActionsGap = 4

// natural is the width of every control shown.
func (composerActionsLayout) natural(o []fyne.CanvasObject) float32 {
	width := float32(0)
	for _, object := range o {
		if object.Visible() {
			if width > 0 {
				width += composerActionsGap
			}
			width += object.MinSize().Width
		}
	}
	return width
}

func (spec composerActionsLayout) MinSize(o []fyne.CanvasObject) fyne.Size {
	height := float32(0)
	for _, object := range o {
		if object.Visible() {
			height = fyne.Max(height, object.MinSize().Height)
		}
	}
	return fyne.NewSize(spec.natural(o[1:]), height)
}

func (composerActionsLayout) Layout(o []fyne.CanvasObject, size fyne.Size) {
	x := size.Width
	room := true
	for i := len(o) - 1; i >= 0; i-- {
		if !o[i].Visible() {
			continue
		}
		min := o[i].MinSize()
		o[i].Resize(min)
		room = room && x-min.Width >= -0.5
		if !room {
			o[i].Move(fyne.NewPos(-10000, 0))
			continue
		}
		o[i].Move(fyne.NewPos(x-min.Width, (size.Height-min.Height)/2))
		x -= min.Width + composerActionsGap
	}
}

// MinSize keeps the controls on one line: the settings shrink first
// (composerSettingsLayout), so the send button always ends the line.
func (layoutSpec *composerControlsLayout) MinSize(o []fyne.CanvasObject) fyne.Size {
	right := o[1].MinSize()
	return fyne.NewSize(right.Width+8+80, fyne.Max(o[0].MinSize().Height, right.Height))
}

func (layoutSpec *composerControlsLayout) Layout(o []fyne.CanvasObject, size fyne.Size) {
	left, right := o[0].MinSize(), o[1].MinSize()
	// Every run control, when the settings keep room for their shortest.
	if actions, ok := o[1].(*fyne.Container); ok {
		if spec, ok := actions.Layout.(composerActionsLayout); ok {
			natural, least := spec.natural(actions.Objects), float32(0)
			if settings, ok := o[0].(*fyne.Container); ok && len(settings.Objects) > 0 {
				least = settings.Objects[0].MinSize().Width + composerSettingsGap + composerModelLeast
			}
			if size.Width-natural-8 >= least {
				right.Width = natural
			}
		}
	}
	width := fyne.Max(0, fyne.Min(left.Width, size.Width-right.Width-8))
	o[0].Resize(fyne.NewSize(width, left.Height))
	o[0].Move(fyne.NewPos(0, (size.Height-left.Height)/2))
	o[1].Resize(right)
	o[1].Move(fyne.NewPos(size.Width-right.Width, (size.Height-right.Height)/2))
}

// haloLayout sizes its last object to the whole area and lays a glow and a
// drop shadow out around it, past its edges.
type haloLayout struct {
	drop, glow *shadow
	radius     float32 // the card's, at roundness 1
}

func (layoutSpec *haloLayout) MinSize(o []fyne.CanvasObject) fyne.Size { return o[len(o)-1].MinSize() }

func (layoutSpec *haloLayout) Layout(o []fyne.CanvasObject, size fyne.Size) {
	layoutSpec.glow.layout(fyne.Position{}, size, rounded(layoutSpec.radius)) // even all around
	layoutSpec.drop.layout(fyne.NewPos(0, 3), size, rounded(layoutSpec.radius))
	o[len(o)-1].Move(fyne.Position{})
	o[len(o)-1].Resize(size)
}

// composerSettingsLayout lines up the approval mode and the model. Its
// minimum is their natural width, which decides whether
// the controls take two lines; given less, the model's name is cut short so
// that nothing leaves the card.
type composerSettingsLayout struct{ model *tapRow }

const composerSettingsGap = 4

// composerModelLeast is the narrowest the model's name is cut to.
const composerModelLeast = 56

func (layoutSpec composerSettingsLayout) natural() float32 {
	layoutSpec.model.truncate = false
	defer func() { layoutSpec.model.truncate = true }()
	return layoutSpec.model.MinSize().Width
}

func (layoutSpec composerSettingsLayout) MinSize(o []fyne.CanvasObject) fyne.Size {
	width := o[0].MinSize().Width + layoutSpec.natural() + composerSettingsGap
	return fyne.NewSize(width, fyne.Max(o[0].MinSize().Height, o[1].MinSize().Height))
}

func (layoutSpec composerSettingsLayout) Layout(o []fyne.CanvasObject, size fyne.Size) {
	approval := o[0].MinSize()
	// The model's name is cut short where there is no room for all of it.
	model := fyne.Min(layoutSpec.natural(), size.Width-approval.Width-composerSettingsGap)
	if model < composerModelLeast-1 { // not even its start: out of sight
		model = 0
		o[1].Move(fyne.NewPos(-10000, 0))
	}
	x := float32(0)
	for i, s := range []fyne.Size{approval, fyne.NewSize(model, o[1].MinSize().Height)} {
		if s.Width == 0 {
			continue
		}
		o[i].Resize(s)
		o[i].Move(fyne.NewPos(x, (size.Height-s.Height)/2))
		x += s.Width + composerSettingsGap
	}
}

// ---------------------------------------------------------------------------
// Image attachments: pasted from the clipboard or picked from files, shown
// as thumbnails above the prompt, and sent to the model as data URLs.

var imageMime = regexp.MustCompile(`image/[a-z0-9.+-]+`)

// errNoClipboardImage is a clipboard that holds no image (text, or
// nothing), as opposed to one that could not be read.
var errNoClipboardImage = errors.New("No image in the clipboard")

const (
	clipboardTimeout    = 5 * time.Second // for the application that copied the image to send it
	clipboardImageLimit = 64 << 20
)

// externalImageClipboardData reads an image with wl-paste (Wayland) or
// xclip (X11), where 1loop cannot read the clipboard itself.
func externalImageClipboardData() ([]byte, error) {
	// An application that copied and stopped answering would otherwise
	// keep the tool, and the window waiting on it, forever.
	ctx, cancel := context.WithTimeout(context.Background(), clipboardTimeout)
	defer cancel()
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		out, err := exec.CommandContext(ctx, "wl-paste", "--list-types").Output()
		if err != nil {
			return nil, clipboardToolError("wl-paste", err)
		}
		for _, raw := range strings.Split(string(out), "\n") {
			if mime := imageMime.FindString(strings.ToLower(raw)); mime != "" {
				// --no-newline keeps binary data intact.
				data, err := exec.CommandContext(ctx, "wl-paste", "--no-newline", "-t", mime).Output()
				if err != nil {
					return nil, clipboardToolError("wl-paste", err)
				}
				if len(bytes.TrimSpace(data)) == 0 {
					return nil, errNoClipboardImage
				}
				return data, nil
			}
		}
		return nil, errNoClipboardImage
	}
	out, err := exec.CommandContext(ctx, "xclip", "-selection", "clipboard", "-t", "TARGETS", "-o").Output()
	if err != nil {
		return nil, clipboardToolError("xclip", err)
	}
	if !strings.Contains(string(out), "image/png") {
		return nil, errNoClipboardImage
	}
	data, err := exec.CommandContext(ctx, "xclip", "-selection", "clipboard", "-t", "image/png", "-o").Output()
	if err != nil {
		return nil, clipboardToolError("xclip", err)
	}
	return data, nil
}

func clipboardToolError(tool string, err error) error {
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("1loop cannot read images from the clipboard here: install %s", tool)
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(bytes.TrimSpace(exit.Stderr)) > 0 {
		return fmt.Errorf("%s: %s", tool, strings.TrimSpace(string(exit.Stderr)))
	}
	return fmt.Errorf("%s: %v", tool, err)
}

// maxImagePixels bounds a picture before it is decoded: a small file can
// hold a huge image, and decoding it would allocate gigabytes.
const maxImagePixels = core.MaxImagePixels

func decodeImage(raw []byte) (*image.NRGBA, error) {
	if config, _, err := image.DecodeConfig(bytes.NewReader(raw)); err == nil && config.Width*config.Height > maxImagePixels {
		return nil, fmt.Errorf("This image is too large (%d × %d pixels)", config.Width, config.Height)
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("Unsupported image format")
	}
	b := src.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), src, b.Min, draw.Src)
	return out, nil
}

// pasteFromClipboard stages an image from the system clipboard as an
// attachment. It reports true when it handled the key; a clipboard without
// an image is left to the entry's own paste so Ctrl+V pastes text normally.
func (ui *desktopUI) pasteFromClipboard() bool {
	raw, err := imageClipboardData()
	if err != nil {
		if !errors.Is(err, errNoClipboardImage) {
			platform.Devf("clipboard", "no image pasted: %v", err)
		}
		return false
	}
	ui.attachClipboardImage(raw)
	return true
}

// pasteImage attaches the image in the clipboard. It says why when there
// is none, telling an empty clipboard from one that could not be read.
func (ui *desktopUI) pasteImage() error {
	raw, err := imageClipboardData()
	if err != nil {
		return err
	}
	ui.attachClipboardImage(raw)
	return nil
}

func (ui *desktopUI) attachClipboardImage(raw []byte) {
	// Decoding a large image takes a while: beside the interface, with the
	// message held until the image is attached, as for files.
	ui.filesAttaching++
	go func() {
		img, err := decodeImage(raw)
		fyne.Do(func() {
			ui.filesAttaching--
			if err != nil {
				ui.notice("Paste", err.Error())
				return
			}
			ui.attachImage(img)
		})
	}()
}

// pickImages attaches pictures chosen in the desktop's file chooser.
func (ui *desktopUI) pickImages() {
	if ui.server != nil {
		ui.server.pickAttachments(true)
		return
	}
	ui.pick(pickRequest{title: "Attach images", start: ui.pickStart(), multiple: true, filterName: "Images",
		extensions: []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp"}}, func(paths []string) {
		for _, path := range paths {
			file, err := os.Open(path)
			if err != nil {
				ui.notice("Image", err.Error())
				continue
			}
			raw, err := io.ReadAll(io.LimitReader(file, 25<<20))
			file.Close()
			if err != nil {
				ui.notice("Image", err.Error())
				continue
			}
			img, err := decodeImage(raw)
			if err != nil {
				ui.notice("Image", path+": "+err.Error())
				continue
			}
			ui.attachImage(img)
		}
	})
}

// thumbnail is img at most side pixels long: a chat's pictures show small,
// and kept at full size each held up to 9 MB for as long as the chat was open.
func thumbnail(img image.Image, side int) image.Image {
	bounds := img.Bounds()
	longest := max(bounds.Dx(), bounds.Dy())
	if longest <= side {
		return img
	}
	small := image.NewNRGBA(image.Rect(0, 0, max(1, bounds.Dx()*side/longest), max(1, bounds.Dy()*side/longest)))
	xdraw.ApproxBiLinear.Scale(small, small.Bounds(), img, bounds, xdraw.Src, nil)
	return small
}

// attachImage keeps a picture, as PNG, until the next message.
func (ui *desktopUI) attachImage(img *image.NRGBA) {
	bounds := img.Bounds()
	// Big pictures cost tokens: cap the longest side at 1536 px.
	if side := fyne.Max(float32(bounds.Dx()), float32(bounds.Dy())); side > 1536 {
		scale := 1536.0 / side
		w, h := int(float32(bounds.Dx())*scale+0.5), int(float32(bounds.Dy())*scale+0.5)
		smaller := image.NewNRGBA(image.Rect(0, 0, w, h))
		xdraw.CatmullRom.Scale(smaller, smaller.Bounds(), img, bounds, xdraw.Src, nil)
		img = smaller
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		ui.notice("Image", err.Error())
		return
	}
	if ui.server != nil { // a server chat sends its pictures as files
		ui.server.attachBytes("pasted-image.png", buf.Bytes())
		return
	}
	ui.attachments = append(ui.attachments, core.ImagePart{Mime: "image/png", Data: base64.StdEncoding.EncodeToString(buf.Bytes())})
	ui.renderAttachments()
}

func (ui *desktopUI) renderAttachments() {
	ui.attachRow.RemoveAll()
	files := &ui.fileAttachments
	if ui.server != nil { // a server chat's, uploaded there
		files = &ui.server.fileAttachments
	}
	for i, file := range *files {
		i := i
		removeFile := func() {
			*files = append((*files)[:i], (*files)[i+1:]...)
			ui.renderAttachments()
		}
		if ui.server != nil {
			if img := ui.server.thumbnails[file.Path]; img != nil { // a picture uploaded from here (#543)
				bounds := img.Bounds()
				size := fitPictureBox(bounds.Dx(), bounds.Dy(), composerPictureWidth, composerPictureHeight)
				ui.attachRow.Add(newPictureTile(img, size, func() { ui.openImage(file.Name, img) }, removeFile))
				continue
			}
		}
		remove := newRow("", iconClose, styleWindow, removeFile)
		label := ui.fileLabel(file, 180)
		ui.attachRow.Add(surface(container.NewHBox(label, remove), colCode, colBorderSoft, 8, 6))
	}
	for i, part := range ui.attachments {
		i := i
		raw, err := base64.StdEncoding.DecodeString(part.Data)
		if err != nil {
			continue
		}
		img, _, err := image.Decode(bytes.NewReader(raw))
		if err != nil {
			continue
		}
		// Its own shape, 64 high: the full picture opens in the viewer.
		bounds := img.Bounds()
		size := fitPictureBox(bounds.Dx(), bounds.Dy(), composerPictureWidth, composerPictureHeight)
		ui.attachRow.Add(newPictureTile(thumbnail(img, 2*composerPictureWidth), size, func() { ui.openImage("Image", img) }, func() {
			ui.attachments = append(ui.attachments[:i], ui.attachments[i+1:]...)
			ui.renderAttachments()
		}))
	}
	if len(ui.attachRow.Objects) == 0 {
		ui.attachTray.Hide()
	} else {
		ui.attachTray.Show()
	}
}

// parkedAttachments are the pictures and files staged in a draft that is
// not shown: like its text, they wait for its conversation to come back.
type parkedAttachments struct {
	images []core.ImagePart
	files  []fileAttachment
	server []agent.FileAttachment // a server chat's, already uploaded there (#544)
}

// switchAttachments sets aside the attachments of the draft being left and
// brings back those of the draft about to show, so that a picture pasted in
// one chat is never sent from another (#409). A server chat's uploaded files
// are parked the same way.
func (ui *desktopUI) switchAttachments(from, to string) {
	if from == to {
		return
	}
	if ui.parked == nil {
		ui.parked = map[string]parkedAttachments{}
	}
	var server []agent.FileAttachment
	if ui.server != nil {
		server = ui.server.fileAttachments
	}
	if len(ui.attachments)+len(ui.fileAttachments)+len(server) > 0 {
		ui.parked[from] = parkedAttachments{ui.attachments, ui.fileAttachments, server}
	} else {
		delete(ui.parked, from)
	}
	back := ui.parked[to]
	delete(ui.parked, to)
	ui.attachments, ui.fileAttachments = back.images, back.files
	if ui.server != nil {
		ui.server.fileAttachments = back.server
	}
	ui.renderAttachments()
}

// parkServerFiles gives files uploaded for a draft not on screen (an upload
// that ended, or a send that failed, after the user moved on) to that
// draft, where they show when it comes back.
func (ui *desktopUI) parkServerFiles(key string, files []agent.FileAttachment) {
	if len(files) == 0 {
		return
	}
	if ui.parked == nil {
		ui.parked = map[string]parkedAttachments{}
	}
	parked := ui.parked[key]
	parked.server = append(parked.server, files...)
	ui.parked[key] = parked
}

// takeAttachments hands the staged pictures to a message and clears them.
func (ui *desktopUI) takeAttachments() []core.ImagePart {
	images := ui.attachments
	ui.attachments = nil
	if len(images) > 0 {
		ui.renderAttachments()
	}
	return images
}

// ---------------------------------------------------------------------------
// While a task runs, a message sent with Enter or Send is queued: it waits
// in a tray above the composer, where it can be reordered, edited in the
// prompt, sent at once or dropped, and becomes the next turn once the task
// is over (#433). One sent with Ctrl+Enter or Steer steers the task: it
// shows at once at the conversation's end, greyed, and joins the running
// task at the next gap between two model calls (after the current tool
// calls), where it takes its place in the conversation.

func (ui *desktopUI) takeSteer(chat *conversation) []agent.Message {
	ui = ui.viewOf(chat) // the window showing it (windows.go)
	out := chat.steer
	chat.steer = nil
	if len(out) > 0 {
		ui.remote.metaChanged(chat)
	}
	if len(out) > 0 && chat == ui.current {
		ui.renderQueue()
	}
	return out
}

func (ui *desktopUI) takeNext(chat *conversation) (agent.Message, bool) {
	ui = ui.viewOf(chat) // the window showing it (windows.go)
	waiting := &chat.queue
	if chat.run == nil && len(chat.steer) > 0 {
		waiting = &chat.steer
	}
	if len(*waiting) == 0 {
		return agent.Message{}, false
	}
	next := (*waiting)[0]
	*waiting = (*waiting)[1:]
	ui.remote.metaChanged(chat)
	if chat == ui.current {
		ui.renderQueue()
	}
	return next, true
}

// lane is one of a chat's two waiting lists.
func lane(chat *conversation, steer bool) *[]agent.Message {
	if steer {
		return &chat.steer
	}
	return &chat.queue
}

func (ui *desktopUI) moveQueued(index, delta int) {
	if ui.server != nil {
		ui.server.queueAction(remoteapi.QueueAction{Action: "move", Index: index, Delta: delta})
		return
	}
	queue := ui.current.queue
	to := index + delta
	if index < 0 || to < 0 || to >= len(queue) {
		return
	}
	queue[index], queue[to] = queue[to], queue[index]
	ui.renderQueue()
}

func (ui *desktopUI) dropQueued(steer bool, index int) {
	if ui.server != nil {
		ui.server.queueAction(remoteapi.QueueAction{Action: "remove", Steer: steer, Index: index})
		return
	}
	waiting := lane(ui.current, steer)
	if index < 0 || index >= len(*waiting) {
		return
	}
	*waiting = append((*waiting)[:index], (*waiting)[index+1:]...)
	ui.renderQueue()
}

// sendQueuedNow steers a queued message into the running task, or sends it
// right away when nothing runs.
func (ui *desktopUI) sendQueuedNow(index int) {
	if ui.server != nil {
		ui.server.queueAction(remoteapi.QueueAction{Action: "send_now", Index: index})
		return
	}
	chat := ui.current
	if index < 0 || index >= len(chat.queue) {
		return
	}
	message := chat.queue[index]
	chat.queue = append(chat.queue[:index], chat.queue[index+1:]...)
	if chat.run != nil {
		chat.steer = append(chat.steer, message)
		ui.renderQueue()
		return
	}
	ui.renderQueue()
	ui.start(message)
}

func (ui *desktopUI) clearQueue() {
	if ui.server != nil {
		ui.server.queueAction(remoteapi.QueueAction{Action: "clear"})
		return
	}
	if ui.current != nil {
		ui.current.queue, ui.current.steer = nil, nil
	}
	ui.renderQueue()
}

// renderQueue shows the open chat's waiting messages: those steering it at
// the conversation's end, those queued for the next turn in the tray.
func (ui *desktopUI) renderQueue() {
	ui.queueList.RemoveAll()
	chat := ui.current
	if ui.server == nil {
		ui.remote.metaChanged(chat)
	}
	ui.renderPending()
	ui.renderQuestions() // the open chat's questions, if it has any
	var texts []string
	running := false
	if ui.server != nil {
		running = ui.server.meta.Running
		for _, text := range ui.server.meta.Queue {
			texts = append(texts, strings.Join(strings.Fields(text), " "))
		}
	} else if chat != nil {
		running = chat.run != nil
		for _, messageValue := range chat.queue {
			texts = append(texts, queueRowText(messageValue))
		}
	}
	if len(texts) == 0 {
		ui.queueTray.Hide()
		return
	}
	for i, text := range texts {
		ui.queueList.Add(ui.queueRow(false, i, len(texts), running, text))
	}
	label := fmt.Sprintf("%d queued for the next turn", len(texts))
	if !running {
		label = "Queue paused · press Enter to resume"
	}
	ui.queueTitle.SetText(label)
	ui.queueTray.Show()
}

// renderPending shows the messages steering the running task, greyed at the
// conversation's end, until the agent takes them in.
func (ui *desktopUI) renderPending() {
	if ui.pendingBox == nil {
		return
	}
	ui.pendingBox.RemoveAll()
	type pendingMessage struct {
		text  string
		index int // in steer
	}
	var waiting []pendingMessage
	running := false
	if ui.server != nil {
		meta := ui.server.meta
		running = meta.Running
		for i, text := range meta.Steer {
			waiting = append(waiting, pendingMessage{text, i})
		}
	} else if chat := ui.current; chat != nil {
		running = chat.run != nil
		for i, message := range chat.steer {
			waiting = append(waiting, pendingMessage{pendingText(message), i})
		}
	}
	for _, message := range waiting {
		text := newFlowText(plainSpans(message.text), theme.TextSize(), colMuted)
		text.tail, text.tight = "", true
		pad := theme.InnerPadding()
		bubble := container.New(&bubbleLayout{text: text, chrom: 2*pad + 4},
			surface(padded(pad, pad, pad, pad, text), withAlpha(colRaised, 0.5), colBorderSoft, 14, 2))
		note := "Sent at the next step"
		if !running {
			note = "Not sent yet · press Enter to send"
		}
		status := textLine(note, 12, colFaint)
		row := container.New(layout.NewCustomPaddedHBoxLayout(2), layout.NewSpacer(), container.NewCenter(status))
		if index := message.index; index >= 0 {
			row.Add(newRow("Edit", iconPencil, styleChip, func() { ui.editQueued(true, index) }))
			row.Add(newRow("Remove", iconClose, styleChip, func() { ui.dropQueued(true, index) }))
		}
		ui.pendingBox.Add(container.New(layout.NewCustomPaddedVBoxLayout(2), bubble, row))
	}
	ui.pendingBox.Refresh()
}

// pendingText is what a waiting message shows: its text, else its first
// file's name, with its pictures counted.
func pendingText(messageValue agent.Message) string {
	text := strings.TrimSpace(messageValue.Typed())
	if text == "" && len(messageValue.Files) > 0 {
		text = messageValue.Files[0].Name
	}
	if text == "" {
		return "[image]"
	}
	if len(messageValue.Images) > 0 {
		text += fmt.Sprintf("  [+%d image]", len(messageValue.Images))
	}
	return text
}

func queueRowText(messageValue agent.Message) string {
	text := strings.Join(strings.Fields(messageValue.Typed()), " ")
	if text == "" && len(messageValue.Files) > 0 {
		text = messageValue.Files[0].Name
	}
	if text == "" {
		return "[image]"
	}
	if len(messageValue.Images) > 0 {
		text += fmt.Sprintf("  [+%d image]", len(messageValue.Images))
	}
	return text
}

// queueRow shows one waiting message; its actions appear on hover.
func (ui *desktopUI) queueRow(steer bool, index, total int, running bool, text string) fyne.CanvasObject {
	if text == "" {
		text = "[message]"
	}
	var badge fyne.CanvasObject
	if steer {
		arrow := canvas.NewImageFromResource(tinted(iconArrowTurn, colAmber))
		arrow.SetMinSize(fyne.NewSquareSize(16))
		badge = container.NewCenter(container.NewGridWrap(fyne.NewSquareSize(20), container.NewCenter(arrow)))
	} else {
		dot := canvas.NewCircle(colBorder)
		number := textLine(fmt.Sprint(index+1), 11, colMuted)
		number.Alignment = fyne.TextAlignCenter
		badge = container.NewCenter(container.NewStack(container.NewGridWrap(fyne.NewSquareSize(20), dot), container.NewCenter(number)))
	}
	label := newRow(text, nil, styleChip, func() { ui.editQueued(steer, index) })
	label.size = 13.5
	label.truncate = true
	tips := map[*tapRow]string{}
	var actions []*tapRow
	action := func(icon fyne.Resource, tip string, run func()) {
		tapRowValue := newRow("", icon, styleWindow, run)
		tapRowValue.alpha = 0
		tips[tapRowValue] = tip
		actions = append(actions, tapRowValue)
	}
	if !steer {
		if index > 0 {
			action(iconChevronUp, "Move up", func() { ui.moveQueued(index, -1) })
		}
		if index < total-1 {
			action(iconChevron, "Move down", func() { ui.moveQueued(index, +1) })
		}
	}
	action(iconRename, "Edit in the prompt", func() { ui.editQueued(steer, index) })
	action(iconClose, "Remove", func() { ui.dropQueued(steer, index) })
	bar := container.New(layout.NewCustomPaddedHBoxLayout(0))
	if !steer {
		send := newRow("Send now", iconArrowTurn, styleChip, func() { ui.sendQueuedNow(index) })
		send.onHover = func(in bool) {
			if in {
				tip := "Send this message"
				if running {
					tip = "Join the current task at the next step"
				}
				ui.tips.show(send, tip)
			} else {
				ui.tips.hide()
			}
		}
		bar.Add(send)
	}
	for _, a := range actions {
		bar.Add(a)
	}
	hover := canvas.NewRectangle(color.Transparent)
	hover.CornerRadius = rounded(8)
	row := container.NewStack(hover, padded(0, 0, 4, 2, container.NewBorder(nil, nil, padded(0, 0, 0, 4, badge), bar, label)))
	revealOnHover(label, hover, actions, tips, ui.tips)
	return row
}

// revealOnHover fades a row's actions in while the pointer is over the row
// or one of its actions (each is its own hover target, so both count).
func revealOnHover(label *tapRow, hover *canvas.Rectangle, actions []*tapRow, tips map[*tapRow]string, layer *tipLayer) {
	inside := map[*tapRow]bool{}
	anims := make([]*fyne.Animation, len(actions))
	var shown bool
	var later *time.Timer
	update := func() {
		in := false
		for _, v := range inside {
			in = in || v
		}
		if later != nil {
			later.Stop()
		}
		apply := func() {
			if in == shown {
				return
			}
			shown = in
			target := float32(0)
			hover.FillColor = color.Transparent
			if in {
				target = 1
				hover.FillColor = colHover
			}
			hover.Refresh()
			for i, row := range actions {
				fadeRow(row, target, &anims[i])
			}
		}
		if in {
			apply()
			return
		}
		// A short grace lets the pointer cross the gap between two targets.
		later = time.AfterFunc(80*time.Millisecond, func() { fyne.Do(apply) })
	}
	label.onHover = func(in bool) { inside[label] = in; update() }
	for _, tapRowValue := range actions {
		a := tapRowValue
		a.onHover = func(in bool) {
			inside[a] = in
			update()
			if in {
				layer.show(a, tips[a])
			} else {
				layer.hide()
			}
		}
	}
}

// queueEdit is a waiting message taken back into the prompt to be edited.
// It leaves the queue meanwhile, so the running task cannot send it half
// edited; Enter puts it back in its place, Escape restores it unchanged.
type queueEdit struct {
	chat       *conversation
	server     bool
	serverChat string
	steer      bool
	index      int
	original   agent.Message
	draft      string // what the prompt held before
	images     []core.ImagePart
	files      []fileAttachment
}

func (ui *desktopUI) editQueued(steer bool, index int) {
	ui.finishEdit(false)
	if ui.server != nil {
		list := ui.server.meta.Queue
		if steer {
			list = ui.server.meta.Steer
		}
		if index < 0 || index >= len(list) {
			return
		}
		text := list[index]
		ui.editing = &queueEdit{server: true, serverChat: ui.server.current, steer: steer, index: index, draft: ui.prompt.Text}
		ui.prompt.SetText(text)
		lines := strings.Split(text, "\n")
		ui.prompt.CursorRow, ui.prompt.CursorColumn = len(lines)-1, len([]rune(lines[len(lines)-1]))
		ui.prompt.Refresh()
		ui.editBar.Show()
		ui.window.Canvas().Focus(ui.prompt)
		return
	}
	chat := ui.current
	waiting := lane(chat, steer)
	if index < 0 || index >= len(*waiting) {
		return
	}
	message := (*waiting)[index]
	*waiting = append((*waiting)[:index], (*waiting)[index+1:]...)
	ui.editing = &queueEdit{chat: chat, steer: steer, index: index, original: message, draft: ui.prompt.Text, images: ui.attachments, files: ui.fileAttachments}
	ui.fileAttachments = append([]fileAttachment(nil), message.Files...)
	ui.prompt.SetText(message.Typed())
	lines := strings.Split(message.Typed(), "\n")
	ui.prompt.CursorRow, ui.prompt.CursorColumn = len(lines)-1, len([]rune(lines[len(lines)-1]))
	ui.prompt.Refresh()
	ui.attachments = append([]core.ImagePart(nil), message.Images...)
	ui.renderAttachments()
	ui.editBar.Show()
	ui.renderQueue()
	ui.window.Canvas().Focus(ui.prompt)
}

// finishEdit puts the message back in its place: as edited when commit is
// set (dropped if emptied), unchanged otherwise; the prompt gets its draft
// back.
func (ui *desktopUI) finishEdit(commit bool) {
	queueEdit := ui.editing
	if queueEdit == nil {
		return
	}
	if queueEdit.server {
		ui.editing = nil
		edited := strings.TrimSpace(ui.prompt.Text)
		ui.prompt.SetText(queueEdit.draft)
		ui.editBar.Hide()
		if commit && ui.server != nil && ui.server.current == queueEdit.serverChat {
			ui.server.queueAction(remoteapi.QueueAction{Action: "edit", Steer: queueEdit.steer, Index: queueEdit.index, Text: edited})
		} else {
			ui.renderQueue()
		}
		return
	}
	if commit {
		if problem := ui.attachmentProblem(); problem != "" {
			ui.notice("Attachments", problem)
			return
		}
	}
	ui.editing = nil
	messageValue := queueEdit.original
	if commit {
		messageValue.Content, messageValue.Images, messageValue.Files = attachmentText(strings.TrimSpace(ui.prompt.Text), ui.fileAttachments), ui.attachments, ui.fileAttachments
	}
	if messageValue.Content != "" || len(messageValue.Images) > 0 {
		waiting := lane(queueEdit.chat, queueEdit.steer)
		at := min(queueEdit.index, len(*waiting))
		*waiting = append((*waiting)[:at], append([]agent.Message{messageValue}, (*waiting)[at:]...)...)
	}
	ui.prompt.SetText(queueEdit.draft)
	ui.attachments = queueEdit.images
	ui.fileAttachments = queueEdit.files
	ui.renderAttachments()
	ui.editBar.Hide()
	ui.renderQueue()
}

// ---------------------------------------------------------------------------
// Context use: what the open conversation fills of the model's window, shown
// under the task list (context_usage.go) and in /status.

func (ui *desktopUI) describeContext() string {
	if ui.contextWindow <= 0 {
		return "Available once a model is selected"
	}
	return fmt.Sprintf("%d%% used · %s of %s tokens", min(100, ui.contextUsed*100/ui.contextWindow), core.CompactCount(ui.contextUsed), core.CompactCount(ui.contextWindow))
}

// setContextUsage notes what the open conversation uses.
func (ui *desktopUI) setContextUsage(used, window int) {
	ui.contextUsed, ui.contextWindow = used, window
	if ui.panel != nil {
		ui.panel.refreshTodoStatus()
	}
}

// refreshContextUsage recomputes the usage of the open conversation from its
// history, so it is right after opening a chat or when nothing runs.
func (ui *desktopUI) refreshContextUsage() {
	if ui.current == nil {
		ui.setContextUsage(0, agent.ModelContextWindow(ui.resolveModel(ui.cfg)))
		return
	}
	usage := 0
	for _, message := range ui.current.History {
		if message.Usage > usage {
			usage = message.Usage
		}
	}
	if agent.CLIHarness(ui.current.Config.Provider) && ui.current.ContextUsage != nil {
		usage = ui.current.ContextUsage.Used // CLI harnesses keep their own history
	}
	ui.setContextUsage(usage, agent.ModelContextWindow(ui.resolveModel(ui.current.Config)))
}
