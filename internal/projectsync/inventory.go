// SPDX-License-Identifier: MPL-2.0

package projectsync

// What a transfer carries of a project: every file, link and empty folder of
// its folder and of its Git worktrees, by the name both devices know it by.
// A copy (ScanFiles) is content with what Git sees.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"1loop/internal/core"
	"1loop/internal/gitrepo"
)

// chunk is how much of a file travels at once. A larger file is sent in
// pieces of this size, so that a cut costs one piece, and so does what was
// added at the end of it since the last time.
const chunk = 16 << 20

// Scope is what of a project a transfer carries.
type Scope struct {
	// All is everything in the folder: what Git ignores and the secrets
	// (.env, keys) too. Else only what a copy of the project carries.
	All bool `json:"all"`
	// Worktrees are the Git worktrees that go along, by name.
	Worktrees []string `json:"worktrees"`
}

// Worktree is one more checkout of the project's repository.
type Worktree struct {
	Name   string `json:"name"`   // Git's own name for it, in .git/worktrees
	Prefix string `json:"prefix"` // where its files are named, in the project
	Folder string `json:"folder"` // where it is on this device
}

// Inventory is a project as a transfer sees it on one device.
type Inventory struct {
	Folder    string               `json:"folder"`
	Files     map[string]FileState `json:"files"`
	Worktrees []Worktree           `json:"worktrees,omitempty"`
	// Left are the folders tools make again (node_modules…), with their
	// size: they never travel.
	Left map[string]int64 `json:"left,omitempty"`
	// Refused are the files that cannot travel, with why.
	Refused map[string]string `json:"refused,omitempty"`
}

// transferFolder is where a device keeps what it receives until it has all
// of it, in the project's folder: putting it in place is then a rename.
const transferFolder = ".1loop-transfer"

// worktreesOf lists a repository's worktrees that are on this device. One in
// the project is named by its place; one elsewhere, as if it were in the
// project's .worktrees folder, where another device puts it.
func worktreesOf(root string) []Worktree {
	admin := filepath.Join(root, ".git", "worktrees")
	entries, err := os.ReadDir(admin)
	if err != nil {
		return nil
	}
	var inside, outside []Worktree
	taken := map[string]bool{}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(admin, entry.Name(), "gitdir"))
		folder := filepath.Dir(strings.TrimSpace(string(data)))
		if err != nil {
			continue
		}
		if !filepath.IsAbs(folder) { // worktree.useRelativePaths
			folder = filepath.Join(admin, entry.Name(), folder)
		}
		if info, err := os.Stat(folder); err != nil || !info.IsDir() {
			continue // removed without telling Git
		}
		tree := Worktree{Name: entry.Name(), Folder: folder}
		if rel, err := filepath.Rel(realFolder(root), realFolder(folder)); err == nil && rel != "." && filepath.IsLocal(rel) {
			tree.Prefix = filepath.ToSlash(rel)
			taken[tree.Prefix] = true
			inside = append(inside, tree)
		} else {
			outside = append(outside, tree)
		}
	}
	for _, tree := range outside {
		tree.Prefix = gitrepo.Folder + "/" + tree.Name
		for taken[tree.Prefix] {
			tree.Prefix += "-2"
		}
		taken[tree.Prefix] = true
		inside = append(inside, tree)
	}
	return inside
}

func realFolder(folder string) string {
	if resolved, err := filepath.EvalSymlinks(folder); err == nil {
		return resolved
	}
	return filepath.Clean(folder)
}

// MainFolder is the project a folder belongs to: the repository's own folder
// for one of its worktrees, else the folder itself.
func MainFolder(folder string) string {
	data, err := os.ReadFile(filepath.Join(folder, ".git"))
	if err != nil {
		return folder
	}
	dir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return folder
	}
	dir = strings.TrimSpace(dir)
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(folder, dir)
	}
	// <project>/.git/worktrees/<name>; a submodule's is .git/modules/<name>.
	git, kind := filepath.Dir(filepath.Dir(dir)), filepath.Base(filepath.Dir(dir))
	if kind != "worktrees" || filepath.Base(git) != ".git" {
		return folder
	}
	return filepath.Dir(git)
}

