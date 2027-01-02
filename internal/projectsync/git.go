// SPDX-License-Identifier: MPL-2.0

package projectsync

// What a copy owes to a Git repository, whose files cannot be handled one by
// one: committed files that stay out of the copy itself (secrets, links) come
// back from the repository, and commits made on both sides both keep a branch.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

func hasRepository(root string) bool {
	info, err := os.Stat(filepath.Join(root, ".git"))
	return err == nil && info.IsDir()
}

// committedOnly lists the files of the index that a copy does not carry and
// that are not in the folder: the links, and what excluded keeps back.
func committedOnly(root string) map[string]bool {
	missing := map[string]bool{}
	if !hasRepository(root) {
		return missing
	}
	out, err := exec.Command("git", "-C", root, "ls-files", "-z", "--stage").Output()
	if err != nil {
		return missing
	}
	for _, entry := range strings.Split(string(out), "\x00") {
		state, name, ok := strings.Cut(entry, "\t")
		if !ok || !strings.HasPrefix(state, "120000 ") && !excluded(name) {
			continue
		}
		full, err := inside(root, name)
		if err != nil {
			continue
		}
		if _, err := os.Lstat(full); os.IsNotExist(err) {
			missing[name] = true
		}
	}
	return missing
}

// restoreCommitted writes, as committed, the files the copy could not carry:
// the repository has them, and without them Git shows them as deleted. Those
// already missing before the copy were deleted here and stay so.
func restoreCommitted(root string, before map[string]bool) {
	var names bytes.Buffer
	for name := range committedOnly(root) {
		if !before[name] {
			names.WriteString(name + "\x00")
		}
	}
	if names.Len() == 0 {
		return
	}
	command := exec.Command("git", "-C", root, "checkout-index", "-z", "--stdin")
	command.Stdin = &names
	command.Run() // without Git here, the project is as complete as before
}

// refConflict is where the target's own version of a ref goes when both
// sides moved it: a branch (or tag) of its own, so that its commits stay
// reachable and its name is one Git accepts. "" for what is not a ref to keep.
func refConflict(relative, suffix string) string {
	ref, ok := strings.CutPrefix(relative, ".git/refs/")
	if !ok {
		return ""
	}
	switch kind, _, _ := strings.Cut(ref, "/"); kind {
	case "heads", "tags":
		return ".git/refs/" + ref + suffix
	case "stash":
		return ".git/refs/heads/stash" + suffix
	}
	return "" // a remote's branches: fetched again
}

// refSuffix is "-before-copy-from-phone-20261021-140305-1a2b3c4d".
func refSuffix(from, stamp string) string {
	slug := strings.Trim(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, strings.ToLower(from)), "-")
	for strings.Contains(slug, "--") {
		slug = strings.ReplaceAll(slug, "--", "-")
	}
	if slug != "" {
		slug = "-from-" + slug
	}
	return "-before-copy" + slug + "-" + strings.NewReplacer(".", "", " ", "-", ":", "").Replace(stamp)
}

// setAsideGit moves the target's version of a file of the repository out of
// the way of the source's. A file Git would read under another name (a log,
// the index) goes to the trash; a ref becomes a branch, which is returned.
func setAsideGit(root, trash, relative, from, stamp string) (branch string, err error) {
	if name := refConflict(relative, refSuffix(from, stamp)); name != "" {
		source, err := inside(root, relative)
		if err != nil {
			return "", err
		}
		target, err := inside(root, name)
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return "", err
		}
		return strings.TrimPrefix(name, ".git/refs/"), os.Rename(source, target)
	}
	return "", moveToTrash(root, trash, relative, stamp)
}

// packedRefs reads a packed-refs file: ref name to commit.
func packedRefs(data []byte) map[string]string {
	refs := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if hash, name, ok := strings.Cut(strings.TrimSpace(line), " "); ok && hash != "#" && !strings.HasPrefix(hash, "^") {
			refs[name] = hash
		}
	}
	return refs
}

// gitRefs are a repository's branches and tags ("refs/heads/main") by where
// they are written. The loose one counts: Git leaves the packed one as it was.
type gitRefs struct{ loose, packed map[string]string }

func isHash(text string) bool {
	return (len(text) == 40 || len(text) == 64) && strings.Trim(text, "0123456789abcdef") == ""
}

func branchOrTag(name string) bool {
	return path.Clean(name) == name && (strings.HasPrefix(name, "refs/heads/") || strings.HasPrefix(name, "refs/tags/"))
}

