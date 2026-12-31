// SPDX-License-Identifier: MPL-2.0

package testenv

// posixLink is an environment with a POSIX shell, however it is reached:
// SSH, adb, docker exec or another command. Scripts are read by a shell on
// its input, so that no quoting depends on the way there, and so that the
// shell that cleans a turn is not itself marked with the turn's id.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"

	"1loop/internal/sshmachine"
)

// turnVariable marks every program a turn starts: they inherit it, even
// those that leave their terminal and their process group.
const turnVariable = "ONELOOP_TURN"

type posixLink struct {
	// exec starts a program there. A nil input stays open until it ends.
	exec func(ctx context.Context, words []string, stdin io.Reader, stdout, stderr io.Writer) (func() (int, error), error)
	base string // the folder of 1loop's turns there, once connected
	runs atomic.Int64
}

// script runs a script and returns what it printed.
func (posix *posixLink) script(ctx context.Context, text string) (string, error) {
	var out lockedBuffer
	wait, err := posix.exec(ctx, []string{"sh"}, strings.NewReader(text), &out, &out)
	if err != nil {
		return "", err
	}
	_, err = wait()
	return strings.TrimSpace(out.String()), err
}

// answer is what a script said after the mark, on its own line: a login
// message may come first.
func answer(output, mark string) (string, bool) {
	for _, line := range strings.Split(output, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), mark); ok {
			return strings.TrimSpace(rest), true
		}
	}
	return "", false
}

const connectScript = `s=$(uname -s 2>/dev/null)
[ -x /system/bin/app_process ] && s=Android
echo "1loop-system $s"
umask 077
for d in "$HOME" /data/local/tmp /tmp; do
  [ -n "$d" ] && [ "$d" != / ] && [ -d "$d" ] && [ -w "$d" ] || continue
  [ "$s" = Android ] && umask 022
  mkdir -p "$d/.1loop-tests" 2>/dev/null && [ -w "$d/.1loop-tests" ] && { echo "1loop-base $d/.1loop-tests"; exit 0; }
done
exit 1
`

func (posix *posixLink) connect(ctx context.Context) (string, error) {
	out, err := posix.script(ctx, connectScript)
	system, ok := answer(out, "1loop-system ")
	if !ok {
		if err == nil {
			err = errors.New("no POSIX shell answered")
		}
		return "", failure("It could not be reached", out, err)
	}
	base, ok := answer(out, "1loop-base ")
	if !ok {
		return "", fmt.Errorf("No folder can be written there: neither the home folder nor /tmp")
	}
	if posix.base != base { // connecting again: a command may be reading it
		posix.base = base
	}
	if system == "Darwin" {
		system = "macOS"
	}
	return system, nil
}

func (posix *posixLink) folder(turn string) string { return path.Join(posix.base, turn) }

func (posix *posixLink) lock(ctx context.Context, me, stale string) (string, error) {
	out, err := posix.script(ctx, "b="+quote(posix.base)+"; me="+quote(me)+"; stale="+quote(stale)+`
d=$b/lock
holder() { echo "$(cat "$d/owner" 2>/dev/null)|$(cat "$d/beat" 2>/dev/null)"; }
[ -n "$stale" ] && [ "$(holder)" = "$stale" ] && mv "$d" "$b/gone-$$" 2>/dev/null && rm -rf "$b/gone-$$"
if mkdir "$d" 2>/dev/null; then
  echo "$me" > "$d/owner" && echo 0 > "$d/beat" && echo "1loop-taken" || { rm -rf "$d"; exit 1; }
elif [ "$(cat "$d/owner" 2>/dev/null)" = "$me" ]; then echo "1loop-taken"
elif [ -d "$d" ]; then echo "1loop-held $(holder)"
else exit 1; fi
`)
	if _, ok := answer(out, "1loop-taken"); ok {
		return "", nil
	}
	if holder, ok := answer(out, "1loop-held "); ok {
		return holder, nil
	}
	return "", failure("Its lock could not be taken", out, errOr(err, "no answer"))
}

