// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

// The XDG desktop portal's file choosers over D-Bus (filepicker.go). The
// browser client has none (portal_js.go).

import (
	"errors"
	"strconv"
	"strings"
	"sync/atomic"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver"
	"github.com/godbus/dbus/v5"
	"github.com/rymdport/portal"

	"1loop/internal/platform"
)

// portalHandle names the parent window so the portal can keep its dialog
// on top of it. Wayland needs an exported xdg_foreign handle, which GLFW
// does not offer: the dialog is then simply centred by the compositor.
func portalHandle(window fyne.Window) string {
	handle := ""
	if native, ok := window.(driver.NativeWindow); ok {
		native.RunNative(func(context any) {
			if x, ok := context.(driver.X11WindowContext); ok && x.WindowHandle != 0 {
				handle = portal.FormatX11WindowHandle(x.WindowHandle)
			}
			if win, ok := context.(driver.WindowsWindowContext); ok && win.HWND != 0 {
				handle = strconv.FormatUint(uint64(win.HWND), 10) // the owner of Explorer's dialog (filepicker_windows.go)
			}
		})
	}
	return handle
}

// portalFilter is a file filter as the portal takes it: its name, then rules
// of kind 0, a pattern whose case counts.
type portalFilter struct {
	Name  string
	Rules []portalRule
}

type portalRule struct {
	Kind    uint32
	Pattern string
}

// portalPick asks the portal's file chooser, to open or to save; false when
// there is no portal.
func portalPick(handle string, pickRequestValue pickRequest) ([]string, bool) {
	call, options := portalRequest(pickRequestValue)
	uris, err := portalChoose(call, handle, pickRequestValue.title, options)
	if err != nil {
		platform.Devf("app", "file chooser portal: %v", err)
		return nil, false
	}
	paths := make([]string, 0, len(uris))
	for _, uri := range uris {
		paths = append(paths, fileURIPath(uri))
	}
	return paths, true
}

// portalRequest is the portal's method for a request, and its options.
func portalRequest(pickRequestValue pickRequest) (string, map[string]dbus.Variant) {
	call := "OpenFile"
	options := map[string]dbus.Variant{"modal": dbus.MakeVariant(true)}
	if pickRequestValue.save {
		call = "SaveFile"
		options["accept_label"] = dbus.MakeVariant("Save")
		options["current_name"] = dbus.MakeVariant(pickRequestValue.name)
	} else {
		options["multiple"] = dbus.MakeVariant(pickRequestValue.multiple)
		options["directory"] = dbus.MakeVariant(pickRequestValue.folder)
		if pickRequestValue.folder {
			options["accept_label"] = dbus.MakeVariant("Open")
		}
	}
	if pickRequestValue.start != "" { // a file name's bytes, ended by a zero
		options["current_folder"] = dbus.MakeVariant(append([]byte(pickRequestValue.start), 0))
	}
	if len(pickRequestValue.extensions) > 0 {
		filter := portalFilter{Name: pickRequestValue.filterName}
		for _, ext := range pickRequestValue.extensions {
			filter.Rules = append(filter.Rules, portalRule{Pattern: "*" + strings.ToLower(ext)}, portalRule{Pattern: "*" + strings.ToUpper(ext)})
		}
		options["filters"] = dbus.MakeVariant([]portalFilter{filter})
		options["current_filter"] = dbus.MakeVariant(filter)
	}
	return call, options
}

// portalChoose calls the portal and waits for the user: the URIs chosen,
// none when they closed the dialog. 1loop calls it itself rather than
// through rymdport/portal, which decodes the URIs as a web form ("a+b"
// became "a b"), takes the answer to any open dialog for its own, and
// assumes that every answer but Cancel holds URIs.
func portalChoose(call, handle, title string, options map[string]dbus.Variant) ([]string, error) {
	conn, err := dbus.ConnectSessionBus() // its own: closing it ends the wait and the match
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	const request = "org.freedesktop.portal.Request"
	if err := conn.AddMatchSignal(dbus.WithMatchInterface(request), dbus.WithMatchMember("Response")); err != nil {
		return nil, err
	}
	answers := make(chan *dbus.Signal, 8)
	conn.Signal(answers)
	var path dbus.ObjectPath
	desktop := conn.Object("org.freedesktop.portal.Desktop", "/org/freedesktop/portal/desktop")
	if err := desktop.Call("org.freedesktop.portal.FileChooser."+call, 0, handle, title, options).Store(&path); err != nil {
		return nil, err
	}
	for answer := range answers {
		if answer.Path == path && answer.Name == request+".Response" {
			return portalAnswer(answer.Body)
		}
	}
	return nil, errors.New("the session bus closed")
}

// portalAnswer reads a Response: 0 comes with what was chosen, 1 is
// cancelled, 2 "ended in some other way": nothing was chosen either.
func portalAnswer(body []any) ([]string, error) {
	if len(body) != 2 {
		return nil, errors.New("unexpected answer")
	}
	status, _ := body[0].(uint32)
	results, _ := body[1].(map[string]dbus.Variant)
	if status != 0 {
		return nil, nil
	}
	uris, ok := results["uris"].Value().([]string)
	if !ok {
		return nil, errors.New("unexpected answer")
	}
	return uris, nil
}

// portalNotification numbers the portal's notifications: one id each, so a
// new one does not replace the last.
var portalNotification atomic.Uint64
