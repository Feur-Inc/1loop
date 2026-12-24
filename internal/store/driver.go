// SPDX-License-Identifier: MPL-2.0

//go:build !js

package store

// SQLite in Go: the server is built without cgo. The browser client
// (GOOS=js) keeps nothing itself: its chats are its server's.
import _ "modernc.org/sqlite"