func (posix *posixLink) beat(ctx context.Context, me string, count int) (bool, error) {
	out, err := posix.script(ctx, "d="+quote(posix.base+"/lock")+"; me="+quote(me)+fmt.Sprintf(`
if [ "$(cat "$d/owner" 2>/dev/null)" = "$me" ]; then echo %d > "$d/beat"; echo 1loop-kept; else echo 1loop-lost; fi
`, count))
	if _, ok := answer(out, "1loop-kept"); ok {
		return true, nil
	}
	if _, ok := answer(out, "1loop-lost"); ok {
		return false, nil
	}
	return false, failure("It did not answer", out, errOr(err, "no answer"))
}

func (posix *posixLink) unlock(ctx context.Context, me string) error {
	out, err := posix.script(ctx, "d="+quote(posix.base+"/lock")+"; me="+quote(me)+`
if [ "$(cat "$d/owner" 2>/dev/null)" = "$me" ]; then rm -rf "$d"; fi
echo 1loop-free
`)
	if _, ok := answer(out, "1loop-free"); ok {
		return nil
	}
	return failure("Its lock could not be given back", out, errOr(err, "no answer"))
}

func errOr(err error, text string) error {
	if err != nil {
		return err
	}
	return errors.New(text)
}

func (posix *posixLink) prepare(ctx context.Context, turn string) ([]string, error) {
	out, err := posix.script(ctx, "mkdir -p "+quote(posix.folder(turn))+" && echo 1loop-ready\n")
	if _, ok := answer(out, "1loop-ready"); !ok {
		return nil, failure("The turn's folder could not be made", out, errOr(err, "no answer"))
	}
	return nil, nil
}

// start writes the command in the turn's folder, then has a shell run that
// file: its watcher stops everything when its input closes.
func (posix *posixLink) start(ctx context.Context, turn, command string, stdout, stderr io.Writer) (func() (int, error), error) {
	folder := posix.folder(turn)
	file := fmt.Sprintf("%s/.run-%d", folder, posix.runs.Add(1))
	text := sshmachine.CommandScript(folder, command, "export "+turnVariable+"="+quote(turn)+"\n")
	if err := posix.write(ctx, file, strings.NewReader(text)); err != nil {
		return nil, err
	}
	return posix.exec(ctx, []string{"sh", file}, nil, stdout, stderr)
}

// write makes a file there from what is read.
func (posix *posixLink) write(ctx context.Context, file string, source io.Reader) error {
	var problem lockedBuffer
	wait, err := posix.exec(ctx, []string{"tee", file}, source, io.Discard, &problem)
	if err != nil {
		return err
	}
	if _, err := wait(); err != nil {
		return failure(path.Base(file)+" could not be written", problem.String(), err)
	}
	return nil
}

func (posix *posixLink) put(ctx context.Context, local, remote string) error {
	part := fmt.Sprintf("%s/.part-%d", posix.base, posix.runs.Add(1))
	return filepath.WalkDir(local, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		inside, err := filepath.Rel(local, name)
		if err != nil {
			return err
		}
		target := path.Join(remote, filepath.ToSlash(inside))
		script := "mkdir -p " + quote(target)
		if !entry.IsDir() {
			info, err := os.Stat(name)
			if name != local && !entry.Type().IsRegular() {
				return nil // a link or a special file of the folder
			}
			if err != nil || !info.Mode().IsRegular() {
				return fmt.Errorf("%s is not a file nor a folder (%v)", name, err)
			}
			file, err := os.Open(name)
			if err != nil {
				return err
			}
			defer file.Close()
			if err := posix.write(ctx, part, file); err != nil {
				return err
			}
			mode := "644"
			if info.Mode()&0o111 != 0 {
				mode = "755"
			}
			script = "chmod " + mode + " " + quote(part) + "; mkdir -p " + quote(path.Dir(target)) + " && mv -f " + quote(part) + " " + quote(target)
		}
		out, err := posix.script(ctx, script+" && echo 1loop-put\n")
		if _, ok := answer(out, "1loop-put"); !ok {
			return failure(target+" could not be written", out, errOr(err, "no answer"))
		}
		return nil
	})
}

