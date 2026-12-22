// SPDX-License-Identifier: MPL-2.0

package agent

import "testing"

// A proxy's web page is told by its title, not by its HTML.
func TestHTTPErrorOfAWebPage(t *testing.T) {
	for body, want := range map[string]string{
		"<html><head><title>502 Bad Gateway</title></head><body><h1>502 Bad Gateway</h1></body></html>": "HTTP 502: 502 Bad Gateway",
		"<!DOCTYPE html>\n<html><style>p{}</style><body><p>Down &amp; out</p></body></html>":            "HTTP 502: Down & out",
		`{"error":{"message":"bad <b>key</b>"}}`:                                                        "HTTP 502: bad <b>key</b>",
		"a < b":                                                                                         "HTTP 502: a < b",
		"":                                                                                              "HTTP 502",
	} {
		if got := (&httpError{Status: 502, Body: body}).Error(); got != want {
			t.Errorf("%q: got %q, want %q", body, got, want)
		}
	}
}
