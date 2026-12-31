// SPDX-License-Identifier: MPL-2.0

package testenv

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// androidLink is an Android device through adb: over the network, or on
// USB. The adb server is shared with the user's other devices: every
// command names the device, and nothing here ever stops the server.
type androidLink struct {
	posixLink
	serial string
}

func newAndroidLink(env Environment) *androidLink {
	android := &androidLink{serial: env.Serial}
	android.exec = func(ctx context.Context, words []string, stdin io.Reader, stdout, stderr io.Writer) (func() (int, error), error) {
		quoted := make([]string, len(words))
		for i, word := range words {
			quoted[i] = quote(word) // the device's shell reads them again
		}
		return startLocal(ctx, []string{"adb", "-s", android.serial, "shell", "-T", strings.Join(quoted, " ")}, stdin, stdout, stderr)
	}
	return android
}

func (android *androidLink) network() bool { return strings.Contains(android.serial, ":") }

func (android *androidLink) run(ctx context.Context, args ...string) (string, error) {
	out, _, err := outputOf(ctx, "", append([]string{"adb", "-s", android.serial}, args...)...)
	return out, err
}

func (android *androidLink) connect(ctx context.Context) (string, error) {
	short, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	if android.network() {
		// "connected to" or "already connected to"; adb exits 0 either way.
		if out, _, err := outputOf(short, "", "adb", "connect", android.serial); !strings.Contains(out, "connected to") {
			return "", failure("The device could not be reached", out, errOr(err, "no answer"))
		}
	}
	state, err := android.run(short, "get-state")
	if state != "device" {
		if strings.Contains(state, "unauthorized") {
			return "", fmt.Errorf("The device refuses this computer: unlock it and accept its “Allow USB debugging?” question")
		}
		return "", failure("The device is not ready", state, errOr(err, "adb says "+state))
	}
	if _, err := android.posixLink.connect(ctx); err != nil {
		if !android.network() {
			return "", err
		}
		// A connection adb still lists can be dead: made anew, once.
		_, _, _ = outputOf(short, "", "adb", "disconnect", android.serial)
		_, _, _ = outputOf(short, "", "adb", "connect", android.serial)
		if _, err := android.posixLink.connect(ctx); err != nil {
			return "", err
		}
	}
	return "Android", nil
}

// shared is the turn's folder an app can read.
func shared(turn string) string { return "/sdcard/" + turn }

// prepare also notes the apps and the adb links there before the turn, so
// that clean removes only those it added.
func (android *androidLink) prepare(ctx context.Context, turn string) ([]string, error) {
	if _, err := android.posixLink.prepare(ctx, turn); err != nil {
		return nil, err
	}
	before, err := android.present(ctx)
	if err != nil {
		return nil, fmt.Errorf("The apps of the device could not be listed: %w", err)
	}
	return before, nil
}

// present lists the apps and the adb links: "app NAME", "reverse SPEC",
// "forward SPEC".
func (android *androidLink) present(ctx context.Context) ([]string, error) {
	out, err := android.run(ctx, "shell", "-T", "pm list packages -3")
	if err != nil {
		return nil, failure("pm", out, err)
	}
	present := []string{} // never nil: a device with nothing on it is known too
	for _, line := range strings.Split(out, "\n") {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "package:"); ok {
			present = append(present, "app "+name)
		}
	}
	for _, kind := range []string{"reverse", "forward"} {
		out, _ := android.run(ctx, kind, "--list")
		for _, line := range strings.Split(out, "\n") { // "serial local remote"; reverse says another first word
			if words := strings.Fields(line); len(words) == 3 && (kind == "reverse" || words[0] == android.serial) {
				present = append(present, kind+" "+words[1])
			}
		}
	}
	return present, nil
}

func (android *androidLink) put(ctx context.Context, local, remote string) error {
	// adb push puts a folder inside one that exists: its content is sent
	// into the folder named, as everywhere else.
	info, err := os.Stat(local)
	if err != nil {
		return err
	}
	folder := path.Dir(remote)
	if info.IsDir() {
		folder, local = remote, local+string(filepath.Separator)+"."
	}
	if out, err := android.script(ctx, "mkdir -p "+quote(folder)+"\n"); err != nil {
		return failure(folder+" could not be made", out, err)
	}
	if out, err := android.run(ctx, "push", local, remote); err != nil {
		return failure(remote+" could not be written", out, err)
	}
	return nil
}

func (android *androidLink) get(ctx context.Context, remote, local string) error {
	if out, err := android.run(ctx, "pull", remote, local); err != nil {
		return failure(remote+" could not be read", out, err)
	}
	return nil
}

func (android *androidLink) clean(ctx context.Context, turn string, before []string) error {
	err := android.cleanFolders(ctx, turn, android.folder(turn), shared(turn))
	present, listErr := android.present(ctx)
	if listErr != nil {
		return errOr(err, listErr.Error())
	}
	if before == nil {
		return err // not known: nothing says what the turn added
	}
	for _, entry := range present {
		if slices.Contains(before, entry) {
			continue
		}
		kind, name, _ := strings.Cut(entry, " ")
		if kind == "app" {
			if out, uninstallErr := android.run(ctx, "uninstall", name); uninstallErr != nil {
				err = errOr(err, "the app "+name+" could not be uninstalled: "+out)
			}
			continue
		}
		_, _ = android.run(ctx, kind, "--remove", name)
	}
	return err
}

// adbCommands are the ones the agent may run itself: the others act on the
// shared adb server, the connection or the other devices.
var adbCommands = []string{"install", "install-multiple", "uninstall", "reverse", "forward", "logcat"}

func (android *androidLink) adb(ctx context.Context, args []string, stdout, stderr io.Writer) (int, error) {
	if len(args) == 0 || !slices.Contains(adbCommands, args[0]) {
		return -1, fmt.Errorf("adb takes only %s here; use run for a shell command, send and fetch for files", strings.Join(adbCommands, ", "))
	}
	if (args[0] == "reverse" || args[0] == "forward") && slices.Contains(args, "--remove-all") {
		return -1, fmt.Errorf("Remove your own links one by one (--remove): the others are not yours. 1loop removes them at the end of your turn")
	}
	return runLocal(ctx, append([]string{"adb", "-s", android.serial}, args...), strings.NewReader(""), stdout, stderr)
}

func (android *androidLink) close() {
	if android.network() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _, _ = outputOf(ctx, "", "adb", "disconnect", android.serial)
	}
}
