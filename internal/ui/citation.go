// SPDX-License-Identifier: MPL-2.0

package ui

// A citation in the model's answer: <cite file="path" lines="12-30"/>, as
// AI search engines cite their sources. It shows as a chip, the file's name
// and lines; a click opens the file in the Files tab, those lines marked, or
// with the desktop's app for it when it is not text (an image, a program…)
// and belongs to the project.

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// citeScheme starts a citation chip's link: citeScheme + lines + ":" + path.
const citeScheme = "1loop-cite:"

var citeTag = regexp.MustCompile(`^<cite\s+file="([^"]+)"(?:\s+lines="(\d+)(?:\s*[-–]\s*(\d+))?")?\s*/?>(?:</cite>)?`)

// citeAt reads the citation tag at the start of s: its chip and its length.
func citeAt(s string) (span, int, bool) {
	match := citeTag.FindStringSubmatchIndex(s)
	if match == nil {
		return span{}, 0, false
	}
	file := s[match[2]:match[3]]
	from, to := 0, 0
	if match[4] >= 0 {
		from, _ = strconv.Atoi(s[match[4]:match[5]])
		to = from
		if match[6] >= 0 {
			to, _ = strconv.Atoi(s[match[6]:match[7]])
		}
	}
	label := fileName(file)
	switch { // no-break spaces: a chip does not wrap
	case from > 0 && to > from:
		label += fmt.Sprintf("\u00a0·\u00a0%d–%d", from, to)
	case from > 0:
		label += fmt.Sprintf("\u00a0·\u00a0%d", from)
	}
	return span{text: label, cite: true, link: fmt.Sprintf("%s%d-%d:%s", citeScheme, from, to, file)}, match[1], true
}

// openCitation shows a chip's file in the Files tab (set by the desktop).
var openCitation = func(link string) {}

func (ui *desktopUI) openCitation(link string) {
	lines, file, _ := strings.Cut(strings.TrimPrefix(link, citeScheme), ":")
	from, to := 0, 0
	if _, err := fmt.Sscanf(lines, "%d-%d", &from, &to); err != nil || file == "" {
		return
	}
	if ui.server != nil {
		ui.server.openFileAt(file, from, to)
		return
	}
	// SSH workspaces live on the remote machine: skip local filesystem probes
	// and open through the panel's SSH file browser.
	if ui.cfg.MachineID != "" {
		ui.panel.openFileAt(file, from, to)
		return
	}
	root := ui.cfg.Workspace
	file = ui.citedFile(root, file)
	if target := citedProgram(root, file); from == 0 && target != "" {
		if err := openLocal(target); err != nil {
			ui.notice("Open file", err.Error())
		}
		return
	}
	ui.panel.openFileAt(file, from, to)
}

// citedProgram is where a file of the project that is not text is, for the
// desktop's app to open; "" is one the Files tab shows. A file elsewhere
// never starts on a click: the chip says its name, not where it is, and it
// can be any program.
func citedProgram(root, file string) string {
	if absoluteOn(file) {
		return ""
	}
	if preview, err := localPreview(root, file); err != nil || !preview.Binary && !preview.Image {
		return ""
	}
	target, _ := localFile(root, file)
	return target
}
