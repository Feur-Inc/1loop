// SPDX-License-Identifier: MPL-2.0

package projectsync

// The device a transfer goes to (transfer_types.go).

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/gitrepo"
)

func (local *Local) openTarget(ctx context.Context, opening Opening) (Opened, error) {
	result := Opened{Project: opening.Project, Scope: opening.Scope, Chats: map[string]ChatState{}, Modes: local.modes(), Names: runtime.GOOS,
		Inventory: Inventory{Files: map[string]FileState{}}, Accounts: local.Host.Accounts()}
	if err := local.Host.Ready(); err != nil {
		result.NotReady = err.Error()
	}
	root := ""
	if local.Bases != nil {
		root = local.Bases.Paired(opening.Between, opening.Folder)
	}
	if root != "" {
		found, err := local.Host.Find(root)
		if err != nil { // a folder that is no project of 1loop any more
			found = ""
		}
		root = found
	}
	if root == "" {
		found, err := local.Host.Find(opening.Project)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return Opened{}, err
		}
		root = found
	}
	if root == "" {
		folder, err := local.Host.Place(opening.Project, opening.Scratch)
		if err != nil {
			return Opened{}, err
		}
		root, result.New = folder, true
	}
	root = MainFolder(root)
	kept, err := local.opened(opening, root)
	if err != nil {
		return Opened{}, err
	}
	kept.mu.Lock()
	defer kept.mu.Unlock()
	if kept.State != stateOpen && kept.State != statePlacing {
		return Opened{}, ErrReturned
	}
	if !result.New {
		if result.Inventory, err = takeInventory(root, opening.Scope, local.Transfers.cache(root), ctx.Done()); err != nil {
			return Opened{}, err
		}
		if local.Bases != nil {
			base := local.Bases.Get(opening.Between, opening.Folder, opening.Between, root)
			result.Base = &base
		}
	}
	result.Inventory.Folder = root
	known := map[string]Stay{}
	here := local.Host.Passengers(nil, opening.Chats)
	trees := worktreesOf(root)
	for _, chat := range here {
		stay := chat.Stay
		if stay.Away != nil && stay.Away.Transfer == opening.ID {
			stay.Away = nil // stopped for this one (halt)
		}
		known[chat.ID] = stay
		result.Chats[chat.ID] = ChatState{Title: chat.Title, Revision: chat.revisionSince(result.Base), Size: chat.weight(), Running: chat.Running, Folder: seatFolder(root, trees, chat.Config.Workspace)}
	}
	if err := local.seed(ctx, kept, here, opening.Pieces); err != nil {
		return Opened{}, err
	}
	opening.Pieces = nil
	above := root
	for {
		if _, err := os.Stat(above); err == nil || filepath.Dir(above) == above {
			break
		}
		above = filepath.Dir(above)
	}
	result.Free = diskFree(above)
	blobs, _ := os.ReadDir(kept.blobs())
	for _, blob := range blobs {
		if !strings.HasPrefix(blob.Name(), ".") {
			result.Have = append(result.Have, blob.Name())
		}
	}
	return result, local.Transfers.change(kept, func() {
		if kept.State == stateOpen { // else those of the order are in place
			kept.Opening, kept.New, kept.Known = opening, result.New, known
		}
	})
}

// elsewhere is the folder of a chat that is in no folder of the project.
const elsewhere = "?"

// seatFolder is a folder of a project as Seat.Folder says it.
func seatFolder(root string, trees []Worktree, folder string) string {
	if folder == root {
		return ""
	}
	for _, tree := range trees {
		if tree.Folder == folder {
			return tree.Prefix
		}
	}
	return elsewhere
}

// revisionSince is a chat's revision, the one of base when it is as it came.
func (chat Chat) revisionSince(base *Base) string {
	revision := chat.Revision()
	if base != nil && revision != base.Chats[chat.ID] && len(chat.Todo.Snapshot()) == 0 {
		// It came without a task list, and may be stored with an empty one.
		if chat.Todo = nil; chat.Revision() == base.Chats[chat.ID] {
			return base.Chats[chat.ID]
		}
	}
	return revision
}

// Vacant says whether a project can go in folder: nothing is there but what
// an earlier transfer left on its way.
func Vacant(folder string) bool {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	return len(entries) == 0 || len(entries) == 1 && entries[0].Name() == transferFolder
}

// staging holds what arrived until it is all there; blobs, by hash.
func (kept *record) staging() string { return filepath.Join(kept.Root, transferFolder) }
func (kept *record) blobs() string   { return filepath.Join(kept.staging(), "blobs") }
func (kept *record) bench() string   { return filepath.Join(kept.staging(), kept.ID) }

// stage makes the folder where what arrives waits.
func (kept *record) stage() error {
	if err := os.MkdirAll(kept.blobs(), 0700); err != nil {
		return err
	}
	if ignore := filepath.Join(kept.staging(), ".gitignore"); !exists(ignore) {
		return os.WriteFile(ignore, []byte("*\n"), 0600)
	}
	return nil
}

