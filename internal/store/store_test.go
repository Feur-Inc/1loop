// SPDX-License-Identifier: MPL-2.0

package store

import (
	"os"
	"testing"
)

// The server's -data-dir may be relative to where it starts.
func TestOpenRelativePath(t *testing.T) {
	t.Chdir(t.TempDir())
	db, err := Open("data/" + FileName)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if info, err := os.Stat("data/" + FileName); err != nil || info.Size() == 0 {
		t.Errorf("the database is not in its folder: %v, %v", info, err)
	}
}