func (posix *posixLink) get(ctx context.Context, remote, local string) error {
	out, err := posix.script(ctx, "p="+quote(remote)+`
if [ -d "$p" ]; then echo 1loop-folder; cd "$p" && find . -type d -exec echo "1loop-d {}" \; && find . -type f -exec echo "1loop-f {}" \;
elif [ -f "$p" ]; then echo 1loop-file
else echo 1loop-none; fi
`)
	if _, ok := answer(out, "1loop-file"); ok {
		return posix.getFile(ctx, remote, local)
	}
	if _, ok := answer(out, "1loop-none"); ok {
		return fmt.Errorf("%s does not exist there", remote)
	}
	if _, ok := answer(out, "1loop-folder"); !ok {
		return failure(remote+" could not be read", out, errOr(err, "no answer"))
	}
	for _, line := range strings.Split(out, "\n") {
		name, isFolder := strings.CutPrefix(strings.TrimRight(line, "\r"), "1loop-d ")
		if !isFolder {
			var isFile bool
			if name, isFile = strings.CutPrefix(name, "1loop-f "); !isFile {
				continue
			}
		}
		name = strings.TrimPrefix(name, "./")
		if name != "." && !filepath.IsLocal(filepath.FromSlash(name)) {
			continue // the environment names them: none may lead elsewhere
		}
		target := filepath.Join(local, filepath.FromSlash(name))
		if isFolder {
			err = os.MkdirAll(target, 0o755)
		} else {
			err = posix.getFile(ctx, path.Join(remote, name), target)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (posix *posixLink) getFile(ctx context.Context, remote, local string) error {
	file, err := os.OpenFile(local, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	var problem lockedBuffer
	wait, err := posix.exec(ctx, []string{"cat", remote}, strings.NewReader(""), file, &problem)
	if err == nil {
		_, err = wait()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return failure(remote+" could not be read", problem.String(), err)
	}
	return nil
}

// cleanScript stops what carries the turn's id, in its environment or its
// command line, then deletes its folders. It is read on a shell's input:
// the id is nowhere in that shell's own command line.
const cleanScript = `for try in 1 2 3 4; do
  found=
  if [ -d /proc/self ]; then
    for p in /proc/[0-9]*; do
      n=${p#/proc/}; [ "$n" = "$$" ] && continue
      if tr '\0' '\n' < "$p/environ" 2>/dev/null | grep -q "^` + turnVariable + `=$id" || tr '\0' ' ' < "$p/cmdline" 2>/dev/null | grep -q "$id"; then
        kill -9 "$n" 2>/dev/null; found=1
      fi
    done
  else
    for n in $(ps axeww -o pid=,command= 2>/dev/null | grep "$id" | grep -v grep | awk '{print $1}'); do
      [ "$n" = "$$" ] || { kill -9 "$n" 2>/dev/null; found=1; }
    done
  fi
  left=
  for d in "$@"; do
    [ -e "$d" ] || continue
    rm -rf "$d" 2>/dev/null
    [ -e "$d" ] && { chmod -R u+rwX "$d" 2>/dev/null; rm -rf "$d" 2>/dev/null; }
    [ -e "$d" ] && left="$left $d"
  done
  [ -z "$found" ] && [ -z "$left" ] && break
  sleep 1
done
if [ -n "$left" ]; then echo "1loop-left$left"; else echo 1loop-clean; fi
`

func (posix *posixLink) clean(ctx context.Context, turn string, _ []string) error {
	return posix.cleanFolders(ctx, turn, posix.folder(turn))
}

func (posix *posixLink) cleanFolders(ctx context.Context, turn string, folders ...string) error {
	words := "set --"
	for _, folder := range folders {
		words += " " + quote(folder)
	}
	out, err := posix.script(ctx, "id="+quote(turn)+"; "+words+"\n"+cleanScript)
	if _, ok := answer(out, "1loop-clean"); ok {
		return nil
	}
	if left, ok := answer(out, "1loop-left"); ok {
		return fmt.Errorf("these could not be deleted: %s", left)
	}
	return failure("It could not be cleaned", out, errOr(err, "no answer"))
}

func (posix *posixLink) close() {}

// newCommandLink runs programs there with a command of the user's before
// them.
func newCommandLink(env Environment) link {
	words, _ := splitWords(env.Command)
	return &posixLink{exec: localExec(words)}
}

// localExec runs a program there as the last words of a command of this
// computer, which gets each word apart.
func localExec(prefix []string) func(context.Context, []string, io.Reader, io.Writer, io.Writer) (func() (int, error), error) {
	return func(ctx context.Context, words []string, stdin io.Reader, stdout, stderr io.Writer) (func() (int, error), error) {
		return startLocal(ctx, append(append([]string{}, prefix...), words...), stdin, stdout, stderr)
	}
}
