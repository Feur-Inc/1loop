// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"fyne.io/fyne/v2"

	"1loop/internal/platform"
)

// saveCopy asks where to save file and writes it there. done gets what to
// tell the user, on the interface thread; it is not called when the user
// closes the window without choosing.
func (ui *desktopUI) saveCopy(ctx context.Context, file savedCopy, done func(text string, err error)) {
	request := pickRequest{title: file.title, start: file.start, save: true, name: file.name, filterName: file.filterName, extensions: file.extensions}
	if request.start == "" {
		request.start = platform.DownloadsDir()
	}
	if runtime.GOOS == "windows" {
		request.name = windowsFileName(file.name)
	}
	ui.pick(request, func(paths []string) {
		if len(paths) == 0 {
			return
		}
		target := paths[0]
		if len(file.extensions) == 1 && filepath.Ext(target) == "" {
			target += file.extensions[0]
		}
		go func() {
			from, err := file.open(ctx)
			if err == nil {
				err = writeCopy(target, from)
				from.Close()
			}
			fyne.Do(func() {
				if ctx.Err() == nil {
					done("Saved a copy in "+target, err)
				}
			})
		}()
	})
}

// writeCopy writes from into target, which the user chose to create or to
// replace: whole, or not at all when a new file can be made beside it.
func writeCopy(target string, from io.Reader) error {
	if source, ok := from.(*os.File); ok { // saved over itself: nothing to do
		here, err := source.Stat()
		if there, problem := os.Stat(target); err == nil && problem == nil && os.SameFile(here, there) {
			return nil
		}
	}
	temporary := filepath.Join(filepath.Dir(target), temporaryName())
	out, err := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
	if err != nil {
		// No new file is allowed there: the one to replace may still be.
		return overwrite(target, from)
	}
	_, err = io.Copy(out, from)
	if closed := out.Close(); err == nil {
		err = closed
	}
	if err == nil {
		err = os.Rename(temporary, target)
	}
	if err != nil {
		os.Remove(temporary)
	}
	return err
}

func overwrite(target string, from io.Reader) error {
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o666)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, from)
	if closed := out.Close(); err == nil {
		err = closed
	}
	return err
}