// Put keeps the pieces of an archive, each only if it is what its name says.
func (local *Local) Put(ctx context.Context, id string, r io.Reader) ([]string, error) {
	kept, err := local.Transfers.get(id)
	if err != nil {
		return nil, err
	}
	if state, _ := local.Transfers.now(kept); kept.Leaves || state != stateOpen {
		return nil, ErrReturned
	}
	if err := kept.stage(); err != nil {
		return nil, err
	}
	var stored []string
	archive := tar.NewReader(r)
	for {
		if err := ctx.Err(); err != nil {
			return stored, err
		}
		entry, err := archive.Next()
		if err == io.EOF {
			return stored, nil
		}
		if err != nil {
			return stored, err
		}
		if entry.Typeflag != tar.TypeReg || entry.Size > chunk || !isHash(entry.Name) {
			return stored, fmt.Errorf("Invalid transfer")
		}
		ok, err := storeBlob(filepath.Join(kept.blobs(), entry.Name), entry.Name, archive)
		if err != nil {
			return stored, err
		}
		if ok { // else it changed on the source while it was read
			stored = append(stored, entry.Name)
		}
		kept.touch(local.Transfers)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func storeBlob(full, hash string, from io.Reader) (bool, error) {
	file, err := os.CreateTemp(filepath.Dir(full), ".part-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(file.Name())
	sum := sha256.New()
	_, err = io.Copy(io.MultiWriter(file, sum), from)
	if err == nil && flushEach {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil || hex.EncodeToString(sum.Sum(nil)) != hash {
		return false, err
	}
	return true, rename(file.Name(), full)
}

// pieces are the hashes an item is received by.
func (state FileState) pieces() []string {
	if state.Link != "" || state.Dir {
		return nil
	}
	if len(state.Parts) > 0 {
		return state.Parts
	}
	return []string{state.Hash}
}

// pieceSize is how long one of them is.
func (state FileState) pieceSize(part int) int64 {
	if part < len(state.Sizes) {
		return state.Sizes[part]
	}
	return min(chunk, state.Size-int64(part)*chunk)
}

// journal is an order being put in place, as written before it starts: after
// a cut, the target goes on from it.
type journal struct {
	Order   Order             `json:"order"`
	Trees   []Worktree        `json:"trees"` // of both devices, with their folder here
	Loose   map[string]string `json:"loose"` // the refs before it
	Refs    map[string]string `json:"refs"`
	Missing map[string]bool   `json:"missing"` // committedOnly, before it
	Stamp   string            `json:"stamp"`
	Skipped []string          `json:"skipped"`
}

// coming are the chats of an order that replace those here, or are new.
func (order Order) coming() []Seat {
	return slices.DeleteFunc(slices.Clone(order.Seats), func(seat Seat) bool { return seat.Same })
}

// stayed checks that the chats which did not come are as the source was told.
func (local *Local) stayed(kept *record, order Order) error {
	same := map[string]Seat{}
	for _, seat := range order.Seats {
		if seat.Same {
			same[seat.ID] = seat
		}
	}
	if len(same) == 0 {
		return nil
	}
	var base *Base
	if local.Bases != nil {
		found := local.Bases.Get(kept.Between, kept.Folder, kept.Between, kept.Root)
		base = &found
	}
	for _, chat := range local.Host.Passengers(nil, slices.Collect(maps.Keys(same))) {
		if !chat.Running && chat.revisionSince(base) == same[chat.ID].Revision {
			delete(same, chat.ID)
		}
	}
	for _, seat := range same {
		return fmt.Errorf("%w (“%s”)", ErrChanged, seat.Title)
	}
	return nil
}

// halt stops the chats at work here that are about to be replaced.
func (local *Local) halt(ctx context.Context, kept *record, seats []Seat) error {
	var working []string
	for _, chat := range local.Host.Passengers(nil, seatIDs(seats)) {
		if chat.Running {
			working = append(working, chat.ID)
		}
	}
	if len(working) == 0 {
		return nil
	}
	if err := local.Transfers.change(kept, func() { kept.Beside = append(kept.Beside, working...) }); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		busy, err := local.Host.Pause(kept.ID, kept.Device, working, PauseNow)
		if err != nil || len(busy) == 0 {
			return err
		}
		if pause(ctx, 100*time.Millisecond) != nil {
			return fmt.Errorf("“%s” is at work there and does not stop", busy[0])
		}
	}
}

// unhalt lets them go on: nothing came to replace them.
func (local *Local) unhalt(kept *record) {
	local.wake(kept.ID, kept.Beside, "this conversation was about to be replaced by the one of "+kept.Device+", which did not come")
}

// Commit puts the order in place, its chats asleep. Before it touches the
// project it has everything, ready to be renamed; from there on it only goes
// forward, after a restart too, unless a file refuses: then what was renamed
// is put back.
func (local *Local) Commit(ctx context.Context, id string, order Order) (placed Placed, err error) {
	kept, err := local.Transfers.get(id)
	if err != nil {
		return Placed{}, err
	}
	kept.mu.Lock()
	defer kept.mu.Unlock()
	switch kept.State {
	case statePlaced, stateStarted:
		return *kept.Placed, nil // asked again: the answer was lost
	case statePlacing:
		return local.place(kept)
	case stateOpen:
	default:
		return Placed{}, ErrReturned
	}
	defer func() {
		if err != nil && kept.State == stateOpen && !errors.Is(err, ErrChanged) && !errors.Is(err, ErrMissing) { // those are asked again
			local.unhalt(kept)
		}
	}()
	if err := local.stayed(kept, order); err != nil {
		return Placed{}, err
	}
	if err := local.halt(ctx, kept, order.coming()); err != nil {
		return Placed{}, err
	}
	if err := local.prepare(ctx, kept, order); err != nil {
		return Placed{}, err
	}
	if err := local.Transfers.change(kept, func() { kept.State = statePlacing }); err != nil {
		return Placed{}, err
	}
	return local.place(kept)
}

// prepare checks the order against what is here and makes each file ready to
// be renamed to its place. It changes nothing in the project.
func (local *Local) prepare(ctx context.Context, kept *record, order Order) (err error) {
	os.RemoveAll(kept.bench())
	defer func() {
		if err != nil {
			kept.reclaim(order)
		}
	}()
	if err := os.MkdirAll(filepath.Join(kept.bench(), "ready"), 0700); err != nil {
		return err
	}
	written := journal{Order: order, Trees: worktreesOf(kept.Root), Missing: committedOnly(kept.Root), Stamp: time.Now().Format("2006-01-02 15.04.05") + "-" + core.Identifier()[:8]}
	had := readRefs(kept.Root)
	written.Loose, written.Refs = had.loose, had.packed
	for _, tree := range order.Worktrees {
		if !validName(tree.Name) || strings.Contains(tree.Name, "/") {
			return fmt.Errorf("Invalid transfer")
		}
		if i := slices.IndexFunc(written.Trees, func(here Worktree) bool { return here.Name == tree.Name }); i >= 0 {
			if written.Trees[i].Prefix == tree.Prefix {
				continue
			}
			return fmt.Errorf("The worktree %q is in another folder of the project on this device", tree.Name)
		}
		folder, err := inside(kept.Root, tree.Prefix)
		if err != nil {
			return err
		}
		if info, err := os.Lstat(folder); err == nil && !info.IsDir() {
			return fmt.Errorf("%s is not a folder on this device", tree.Prefix)
		}
		written.Trees = append(written.Trees, Worktree{Name: tree.Name, Prefix: tree.Prefix, Folder: folder})
	}
	if err := order.links(); err != nil {
		return err
	}
	places := layout{kept.Root, written.Trees, map[string]error{}}
	check := func(name string) (string, error) {
		if !validName(name) || !kept.Scope.carried(name, written.Trees) {
			return "", fmt.Errorf("Invalid file in the transfer: %s", name)
		}
		return places.path(name)
	}
	names := slices.Clone(order.Plan.Delete)
	for _, item := range order.Files {
		names = append(names, item.Name)
	}
	cache := local.Transfers.cache(kept.Root)
	for _, name := range names {
		full, err := check(name)
		if err != nil {
			return err
		}
		if now := stateAt(full, cache); now != order.Plan.TargetHashes[name] {
			return fmt.Errorf("%w (%s)", ErrChanged, name)
		}
	}
	for _, name := range order.Plan.Conflicts {
		if _, err := check(name); err != nil {
			return err
		}
	}

	// Everything that has to be here, and how often each piece is used.
	uses := map[string]int{}
	items := slices.Clone(order.Files)
	for _, seat := range order.coming() {
		if !validName(seat.ID) || strings.Contains(seat.ID, "/") || seat.Session != nil && slices.ContainsFunc(seat.Files, func(file Item) bool {
			return !seat.Session.SessionFile(strings.TrimPrefix(file.Name, sessionsPrefix))
		}) {
			return fmt.Errorf("Invalid conversation in the transfer")
		}
		items = append(append(items, seat.Item), seat.Files...)
	}
	for _, item := range items {
		for _, piece := range item.pieces() {
			if !isHash(piece) {
				return fmt.Errorf("Invalid transfer")
			}
			if uses[piece] == 0 && !exists(filepath.Join(kept.blobs(), piece)) {
				return fmt.Errorf("%w (%s)", ErrMissing, item.Name)
			}
			uses[piece]++
		}
	}
	for i, item := range order.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		ready := filepath.Join(kept.bench(), "ready", strconv.Itoa(i))
		switch {
		case item.Dir:
			if err := os.Mkdir(ready, 0755); err != nil {
				return err
			}
		case item.Link != "":
			if linkState(item.Link).Hash != item.Hash {
				return fmt.Errorf("Invalid transfer")
			}
			if err := os.Symlink(filepath.FromSlash(item.Link), ready); err != nil {
				written.Skipped = append(written.Skipped, item.Name) // Windows, without the right to
			}
		default:
			if pieces := item.pieces(); len(pieces) == 1 && uses[pieces[0]] == 1 {
				if err := rename(filepath.Join(kept.blobs(), pieces[0]), ready); err != nil {
					return err
				}
			} else if ok, err := kept.store(ready, item.FileState); err != nil || !ok {
				return errors.Join(fmt.Errorf("%w (%s)", ErrMissing, item.Name), err)
			} else {
				for _, piece := range pieces {
					if uses[piece]--; uses[piece] == 0 {
						os.Remove(filepath.Join(kept.blobs(), piece)) // makes room for the next large one
					}
				}
			}
			os.Chmod(ready, fs.FileMode(item.Mode).Perm()|0600)
			if item.Time > 0 {
				at := time.Unix(0, item.Time)
				os.Chtimes(ready, at, at)
			}
		}
	}
	data, err := json.Marshal(written)
	if err != nil {
		return err
	}
	if err := core.WriteFileSafely(filepath.Join(kept.bench(), "order.json"), 0600, false, data); err != nil {
		return err
	}
	flushDisk()
	return nil
}

// links refuses an order that would write through a link it brings.
func (order Order) links() error {
	links := map[string]bool{}
	for _, item := range order.Files {
		if item.Link != "" {
			if gitLink(item.Name) {
				return fmt.Errorf("Invalid file in the transfer: %s", item.Name)
			}
			links[item.Name] = true
		}
	}
	if len(links) == 0 {
		return nil
	}
	through := func(name string) bool {
		for ; name != "."; name = path.Dir(name) {
			if links[name] {
				return true
			}
		}
		return false
	}
	for _, tree := range order.Worktrees {
		if through(path.Clean(tree.Prefix)) {
			return fmt.Errorf("Invalid worktree in the transfer: %s", tree.Name)
		}
	}
	for _, item := range order.Files {
		if through(path.Dir(item.Name)) {
			return fmt.Errorf("Invalid file in the transfer: %s", item.Name)
		}
	}
	return nil
}

// reclaim puts the pieces of an order given up back with those that arrived:
// the next try does not ask for them again. A file someone wrote to while it
// was in place is not what its name says any more.
func (kept *record) reclaim(order Order) {
	again := func(ready string, item Item) error {
		pieces := item.pieces()
		if len(pieces) == 1 {
			if hash, err := fileHash(ready); err != nil || hash != pieces[0] {
				return err
			}
			return rename(ready, filepath.Join(kept.blobs(), pieces[0]))
		}
		file, err := os.Open(ready)
		if err != nil {
			return err
		}
		defer file.Close()
		for _, piece := range pieces {
			if _, err := storeBlob(filepath.Join(kept.blobs(), piece), piece, io.LimitReader(file, chunk)); err != nil {
				return err // the disk is full: it is asked for again
			}
		}
		return nil
	}
	for i, item := range order.Files {
		if len(item.pieces()) > 0 && exists(kept.ready(i)) {
			again(kept.ready(i), item)
			os.Remove(kept.ready(i))
		}
	}
}

func validName(name string) bool {
	return name != "" && name != "." && path.Clean(name) == name && filepath.IsLocal(filepath.FromSlash(name)) && !strings.Contains(name, `\`)
}

// reader reads an item from its pieces. Close it, even when it was read: a
// file left open cannot be removed on Windows, nor its folder.
func (kept *record) reader(state FileState) io.ReadCloser {
	return &pieceReader{folder: kept.blobs(), pieces: state.pieces()}
}

// store writes an item whole from its pieces.
func (kept *record) store(full string, state FileState) (bool, error) {
	reader := kept.reader(state)
	defer reader.Close()
	return storeBlob(full, state.Hash, reader)
}

type pieceReader struct {
	folder string
	pieces []string
	file   *os.File
}

func (reader *pieceReader) Read(p []byte) (int, error) {
	for {
		if reader.file == nil {
			if len(reader.pieces) == 0 {
				return 0, io.EOF
			}
			file, err := os.Open(filepath.Join(reader.folder, reader.pieces[0]))
			if err != nil {
				return 0, err
			}
			reader.file, reader.pieces = file, reader.pieces[1:]
		}
		n, err := reader.file.Read(p)
		if err == io.EOF {
			reader.file.Close()
			reader.file = nil
			if n == 0 {
				continue
			}
			err = nil
		}
		return n, err
	}
}

func (reader *pieceReader) Close() error {
	if reader.file == nil {
		return nil
	}
	return reader.file.Close()
}

// stateAt is the hash of what is at a path: "" for nothing, or for a folder
// with something in it, whose files count one by one.
func stateAt(full string, cache *hashCache) string {
	info, err := os.Lstat(full)
	switch {
	case err != nil:
		return ""
	case info.Mode()&fs.ModeSymlink != 0:
		target, _ := os.Readlink(full)
		return linkState(target).Hash
	case info.IsDir():
		if entries, _ := os.ReadDir(full); len(entries) > 0 {
			return ""
		}
		return folderHash
	}
	if known, ok := cache.get(full, info); ok {
		return known.Hash
	}
	hash, err := fileHash(full)
	if err != nil {
		return "unreadable"
	}
	return hash
}

// moveTo is moveFile in a folder made for it.
func moveTo(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0755); err != nil {
		return err
	}
	return moveFile(from, to)
}

// rename is os.Rename, asked again while an antivirus or an indexer holds the
// file on Windows: they let go soon.
func rename(from, to string) error {
	err := os.Rename(from, to)
	for wait := 50 * time.Millisecond; err != nil && runtime.GOOS == "windows" && wait < 2*time.Second; wait *= 2 {
		time.Sleep(wait)
		err = os.Rename(from, to)
	}
	return err
}

// moveFile renames a file; to another disk (a worktree may be on one), it
// copies it.
func moveFile(from, to string) error {
	err := rename(from, to)
	if err == nil {
		return nil
	}
	info, statErr := os.Lstat(from)
	if statErr != nil || !info.Mode().IsRegular() || exists(to) {
		return err
	}
	in, openErr := os.Open(from)
	if openErr != nil {
		return err
	}
	copyErr := writeFile(to, in, info.Mode().Perm())
	in.Close()
	if copyErr != nil {
		return err
	}
	os.Chtimes(to, info.ModTime(), info.ModTime())
	return os.Remove(from)
}

// place applies the written order. Each step is skipped when it was done
// before a cut.
func (local *Local) place(kept *record) (Placed, error) {
	var written journal
	data, err := os.ReadFile(filepath.Join(kept.bench(), "order.json"))
	if err == nil {
		err = json.Unmarshal(data, &written)
	}
	if err != nil {
		return Placed{}, err
	}
	order := written.Order
	placed := Placed{Folder: kept.Root, Chats: map[string]string{}, Skipped: written.Skipped}
	placed.Conflicts, err = kept.install(written)
	if err != nil {
		if undoErr := kept.undo(written); undoErr != nil {
			return Placed{}, errors.Join(err, undoErr) // it goes forward the next time
		}
		kept.reclaim(order)
		local.Transfers.change(kept, func() { kept.State = stateOpen })
		return Placed{}, fmt.Errorf("Nothing was changed on the other device: %w", err)
	}
	for _, tree := range written.Trees {
		if slices.ContainsFunc(order.Worktrees, func(other Worktree) bool { return other.Name == tree.Name }) {
			if err := linkWorktree(kept.Root, tree); err != nil {
				return Placed{}, err
			}
		}
	}
	if hasRepository(kept.Root) {
		if len(order.Worktrees) > 0 {
			if err := gitrepo.Exclude(filepath.Join(kept.Root, ".git")); err != nil {
				return Placed{}, err
			}
		}
		head := header{From: kept.Device, RefBases: order.Plan.RefBases, PackedRefs: order.Packed, overwrites: true}
		branches, err := settleRefs(kept.Root, gitRefs{written.Loose, written.Refs}, head, slices.Contains(order.Plan.Conflicts, ".git/packed-refs"), written.Stamp)
		if err != nil {
			return Placed{}, err
		}
		for _, branch := range branches {
			placed.Conflicts = append(placed.Conflicts, "Git "+branch)
		}
		if !kept.Scope.All && slices.ContainsFunc(order.Files, func(item Item) bool { return item.Name == ".git/index" }) {
			restoreCommitted(kept.Root, written.Missing)
		}
	}

	arrivals, err := local.arrivals(kept, written, placed.Chats)
	if err != nil {
		return Placed{}, err
	}
	if !kept.Scratch {
		if err := local.Host.Register(kept.Root, written.Trees, order.Settings); err != nil {
			return Placed{}, err
		}
	}
	if err := local.Host.Arrive(arrivals); err != nil {
		return Placed{}, err
	}
	// The ones that are the same already: no other device goes on from them now.
	same := map[string]Stay{}
	for id, stay := range kept.Known {
		if stay.Twin != nil && slices.ContainsFunc(order.Seats, func(seat Seat) bool { return seat.Same && seat.ID == id }) {
			same[id] = Stay{}
		}
	}
	if len(same) > 0 {
		if err := local.Host.Mark(same); err != nil {
			return Placed{}, err
		}
	}
	if local.Bases != nil {
		if err := local.Bases.Put(kept.Between, kept.Folder, kept.Between, kept.Root, order.Base); err != nil {
			return Placed{}, err
		}
	}
	flushDisk()
	if err := local.Transfers.change(kept, func() {
		kept.State, kept.Placed, kept.Seats = statePlaced, &placed, nil
		for _, id := range placed.Chats {
			kept.Seats = append(kept.Seats, id)
		}
	}); err != nil {
		return Placed{}, err
	}
	// What was replaced or removed here goes to the trash.
	trash := filepath.Join(TrashDir(), written.Stamp, filepath.Base(kept.Root))
	pruneTrash(TrashDir(), time.Now())
	old := filepath.Join(kept.bench(), "old")
	filepath.WalkDir(old, func(full string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			rel, _ := filepath.Rel(old, full)
			os.MkdirAll(filepath.Dir(filepath.Join(trash, rel)), 0700)
			moveFile(full, filepath.Join(trash, rel))
		}
		return nil
	})
	removeAll(kept.staging())
	return placed, nil
}

// aside is where this device's version of a file goes when the source's takes
// its place: on its way to the trash, but for a branch that moved here too. It
// stays under another name (kept), for its commits not to be lost.
func (kept *record) aside(name, full, stamp string) (to string, both bool, err error) {
	if ref := refConflict(name, refSuffix(kept.Device, stamp)); ref != "" {
		to, err = inside(kept.Root, ref)
		return to, true, err
	}
	return kept.old(name), false, nil
}

// old is where what was replaced or removed waits for the trash. A folder that
// gives its place to a file has its own, as its files may be there by name.
func (kept *record) old(name string) string {
	return filepath.Join(kept.bench(), "old", filepath.FromSlash(name))
}

func (kept *record) ready(i int) string {
	return filepath.Join(kept.bench(), "ready", strconv.Itoa(i))
}

// install renames the files into place: what was done before a cut is seen
// on the disk and skipped. It says which versions of this device were kept
// aside.
func (kept *record) install(written journal) (conflicts []string, err error) {
	order, places := written.Order, layout{kept.Root, written.Trees, nil}
	aside := func(name, full string) error {
		to, both, err := kept.aside(name, full, written.Stamp)
		if err != nil {
			return err
		}
		if both {
			conflicts = append(conflicts, path.Join(path.Dir(name), filepath.Base(to)))
		}
		return moveTo(full, to)
	}

	for _, name := range order.Plan.Delete {
		full, err := places.path(name)
		if err != nil {
			return nil, err
		}
		if !exists(full) || stateAt(full, nil) != order.Plan.TargetHashes[name] {
			continue // before the cut
		}
		if err := moveTo(full, kept.old(name)); err != nil {
			return nil, err
		}
		for _, parent := range places.above(name, full) {
			if os.Remove(parent) != nil { // it has something else
				break
			}
		}
	}
	twice, skipped := map[string]bool{}, map[string]bool{}
	for _, name := range order.Plan.Conflicts {
		twice[name] = true
	}
	for _, name := range written.Skipped {
		skipped[name] = true
	}
	for i, item := range order.Files {
		if skipped[item.Name] {
			continue
		}
		ready := kept.ready(i)
		full, err := places.path(item.Name)
		if err != nil {
			return nil, err
		}
		if !exists(ready) {
			if !exists(full) {
				return nil, fmt.Errorf("%s was lost", item.Name)
			}
			if twice[item.Name] { // before the cut
				if to, both, err := kept.aside(item.Name, full, written.Stamp); err == nil && both {
					conflicts = append(conflicts, path.Join(path.Dir(item.Name), filepath.Base(to)))
				}
			}
			continue
		}
		// A file of this device where the source has a folder.
		for name, parent := range places.above(item.Name, full) {
			if info, err := os.Lstat(parent); err == nil {
				if !info.IsDir() {
					if err := aside(name, parent); err != nil {
						return nil, err
					}
				}
				break
			}
		}
		if info, err := os.Lstat(full); err == nil {
			switch {
			case item.Dir && info.IsDir():
				continue
			case info.IsDir():
				err = moveTo(full, kept.old(item.Name+wholeFolder))
			case twice[item.Name]:
				err = aside(item.Name, full)
			default:
				err = moveTo(full, kept.old(item.Name))
			}
			if err != nil {
				return nil, err
			}
		}
		if err := moveTo(ready, full); err != nil {
			return nil, err
		}
	}
	return conflicts, nil
}

// undo takes back what install did, before a cut too: where each file is
// says it.
func (kept *record) undo(written journal) error {
	order, places := written.Order, layout{kept.Root, written.Trees, nil}
	// back returns this device's version to its place.
	back := func(name, full string) error {
		if exists(full) {
			return nil
		}
		if to, both, err := kept.aside(name, full, written.Stamp); err == nil && both && exists(to) {
			return moveTo(to, full)
		}
		if old := kept.old(name + wholeFolder); exists(old) {
			return moveTo(old, full)
		}
		if old := kept.old(name); exists(old) {
			return moveTo(old, full)
		}
		return nil
	}
	folders := map[string]string{} // that files of the order are in
	for i, item := range slices.Backward(order.Files) {
		full, err := places.path(item.Name)
		if err != nil {
			return err
		}
		if ready := kept.ready(i); !exists(ready) && exists(full) && !slices.Contains(written.Skipped, item.Name) {
			if item.Dir {
				os.Remove(full) // unless something is in it since
				err = os.Mkdir(ready, 0755)
			} else if !strings.HasPrefix(item.Name, ".git/") && stateAt(full, nil) != item.Hash { // written to since: kept
				err = moveFile(full, conflictName(full, "both", written.Stamp))
			} else {
				err = moveFile(full, ready)
			}
			if err != nil {
				return err
			}
		}
		if err := back(item.Name, full); err != nil {
			return err
		}
		for name, parent := range places.above(item.Name, full) {
			if folders[name] != "" {
				break
			}
			folders[name] = parent
		}
	}
	// A file that gave its place to a folder.
	for name, full := range folders {
		file := false
		if info, err := os.Lstat(kept.old(name)); err == nil {
			file = !info.IsDir() // else it only leads to files that were under it
		}
		if to, both, err := kept.aside(name, full, written.Stamp); err == nil && both {
			file = file || exists(to)
		}
		if file && removeEmpty(full) {
			if err := back(name, full); err != nil {
				return err
			}
		}
	}
	for _, name := range order.Plan.Delete {
		full, err := places.path(name)
		if err == nil {
			err = back(name, full)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// wholeFolder ends the name of a folder moved with what is in it.
const wholeFolder = " (folder)"

// removeEmpty removes a folder if there are only folders in it.
func removeEmpty(folder string) bool {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	for _, entry := range entries {
		if !entry.IsDir() || !removeEmpty(filepath.Join(folder, entry.Name())) {
			return false
		}
	}
	return os.Remove(folder) == nil
}

func seatIDs(seats []Seat) []string {
	ids := make([]string, 0, len(seats))
	for _, seat := range seats {
		ids = append(ids, seat.ID)
	}
	return ids
}

// linkWorktree tells a worktree and its repository where the other is.
func linkWorktree(root string, tree Worktree) error {
	admin := filepath.Join(root, ".git", "worktrees", tree.Name)
	if !exists(admin) {
		return nil
	}
	if err := os.MkdirAll(tree.Folder, 0755); err != nil {
		return err
	}
	if err := core.WriteFileSafely(filepath.Join(tree.Folder, ".git"), 0644, false, []byte("gitdir: "+filepath.ToSlash(admin)+"\n")); err != nil {
		return err
	}
	return core.WriteFileSafely(filepath.Join(admin, "gitdir"), 0644, false, []byte(filepath.ToSlash(filepath.Join(tree.Folder, ".git"))+"\n"))
}

// arrivals are the order's chats, their session in place. ids is filled with
// their identity here.
func (local *Local) arrivals(kept *record, written journal, ids map[string]string) ([]Arrival, error) {
	for _, seat := range written.Order.Seats {
		ids[seat.ID] = seat.ID
	}
	seats := written.Order.coming()
	here := map[string]Chat{}
	for _, chat := range local.Host.Passengers(nil, seatIDs(seats)) {
		here[chat.ID] = chat.Chat
	}
	var arrivals []Arrival
	for _, seat := range seats {
		reader := kept.reader(seat.Item.FileState)
		chat, err := readWhole(reader)
		reader.Close()
		if err != nil {
			return nil, fmt.Errorf("“%s”: %w", seat.Title, err)
		}
		if chat.ID != seat.ID {
			return nil, fmt.Errorf("Invalid conversation in the transfer")
		}
		chat = chat.Portable()
		if was, known := here[chat.ID]; known {
			if chat.partial() && !was.partial() {
				left := len(chat.Items)
				if chat = chat.joined(was); seat.Session != nil {
					seat.Session.Mark += len(chat.Items) - left
				}
			}
			if !chat.holds(was) { // what was said here since goes to the trash too
				if err := keepChat(was, kept.old("1loop chats/"+chat.ID+".json")); err != nil {
					return nil, err
				}
			}
		}
		if chat.Subchat != nil && ids[chat.Subchat.Parent] != "" {
			link := *chat.Subchat
			link.Parent = ids[link.Parent]
			chat.Subchat = &link
		}
		arrival := Arrival{Chat: chat, Folder: kept.Root, Scratch: kept.Scratch,
			Away: &Away{Transfer: kept.ID, Device: kept.Device, State: Arriving, Working: seat.Working, Queue: seat.Queue, Cut: seat.Cut, Goal: seat.Goal}}
		for _, id := range seat.ReportTo {
			if ids[id] != "" {
				arrival.Away.ReportTo = append(arrival.Away.ReportTo, ids[id])
			}
		}
		for _, tree := range written.Trees {
			if seat.Folder != "" && tree.Prefix == seat.Folder {
				arrival.Folder = tree.Folder
			}
		}
		if folder := local.Host.SessionFolder(seat.Session, arrival.Folder); seat.Session != nil && folder != "" {
			for _, file := range seat.Files {
				full := filepath.Join(folder, filepath.FromSlash(strings.TrimPrefix(file.Name, sessionsPrefix)))
				if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
					return nil, err
				}
				if ok, err := kept.store(full, file.FileState); err != nil || !ok {
					return nil, errors.Join(fmt.Errorf("%w (%s)", ErrMissing, file.Name), err)
				}
			}
			arrival.Session = seat.Session
		}
		arrivals = append(arrivals, arrival)
	}
	return arrivals, nil
}

// keepChat writes a chat that is replaced, unless that was done before a cut.
func keepChat(chat Chat, full string) error {
	if exists(full) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(full, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	return errors.Join(chat.Portable().writeWhole(file), file.Close())
}

// Verify reads the files again and says which are not what was expected.
func (local *Local) Verify(ctx context.Context, id string, expected map[string]string) ([]string, error) {
	kept, err := local.Transfers.get(id)
	if err != nil {
		return nil, err
	}
	kept.mu.Lock()
	defer kept.mu.Unlock()
	if kept.State != statePlaced && kept.State != stateStarted {
		return nil, ErrReturned
	}
	now, err := takeInventory(kept.Root, kept.Scope, nil, ctx.Done())
	if err != nil {
		return nil, err
	}
	var wrong []string
	for name, hash := range expected {
		if now.Files[name].Hash == hash {
			continue
		}
		if hash == folderHash { // it may have files here
			if full, err := (layout{kept.Root, now.Worktrees, nil}).path(name); err == nil {
				if info, err := os.Stat(full); err == nil && info.IsDir() {
					continue
				}
			}
		}
		wrong = append(wrong, name)
	}
	slices.Sort(wrong)
	return wrong, nil
}

// Start lets the chats that came go on here: the other device let them go.
func (local *Local) Start(_ context.Context, id string) error {
	kept, err := local.Transfers.get(id)
	if err != nil {
		return err
	}
	kept.mu.Lock()
	defer kept.mu.Unlock()
	switch kept.State {
	case stateStarted:
		return nil
	case statePlaced:
	default:
		return ErrReturned
	}
	if err := local.start(kept); err != nil {
		return err
	}
	return local.Transfers.change(kept, func() { kept.State = stateStarted })
}

// start lets go on the chats that are still asleep.
func (local *Local) start(kept *record) error {
	for _, chat := range local.Host.Passengers(nil, kept.Seats) {
		if chat.Away == nil || chat.Away.Transfer != kept.ID || chat.Away.State != Arriving {
			continue
		}
		if err := local.Host.Resume(chat.ID, kept.welcome); err != nil {
			return err
		}
	}
	return nil
}

// welcome is what an agent is told when it goes on here.
func (kept *record) welcome(away Away) agent.Message {
	return agent.TransferredMessage(kept.Device, kept.Scope.All, away.Cut)
}

// Drop gives up a transfer that did not leave the source: what was put in
// place of a new project goes, the changes to a known one stay as a copy.
func (local *Local) Drop(_ context.Context, id string, forget bool) error {
	kept, err := local.Transfers.get(id)
	if err != nil {
		if errors.Is(err, errUnknown) {
			return nil
		}
		return err
	}
	kept.mu.Lock()
	defer kept.mu.Unlock()
	switch kept.State {
	case stateStarted:
		return fmt.Errorf("The work already goes on on the other device")
	case stateDropped:
		return nil
	case statePlacing:
		if _, err := local.place(kept); err != nil && kept.State == statePlacing {
			return err
		}
	}
	if kept.State == statePlaced {
		var fresh []string
		back := map[string]Stay{}
		for _, chat := range local.Host.Passengers(nil, kept.Seats) {
			if stay, known := kept.Known[chat.ID]; known {
				back[chat.ID] = stay
			} else {
				fresh = append(fresh, chat.ID)
			}
		}
		if err := local.Host.Mark(back); err != nil {
			return err
		}
		// A project that was made for it goes, unless it is used since.
		folder, fromHere := "", false
		for _, chat := range local.Host.Passengers(foldersOf(kept.Root, worktreesOf(kept.Root)), nil) {
			fromHere = fromHere || !slices.Contains(kept.Seats, chat.ID)
		}
		if kept.New && !fromHere {
			folder = kept.Root
		}
		if err := local.Host.Forget(folder, worktreesOf(kept.Root), fresh); err != nil {
			return err
		}
		if folder != "" {
			if err := removeAll(folder); err != nil {
				return err
			}
			if local.Bases != nil {
				if err := local.Bases.Delete(kept.Between, kept.Folder, kept.Between, folder); err != nil {
					return err
				}
			}
		}
	}
	local.unhalt(kept)
	if forget {
		removeAll(kept.staging())
		if kept.New {
			os.Remove(kept.Root) // only if it is empty
		}
	}
	return local.Transfers.change(kept, func() { kept.State = stateDropped })
}
