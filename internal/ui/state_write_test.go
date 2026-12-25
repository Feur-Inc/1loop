// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A saved state reads as json.Unmarshal reads it, whatever its spacing, and
// one that cannot be read fails with the same error.
func TestReadSavedStateMatchesWholeDecoding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	long := strings.Repeat("picture", 1000)
	for _, text := range []string{
		`{}`, `null`, ` {"chats":null,"projects":["/a"]} `, `{"chats":[]}`,
		`{"claudeOffered":true,"chats":[{"id":"a","title":"First","history":[{"role":"user","content":"` + long + `"}],"items":[{"kind":"user","text":"` + long + `"}],"versions":[{"id":"v","snapshot":{"history":[],"items":null,"sharedItems":1}}]},null,{"id":"b","history":null}],"theme":"dark","unknown":{"history":[1]}}`,
		"{\n \"chats\" : [ {\n \"id\" : \"a\" } ] ,\"PROJECTS\":[\"/b\"]}",
		``, `{`, `{"chats":{}}`, `{"chats":[{"history":[{"role":1}]}]}`, `{"projects":3}`, `{} {}`, `{"chats":[]`, `[]`,
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		var want savedState
		wantErr := json.Unmarshal([]byte(text), &want)
		got, err := readSavedState(path)
		if fmt.Sprint(err) != fmt.Sprint(wantErr) {
			t.Errorf("%.80q: %v, want %v", text, err, wantErr)
		} else if wantErr == nil && !reflect.DeepEqual(got, want) {
			t.Errorf("%.80q\ngot  %+v\nwant %+v", text, got, want)
		}
	}
	if _, err := readSavedState(filepath.Join(t.TempDir(), "none")); !os.IsNotExist(err) {
		t.Errorf("no file: %v", err)
	}
}
