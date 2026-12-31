// SPDX-License-Identifier: MPL-2.0

//go:build !js

package ui

import (
	"reflect"
	"testing"

	"github.com/godbus/dbus/v5"
)

// What the portal is asked, and what its answers mean.
func TestPortalRequest(t *testing.T) {
	call, options := portalRequest(pickRequest{save: true, start: "/home/me/Téléchargements", name: "a+b #1.png"})
	if call != "SaveFile" || options["current_name"].Value() != "a+b #1.png" || string(options["current_folder"].Value().([]byte)) != "/home/me/Téléchargements\x00" {
		t.Errorf("save: %s %v", call, options)
	}
	call, options = portalRequest(pickRequest{multiple: true, filterName: "Images", extensions: []string{".png"}})
	if _, has := options["current_folder"]; call != "OpenFile" || has || options["multiple"].Value() != true || options["filters"].Signature().String() != "a(sa(us))" || options["current_filter"].Signature().String() != "(sa(us))" {
		t.Errorf("open: %s %v", call, options)
	}
	for _, c := range []struct {
		body  []any
		uris  []string
		fails bool
	}{
		{[]any{uint32(0), map[string]dbus.Variant{"uris": dbus.MakeVariant([]string{"file:///a"})}}, []string{"file:///a"}, false},
		{[]any{uint32(1), map[string]dbus.Variant{}}, nil, false},
		{[]any{uint32(2), map[string]dbus.Variant{}}, nil, false}, // ended in some other way
		{[]any{uint32(0), map[string]dbus.Variant{}}, nil, true},
		{nil, nil, true},
	} {
		if uris, err := portalAnswer(c.body); !reflect.DeepEqual(uris, c.uris) || (err != nil) != c.fails {
			t.Errorf("%v: %v, %v", c.body, uris, err)
		}
	}
	for uri, want := range map[string]string{
		"file:///home/me/T%C3%A9l%C3%A9/a+b.png": "/home/me/Télé/a+b.png",
		"file:///home/me/issue%20%2312%3F.png":   "/home/me/issue #12?.png",
		"file:///home/me/100%25.txt":             "/home/me/100%.txt",
	} {
		if got := fileURIPath(uri); got != want {
			t.Errorf("%s: got %q, want %q", uri, got, want)
		}
	}
}
