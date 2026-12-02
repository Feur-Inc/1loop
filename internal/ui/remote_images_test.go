// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"testing"

	"1loop/internal/remoteapi"
)

// A read of an image comes from the server as a tool row with pictures it
// lists without their data: they are fetched, as a user's attachments are.
func TestRemoteImagesWantedForToolRows(t *testing.T) {
	read := remoteapi.Item{Kind: "tool", Tool: "read_file", Images: 1}
	if !remoteImagesWanted(read) {
		t.Fatal("a read of an image on a server is not fetched: it shows as an empty file")
	}
	if !remoteImagesWanted(remoteapi.Item{Kind: "tool", Tool: "imagegen", Images: 1}) {
		t.Fatal("a generated picture is not fetched")
	}
	if !remoteImagesWanted(remoteapi.Item{Kind: "user", Images: 1}) {
		t.Fatal("a user's attachment is not fetched")
	}
	if remoteImagesWanted(remoteapi.Item{Kind: "assistant", Images: 1}) {
		t.Fatal("an assistant's text is fetched for pictures")
	}
}
