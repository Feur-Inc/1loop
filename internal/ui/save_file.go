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
	"strings"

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

// windowsFileName is name without what Windows refuses in one: a file of a
// Linux machine or server can be called "10:30?.log".
func windowsFileName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	if name = strings.TrimRight(name, ". "); name == "" {
		return "file"
	}
	return name
}

// temporaryName is a file being written, beside the one it will become.
func temporaryName() string { return ".1loop-save-" + core.Identifier()[:12] }
