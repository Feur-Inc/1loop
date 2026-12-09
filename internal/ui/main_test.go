// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"context"
	"os"
	"testing"

	"1loop/internal/testhome"
	"1loop/internal/update"
)

func TestMain(m *testing.M) {
	// No test reads the release page: with the version "dev" every release
	// is newer, and the answer, arriving at any time, opened the update
	// dialog in another test while its window was being laid out.
	checkRelease = func(context.Context, string) (update.Status, update.Manifest) {
		return update.Status{Current: update.Version, Problem: "Tests do not check for updates."}, update.Manifest{}
	}
	os.Exit(testhome.Run(m))
}
