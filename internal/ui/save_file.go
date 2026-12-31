// SPDX-License-Identifier: MPL-2.0

package ui

// Saving a copy of a file where the user wants it: the Files tab's Download,
// Loopy's files, the picture viewer. The system's own Save window asks for
// the place, starting in the user's downloads folder; closing it writes
// nothing. In a browser, the page hands the file to the browser, whose
// settings say where it goes or whether it asks (save_file_js.go).

import (
	"bytes"
	"context"
	"io"
	"regexp"
	"strings"
	"unicode"

	"1loop/internal/core"
)

// savedCopy is a file to save.
type savedCopy struct {
	title      string // the Save window's
	name       string // proposed
	start      string // folder the window opens in; "" is the downloads folder
	filterName string
	extensions []string
	open       func(ctx context.Context) (io.ReadCloser, error) // called off the interface thread, once the place is chosen
}

// bytesReader is content at hand as savedCopy.open gives it.
func bytesReader(data []byte, err error) (io.ReadCloser, error) {
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

// proposedName is name as the Save window of a system can take it. The file
// can come from another system, or from a server that names it as it likes:
// a Linux one can be called "10:30?.log", which Windows refuses, or CON,
// which is a device there.
func proposedName(system, name string) string {
	refused := "/"
	if system == "windows" {
		refused = `<>:"/\|?*`
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(refused, r) {
			return '_'
		}
		return r
	}, name)
	if system == "windows" {
		name = strings.TrimRight(name, ". ")
		if stem, _, _ := strings.Cut(name, "."); windowsDevice.MatchString(strings.TrimRight(stem, " ")) {
			name = "_" + name
		}
	}
	if name == "" || name == "." || name == ".." {
		return "file"
	}
	return name
}

var windowsDevice = regexp.MustCompile(`(?i)^(con|prn|aux|nul|conin\$|conout\$|(com|lpt)[0-9¹²³])$`)

// temporaryName is a file being written, beside the one it will become.
func temporaryName() string { return ".1loop-save-" + core.Identifier()[:12] }