func readRefs(root string) gitRefs {
	refs := gitRefs{map[string]string{}, map[string]string{}}
	git := filepath.Join(root, ".git")
	for _, kind := range []string{"heads", "tags"} {
		filepath.WalkDir(filepath.Join(git, "refs", kind), func(full string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return nil
			}
			data, err := os.ReadFile(full)
			if hash := strings.TrimSpace(string(data)); err == nil && isHash(hash) {
				name, _ := filepath.Rel(git, full)
				refs.loose[filepath.ToSlash(name)] = hash
			}
			return nil
		})
	}
	if data, err := os.ReadFile(filepath.Join(git, "packed-refs")); err == nil {
		for name, hash := range packedRefs(data) {
			if branchOrTag(name) && isHash(hash) {
				refs.packed[name] = hash
			}
		}
	}
	return refs
}

// onlyPacked are the refs no file of their own holds: a copy of the
// repository's files does not name them.
func (refs gitRefs) onlyPacked() map[string]string {
	only := map[string]string{}
	for name, hash := range refs.packed {
		if _, loose := refs.loose[name]; !loose {
			only[name] = hash
		}
	}
	return only
}

// isAncestor says whether a commit is part of another's history; known is
// false when Git cannot tell.
func isAncestor(root, commit, of string) (yes, known bool) {
	err := exec.Command("git", "-C", root, "merge-base", "--is-ancestor", commit, of).Run()
	var exit *exec.ExitError
	return err == nil, err == nil || errors.As(err, &exit) && exit.ExitCode() == 1
}

// settleRefs ends the copy of a repository. Each side packs its refs when it
// likes, so a branch may be a file on one side and a line of packed-refs on
// the other, which comparing files does not see. had is what the target had
// before the copy. As for files, what only one side moved is its version, and
// what both moved is the source's, with the target's under refConflict's
// name; with head.overwrites, what only the target moved is too. It returns the
// branches and tags written for the target.
func settleRefs(root string, had gitRefs, head header, packedConflict bool, stamp string) ([]string, error) {
	now, suffix := readRefs(root), refSuffix(head.From, stamp)
	var kept []string
	// moved compares a ref with what both sides had after the previous copy.
	moved := func(name, hash string) (yes, known bool) {
		base, known := head.RefBases[".git/"+name]
		sum := sha256.Sum256([]byte(hash + "\n"))
		return base != hex.EncodeToString(sum[:]), known
	}
	keep := func(name, hash string) error {
		full, err := inside(root, ".git/"+name)
		if err != nil {
			return err
		}
		kept = append(kept, strings.TrimPrefix(name, "refs/"))
		return writeFile(full, strings.NewReader(hash+"\n"), 0644)
	}
	aside := func(name string) string { return strings.TrimPrefix(refConflict(".git/"+name, suffix), ".git/") }

	// The target's refs that were only packed: the source's packed-refs, or
	// a file of its own, may have taken their place. One the target also had
	// as a file was out of date, and is not its version.
	mine := had.onlyPacked()
	for _, name := range slices.Sorted(maps.Keys(mine)) {
		hash := mine[name]
		current, loose := now.loose[name]
		if !loose {
			current = now.packed[name]
		}
		if current == hash || !loose && !packedConflict { // or only the source changed packed-refs
			continue
		}
		if yes, known := moved(name, hash); known && !yes {
			continue
		}
		if current == "" {
			if err := keep(name, hash); err != nil {
				return kept, err
			}
			continue
		}
		if yes, _ := isAncestor(root, hash, current); yes {
			continue
		}
		if err := keep(aside(name), hash); err != nil {
			return kept, err
		}
	}

	// The source's refs that are only packed, where a file the target kept
	// hides them.
	for _, name := range slices.Sorted(maps.Keys(head.PackedRefs)) {
		hash := head.PackedRefs[name]
		current, loose := now.loose[name]
		if !loose || !branchOrTag(name) || !isHash(hash) || current == hash || had.loose[name] != current || now.packed[name] != hash {
			continue
		}
		if !head.overwrites {
			if had.packed[name] == hash {
				continue
			}
			if yes, known := moved(name, hash); known && !yes {
				continue
			}
			if ahead, known := isAncestor(root, hash, current); ahead || !known {
				continue
			}
		}
		if behind, _ := isAncestor(root, current, hash); !behind {
			if err := keep(aside(name), current); err != nil {
				return kept, err
			}
		}
		full, err := inside(root, ".git/"+name)
		if err != nil {
			return kept, err
		}
		if err := os.Remove(full); err != nil {
			return kept, err
		}
	}
	return kept, nil
}