// layout finds the files of a project by name: a worktree may be elsewhere.
type layout struct {
	root  string
	trees []Worktree
	// checked are the folders known to lead nowhere outside, while nothing
	// is changed in them; nil looks each time.
	checked map[string]error
}

func (l layout) path(name string) (string, error) {
	root := l.root
	for _, tree := range l.trees {
		if rest, ok := strings.CutPrefix(name, tree.Prefix+"/"); ok {
			root, name = tree.Folder, rest
			break
		}
	}
	if l.checked == nil {
		return inside(root, name)
	}
	full, err := placeOf(root, name)
	if err != nil {
		return "", err
	}
	folder := filepath.Dir(full)
	problem, known := l.checked[folder]
	if !known {
		_, problem = core.NewPath(root, folder)
		l.checked[folder] = problem
	}
	return full, problem
}

// above are the folders over a file, the nearest first, up to its project or
// worktree: their name in the transfer and where they are.
func (l layout) above(name, full string) iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		for {
			name, full = path.Dir(name), filepath.Dir(full)
			if name == "." || slices.ContainsFunc(l.trees, func(tree Worktree) bool { return tree.Prefix == name }) || !yield(name, full) {
				return
			}
		}
	}
}

// carried says whether a name is part of the scope. trees are the worktrees
// known on either device. What is not is left alone on both.
func (scope Scope) carried(name string, trees []Worktree) bool {
	if name == transferFolder || strings.HasPrefix(name, transferFolder+"/") || rebuilt(name) {
		return false
	}
	if rest, ok := strings.CutPrefix(name, ".git/worktrees/"); ok {
		tree, file, _ := strings.Cut(rest, "/")
		return file != "gitdir" && slices.Contains(scope.Worktrees, tree) && gitFile(name)
	}
	if strings.HasPrefix(name, ".git/") {
		return gitFile(name)
	}
	for _, tree := range trees {
		if rest, ok := strings.CutPrefix(name, tree.Prefix+"/"); ok {
			if rest == ".git" || !slices.Contains(scope.Worktrees, tree.Name) {
				return false // .git names a folder of its device: written again there
			}
			break
		}
	}
	return scope.All || !excluded(name)
}

// gitLink says whether a link of that name is one of Git's own files: 1loop
// writes in .git, and would write where it leads. Hooks are only read.
func gitLink(name string) bool {
	return name == ".git" || strings.HasPrefix(name, ".git/") && !strings.HasPrefix(name, ".git/hooks/")
}

// gitFile leaves out what Git only holds while it works.
func gitFile(name string) bool { return !strings.HasSuffix(name, ".lock") }

// rebuilt says whether a path is in a folder tools make again.
func rebuilt(name string) bool {
	for {
		slash := strings.IndexByte(name, '/')
		part := name
		if slash >= 0 {
			part = name[:slash]
		}
		if heavy[part] || part == ".home" {
			return true
		}
		if slash < 0 {
			return false
		}
		name = name[slash+1:]
	}
}

// cacheFolder says whether a folder declares itself a cache (Cargo's target,
// for one): https://bford.info/cachedir/
func cacheFolder(folder string) bool {
	file, err := os.Open(filepath.Join(folder, "CACHEDIR.TAG"))
	if err != nil {
		return false
	}
	defer file.Close()
	const signature = "Signature: 8a477f597d28d172789f06886806bc55"
	head := make([]byte, len(signature))
	_, err = io.ReadFull(file, head)
	return err == nil && string(head) == signature
}

// hashCache remembers the hashes of files that have not changed since: the
// project is read once, then only what the agents wrote.
type hashCache struct {
	mu   sync.Mutex
	seen map[string]hashed
}

type hashed struct {
	size  int64
	mtime time.Time
	state FileState
}

