// SPDX-License-Identifier: MPL-2.0

package testenv

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeADB is a device whose apps and reverse links are the lines of two
// files, and whose shell is this computer's.
const fakeADB = `#!/bin/sh
shift 2
case "$1" in
get-state) echo device ;;
shell) case "$3" in "pm list packages -3") cat "$DEVICE/apps" ;; *) exec sh -c "$3" ;; esac ;;
uninstall) grep -vx "package:$2" "$DEVICE/apps" > "$DEVICE/new"; mv "$DEVICE/new" "$DEVICE/apps" ;;
reverse) case "$2" in
  --list) cat "$DEVICE/links" ;;
  --remove) grep -v " $3 " "$DEVICE/links" > "$DEVICE/new"; mv "$DEVICE/new" "$DEVICE/links" ;;
  esac ;;
esac
`

// What the agent installed goes at the end, on a device that had no app at
// all too, and after 1loop was closed during the turn.
func TestAndroidIsCleaned(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	for name, had := range map[string]string{"an empty device": "", "a device with an app": "package:com.user.app\n"} {
		t.Run(name, func(t *testing.T) {
			dir, device := t.TempDir(), t.TempDir()
			_ = os.WriteFile(filepath.Join(dir, "adb"), []byte(fakeADB), 0o755)
			t.Setenv("PATH", dir+string(filepath.ListSeparator)+os.Getenv("PATH"))
			t.Setenv("HOME", t.TempDir())
			t.Setenv("DEVICE", device)
			write := func(file, text string) { _ = os.WriteFile(filepath.Join(device, file), []byte(text), 0o644) }
			read := func(file string) string { data, _ := os.ReadFile(filepath.Join(device, file)); return string(data) }
			write("apps", had)
			write("links", "")
			android := newAndroidLink(Environment{Kind: Android, Serial: "phone"})
			if _, err := android.connect(t.Context()); err != nil {
				t.Fatal(err)
			}
			before, err := android.prepare(t.Context(), "1loop-test")
			if err != nil {
				t.Fatal(err)
			}
			saved, _ := json.Marshal(ticket{Before: before})
			var turn ticket
			if err := json.Unmarshal(saved, &turn); err != nil {
				t.Fatal(err)
			}
			write("apps", had+"package:com.agent.app\n")
			write("links", "UsbFfs tcp:8080 tcp:8080\n")
			if err := android.clean(t.Context(), "1loop-test", turn.Before); err != nil {
				t.Fatal(err)
			}
			if got := read("apps"); got != had {
				t.Errorf("apps left: %q", got)
			}
			if got := strings.TrimSpace(read("links")); got != "" {
				t.Errorf("links left: %q", got)
			}
		})
	}
}
