// SPDX-License-Identifier: MPL-2.0

//go:build js

package platform

import "errors"

// OpenExternal is unavailable in the browser build.
func OpenExternal(string) error { return errors.New("not supported in browser") }

// RevealPath is unavailable in the browser build.
func RevealPath(string) error { return errors.New("not supported in browser") }
