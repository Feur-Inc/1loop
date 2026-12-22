// SPDX-License-Identifier: MPL-2.0

package projectsync

// What a copy owes to a Git repository, whose files cannot be handled one by
// one: committed files that stay out of the copy itself (secrets, links) come
// back from the repository, and commits made on both sides both keep a branch.

import (
	"bytes"
	"os"
	"os/exec"
	"path"
	"path/filepath"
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

// keepPackedRefs gives back the branches and tags only the target's
// packed-refs had: under their name when it is free, else as refConflict.
func keepPackedRefs(root string, old []byte, from, stamp string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(root, ".git", "packed-refs"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	fresh := packedRefs(data)
	var kept []string
	for name, hash := range packedRefs(old) {
		if fresh[name] == hash || path.Clean(name) != name || !strings.HasPrefix(name, "refs/heads/") && !strings.HasPrefix(name, "refs/tags/") {
			continue
		}
		relative := ".git/" + name
		full, err := inside(root, relative)
		if err != nil {
			return kept, err
		}
		if loose, err := os.ReadFile(full); err == nil {
			if strings.TrimSpace(string(loose)) == hash {
				continue
			}
			relative = refConflict(relative, refSuffix(from, stamp))
		} else if fresh[name] != "" {
			relative = refConflict(relative, refSuffix(from, stamp))
		}
		if full, err = inside(root, relative); err != nil {
			return kept, err
		}
		if err := writeFile(full, strings.NewReader(hash+"\n"), 0644); err != nil {
			return kept, err
		}
		kept = append(kept, strings.TrimPrefix(relative, ".git/refs/"))
	}
	return kept, nil
}
