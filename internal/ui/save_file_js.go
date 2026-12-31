// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"io"
	"syscall/js"

	"fyne.io/fyne/v2"
)

// saveCopy hands file to the browser as a download: a page cannot choose a
// folder, the browser's settings do, or ask.
func (ui *desktopUI) saveCopy(ctx context.Context, file savedCopy, done func(text string, err error)) {
	go func() {
		from, err := file.open(ctx)
		var data []byte
		if err == nil {
			data, err = io.ReadAll(from)
			from.Close()
		}
		if err == nil {
			browserDownload(file.name, data)
		}
		fyne.Do(func() {
			if ctx.Err() == nil {
				done(file.name+" is in the browser's downloads", err)
			}
		})
	}()
}

// browserDownload clicks a link to the bytes.
func browserDownload(name string, data []byte) {
	array := js.Global().Get("Uint8Array").New(len(data))
	js.CopyBytesToJS(array, data)
	blob := js.Global().Get("Blob").New([]any{array}, map[string]any{"type": "application/octet-stream"})
	address := js.Global().Get("URL").Call("createObjectURL", blob)
	document := js.Global().Get("document")
	link := document.Call("createElement", "a")
	link.Set("href", address)
	link.Set("download", name)
	link.Get("style").Set("display", "none")
	document.Get("body").Call("appendChild", link)
	link.Call("click")
	link.Call("remove")
	var forget js.Func // once the browser has read it
	forget = js.FuncOf(func(js.Value, []js.Value) any {
		js.Global().Get("URL").Call("revokeObjectURL", address)
		forget.Release()
		return nil
	})
	js.Global().Call("setTimeout", forget, 60_000)
}