func (cache *hashCache) get(path string, info fs.FileInfo) (FileState, bool) {
	if cache == nil {
		return FileState{}, false
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	known, ok := cache.seen[path]
	if !ok || known.size != info.Size() || !known.mtime.Equal(info.ModTime()) {
		return FileState{}, false
	}
	return known.state, true
}

// put keeps a hash, unless the file was written so recently that a later
// write could leave it the same date.
func (cache *hashCache) put(path string, info fs.FileInfo, state FileState, read time.Time) {
	if cache == nil || read.Sub(info.ModTime()) < 2*time.Second {
		return
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.seen == nil {
		cache.seen = map[string]hashed{}
	}
	cache.seen[path] = hashed{info.Size(), info.ModTime(), state}
}

// readState is a regular file's state, with the hash of each piece of a
// large one.
func readState(full string, info fs.FileInfo) (FileState, error) {
	file, err := os.Open(full)
	if err != nil {
		return FileState{}, err
	}
	defer file.Close()
	state := FileState{Mode: uint32(info.Mode().Perm())}
	whole := sha256.New()
	if info.Size() <= chunk {
		state.Size, err = io.Copy(whole, file)
	} else {
		for {
			piece := sha256.New()
			n, copyErr := io.CopyN(io.MultiWriter(whole, piece), file, chunk)
			if n > 0 {
				state.Size += n
				state.Parts = append(state.Parts, hex.EncodeToString(piece.Sum(nil)))
			}
			if copyErr != nil {
				if copyErr != io.EOF {
					err = copyErr
				}
				break
			}
		}
	}
	state.Hash = hex.EncodeToString(whole.Sum(nil))
	return state, err
}

func linkState(target string) FileState {
	sum := sha256.Sum256([]byte(target))
	return FileState{Hash: "link:" + hex.EncodeToString(sum[:]), Link: target}
}

const folderHash = "folder"

// takeInventory lists what a scope carries of the project in root. stop ends
// it early.
func takeInventory(root string, scope Scope, cache *hashCache, stop <-chan struct{}) (Inventory, error) {
	result := Inventory{Folder: root, Files: map[string]FileState{}, Worktrees: worktreesOf(root), Left: map[string]int64{}, Refused: map[string]string{}}
	places := layout{root, result.Worktrees, map[string]error{}}
	type found struct {
		name, full string
		info       fs.FileInfo
	}
	var regular []found
	seen := map[string]bool{}
	add := func(name string) error {
		if name == "" || seen[name] || !scope.carried(name, result.Worktrees) {
			return nil
		}
		seen[name] = true
		full, err := places.path(name)
		if err != nil {
			result.Refused[name] = "its name cannot be used on another device"
			return nil
		}
		info, err := os.Lstat(full)
		if errors.Is(err, os.ErrNotExist) {
			return nil // deleted, but still in Git's index, or just now
		}
		if err != nil {
			return err
		}
		switch {
		case info.Mode().IsRegular():
			regular = append(regular, found{name, full, info})
		case info.Mode()&fs.ModeSymlink != 0:
			if gitLink(name) {
				result.Refused[name] = "it is a link in the repository"
				return nil
			}
			target, err := os.Readlink(full)
			if err != nil {
				return err
			}
			result.Files[name] = linkState(target)
		case info.IsDir(): // empty, or it would not be named
			result.Files[name] = FileState{Hash: folderHash, Dir: true, Mode: uint32(info.Mode().Perm())}
		} // sockets, pipes: they belong to a running program
		return nil
	}

	trees := map[string]bool{} // the folders of worktrees: each is walked by itself
	for _, tree := range result.Worktrees {
		trees[realFolder(tree.Folder)] = true
	}
	// walk lists everything under folder, whose files are named from prefix.
	var walk func(folder, prefix string, git bool) error
	walk = func(folder, prefix string, git bool) error {
		empty := "" // the last folder, until something is found in it
		err := filepath.WalkDir(folder, func(full string, entry fs.DirEntry, err error) error {
			select {
			case <-stop:
				return errStopped
			default:
			}
			if full == folder && err == nil {
				return nil
			}
			rel, _ := filepath.Rel(folder, full)
			name := path.Join(prefix, filepath.ToSlash(rel))
			last := empty
			empty = ""
			if last != "" && last != name && !strings.HasPrefix(name, last+"/") {
				if err := add(last); err != nil {
					return err
				}
			}
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				result.Refused[name] = "it cannot be read"
				if entry != nil && entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !entry.IsDir() {
				return add(name)
			}
			if git {
				if name != ".git/worktrees" && !scope.carried(name+"/x", result.Worktrees) {
					return filepath.SkipDir
				}
				empty = name // without refs, however empty, it is no repository
				return nil
			}
			if name == ".git" && prefix == "" || name == transferFolder || len(trees) > 0 && trees[realFolder(full)] {
				return filepath.SkipDir
			}
			if rebuilt(name) || cacheFolder(full) {
				if size := folderSize(full); size > 0 {
					result.Left[name] = size
				}
				return filepath.SkipDir
			}
			if !scope.carried(name+"/x", result.Worktrees) && !scope.All {
				return filepath.SkipDir
			}
			empty = name
			return nil
		})
		if err == nil && empty != "" {
			err = add(empty)
		}
		return err
	}
	// checkout lists a checkout: all of it, or what Git sees.
	var checkout func(folder, prefix string) error
	checkout = func(folder, prefix string) error {
		if _, err := os.Lstat(filepath.Join(folder, ".git")); scope.All || err != nil {
			return walk(folder, prefix, false)
		}
		out, err := exec.Command("git", "-C", folder, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
		if err != nil {
			return walk(folder, prefix, false)
		}
		for _, name := range strings.Split(string(out), "\x00") {
			if name == "" {
				continue
			}
			full := filepath.Join(folder, filepath.FromSlash(name))
			// A repository in this one, or a submodule: Git names its folder.
			if info, err := os.Lstat(full); err == nil && info.IsDir() {
				name = strings.TrimSuffix(name, "/")
				if trees[realFolder(full)] || rebuilt(name) {
					continue
				}
				if info, err := os.Stat(filepath.Join(full, ".git")); err == nil {
					if info.IsDir() {
						err = walk(filepath.Join(full, ".git"), path.Join(prefix, name, ".git"), true)
					} else {
						err = add(path.Join(prefix, name, ".git"))
					}
					if err != nil {
						return err
					}
				}
				if err := checkout(full, path.Join(prefix, name)); err != nil {
					return err
				}
				continue
			}
			if err := add(path.Join(prefix, name)); err != nil {
				return err
			}
		}
		return nil
	}

	if hasRepository(root) {
		if err := walk(filepath.Join(root, ".git"), ".git", true); err != nil {
			return result, err
		}
	}
	if err := checkout(root, ""); err != nil {
		return result, err
	}
	for _, tree := range result.Worktrees {
		if slices.Contains(scope.Worktrees, tree.Name) {
			if err := checkout(tree.Folder, tree.Prefix); err != nil {
				return result, err
			}
		}
	}

	// Reading is what takes time: several files at once.
	sort.Slice(regular, func(i, j int) bool { return regular[i].info.Size() > regular[j].info.Size() })
	next := make(chan found)
	var mu sync.Mutex
	var problem error
	var workers sync.WaitGroup
	for range min(8, max(2, runtime.NumCPU())) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for file := range next {
				state, ok := cache.get(file.full, file.info)
				var err error
				if !ok {
					started := time.Now()
					if state, err = readState(file.full, file.info); err == nil {
						cache.put(file.full, file.info, state, started)
					}
				}
				state.Mode, state.Time = uint32(file.info.Mode().Perm()), file.info.ModTime().UnixNano()
				mu.Lock()
				switch {
				case err == nil:
					result.Files[file.name] = state
				case errors.Is(err, os.ErrNotExist): // just deleted
				case errors.Is(err, os.ErrPermission):
					result.Refused[file.name] = "it cannot be read"
				case problem == nil:
					problem = fmt.Errorf("%s: %w", file.name, err)
				}
				mu.Unlock()
			}
		}()
	}
feed:
	for _, file := range regular {
		select {
		case next <- file:
		case <-stop:
			mu.Lock()
			problem = errStopped
			mu.Unlock()
			break feed
		}
	}
	close(next)
	workers.Wait()
	return result, problem
}

var errStopped = errors.New("stopped")

// folderSize is how much the files of a folder take.
func folderSize(folder string) (total int64) {
	filepath.WalkDir(folder, func(_ string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			if info, err := entry.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}
