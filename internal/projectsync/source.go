// SPDX-License-Identifier: MPL-2.0

package projectsync

// The device a transfer leaves (transfer_types.go).

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"1loop/internal/agent"
	"1loop/internal/core"
)

// leaseLimit is how long the agents stay paused without news of the device
// that leads the transfer, when it is not this one.
var leaseLimit = 2 * time.Minute

// transferID names folders too.
var transferID = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)

// Open starts a transfer on this side, or reads the project again for one
// already started.
func (local *Local) Open(ctx context.Context, opening Opening) (Opened, error) {
	if local.Host == nil || local.Transfers == nil {
		return Opened{}, fmt.Errorf("Transfers are not available here")
	}
	if !transferID.MatchString(opening.ID) {
		return Opened{}, fmt.Errorf("Invalid transfer")
	}
	if opening.Leaves {
		return local.openSource(ctx, opening)
	}
	return local.openTarget(ctx, opening)
}

// opened is the transfer's record, made the first time.
func (local *Local) opened(opening Opening, root string) (*record, error) {
	store := local.Transfers
	store.mu.Lock()
	defer store.mu.Unlock()
	store.loadLocked()
	for id, other := range store.records {
		if id != opening.ID && other.Root == root && (other.State == stateHeld || other.State == statePlacing) {
			return nil, errBusy
		}
	}
	kept := store.records[opening.ID]
	if kept == nil {
		kept = &record{Opening: opening, State: stateOpen, Root: root, At: time.Now()}
		store.records[opening.ID] = kept
		if err := store.saveLocked(); err != nil {
			return nil, err
		}
	}
	if kept.Root != root || kept.Leaves != opening.Leaves {
		return nil, fmt.Errorf("Invalid transfer")
	}
	kept.touched = time.Now()
	return kept, nil
}

func foldersOf(root string, trees []Worktree) []string {
	folders := []string{root}
	for _, tree := range trees {
		folders = append(folders, tree.Folder)
	}
	return folders
}

func (local *Local) openSource(ctx context.Context, opening Opening) (Opened, error) {
	folder, err := local.Host.Find(opening.Project)
	if err != nil {
		return Opened{}, err
	}
	root := MainFolder(folder)
	if local.Host.Scratch(root) { // the chat and its folder are one
		opening.Chats, opening.Scope.All = nil, true
	}
	trees := worktreesOf(root)
	all := local.Host.Passengers(foldersOf(root, trees), nil)
	chosen, err := choose(all, opening.Chats)
	if err != nil {
		return Opened{}, err
	}
	if opening.Chats == nil { // those already on another device are not here to leave
		chosen = slices.DeleteFunc(slices.Clone(chosen), func(chat Passenger) bool { return chat.Away != nil && chat.Away.State == Gone })
	}
	scope := Scope{All: opening.Scope.All}
	for _, tree := range trees {
		if opening.Chats == nil || slices.ContainsFunc(chosen, func(chat Passenger) bool { return chat.Config.Workspace == tree.Folder }) {
			scope.Worktrees = append(scope.Worktrees, tree.Name)
		}
	}
	for _, chat := range chosen {
		if chat.Away != nil && chat.Away.State == Gone {
			return Opened{}, fmt.Errorf("“%s” is on %s", chat.Title, chat.Away.Device)
		}
		if chat.Away != nil && chat.Away.Transfer != opening.ID {
			return Opened{}, errBusy
		}
		if chat.Problem != "" {
			return Opened{}, fmt.Errorf("“%s” cannot be transferred: %s", chat.Title, chat.Problem)
		}
	}
	if !opening.Keep && opening.Chats == nil {
		if err := local.removable(root, trees); err != nil {
			return Opened{}, err
		}
	}
	kept, err := local.opened(opening, root)
	if err != nil {
		return Opened{}, err
	}
	kept.mu.Lock()
	defer kept.mu.Unlock()
	if kept.State != stateOpen {
		return Opened{}, ErrReturned
	}
	inventory, err := local.inventory(ctx, root, scope)
	if err != nil {
		return Opened{}, err
	}
	result := Opened{Project: filepath.Base(root), Inventory: inventory, Scope: scope, Chats: map[string]ChatState{}, Modes: local.modes(), Scratch: local.Host.Scratch(root)}
	err = local.Transfers.change(kept, func() {
		kept.Opening = opening // what is asked may have changed since a preview
		kept.Scope, kept.Seats = scope, nil
		for _, chat := range chosen {
			kept.Seats = append(kept.Seats, chat.ID)
		}
	})
	for _, chat := range chosen {
		state := ChatState{Title: chat.Title, Revision: chat.Revision(), Size: chat.weight(), Part: chat.partial()}
		if state.Size >= LargeChat {
			recent, _ := chat.recent("")
			state.Recent = recent.weight()
		}
		result.Chats[chat.ID] = state
	}
	for _, chat := range all {
		if chat.Running {
			result.Working = append(result.Working, chat.Title)
		}
	}
	return result, err
}

// removable says why a project cannot be deleted here with its worktrees.
func (local *Local) removable(root string, trees []Worktree) error {
	for _, folder := range foldersOf(root, trees) {
		if err := local.Host.Removable(folder); err != nil && (folder == root || !errors.Is(err, os.ErrNotExist)) {
			return err
		}
	}
	return nil
}

// choose picks the asked chats and the subchats under them, or all of them.
func choose(all []Passenger, ids []string) ([]Passenger, error) {
	if ids == nil {
		return all, nil
	}
	wanted := map[string]bool{}
	for _, id := range ids {
		if !slices.ContainsFunc(all, func(chat Passenger) bool { return chat.ID == id }) {
			return nil, fmt.Errorf("This conversation is not in the project any more")
		}
		wanted[id] = true
	}
	for range agent.MaxSubchatDepth + 1 {
		for _, chat := range all {
			if chat.Subchat != nil && wanted[chat.Subchat.Parent] {
				wanted[chat.ID] = true
			}
		}
	}
	var chosen []Passenger
	for _, chat := range all {
		if wanted[chat.ID] {
			chosen = append(chosen, chat)
		}
	}
	return chosen, nil
}

// Fetch writes the wanted pieces as an archive, each named by its hash. One
// that is no longer there is left out: the project is read again later.
func (local *Local) Fetch(ctx context.Context, id string, wants []Want, w io.Writer) error {
	kept, err := local.Transfers.get(id)
	if err != nil {
		return err
	}
	state, scope := local.Transfers.now(kept)
	if !kept.Leaves || state != stateOpen && state != stateHeld {
		return ErrReturned
	}
	trees := worktreesOf(kept.Root)
	places := layout{kept.Root, trees, nil}
	archive := tar.NewWriter(w)
	buffer := make([]byte, 0, 64<<10)
	for _, want := range wants {
		if err := ctx.Err(); err != nil {
			return err
		}
		if want.Size < 0 || want.Size > chunk || want.Offset < 0 {
			return fmt.Errorf("Invalid request")
		}
		var full string
		if name, ok := strings.CutPrefix(want.Name, filesPrefix); ok {
			if !scope.carried(name, trees) {
				return fmt.Errorf("Invalid request")
			}
			if full, err = places.path(name); err != nil {
				return err
			}
		} else {
			kept.mu.Lock()
			full = kept.paths[want.Name]
			kept.mu.Unlock()
		}
		if full == "" {
			return fmt.Errorf("Invalid request")
		}
		if int64(cap(buffer)) < want.Size {
			buffer = make([]byte, want.Size)
		}
		buffer = buffer[:want.Size]
		if !readPiece(full, want.Offset, buffer) {
			continue
		}
		if err := archive.WriteHeader(&tar.Header{Name: want.Hash, Size: want.Size, Mode: 0600, Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		if _, err := archive.Write(buffer); err != nil {
			return err
		}
		kept.touch(local.Transfers)
	}
	return archive.Close()
}

func (kept *record) touch(store *Transfers) {
	store.mu.Lock()
	kept.touched = time.Now()
	store.mu.Unlock()
}

func readPiece(full string, offset int64, into []byte) bool {
	info, err := os.Lstat(full)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	file, err := os.Open(full)
	if err != nil {
		return false
	}
	defer file.Close()
	_, err = io.ReadFull(io.NewSectionReader(file, offset, int64(len(into))), into)
	return err == nil
}

// inventory is takeInventory of what is about to leave. Without modes here,
// a file has the one it came with: a script still runs once it is back.
func (local *Local) inventory(ctx context.Context, root string, scope Scope) (Inventory, error) {
	inventory, err := takeInventory(root, scope, local.Transfers.cache(root), ctx.Done())
	if err != nil || local.modes() {
		return inventory, err
	}
	var runs map[string]bool
	if local.Bases != nil {
		runs = local.Bases.Runs(root)
	}
	for name, state := range inventory.Files {
		if state.Link != "" || state.Dir {
			continue
		}
		if state.Mode = 0644; runs[name] {
			state.Mode = 0755
		}
		inventory.Files[name] = state
	}
	return inventory, nil
}

// Hold pauses the agents of the project: those that leave, and the others at
// work in the same folder while its last files are read. It is asked again
// until none is busy.
func (local *Local) Hold(_ context.Context, id string, now bool) ([]string, error) {
	kept, err := local.Transfers.get(id)
	if err != nil {
		return nil, err
	}
	kept.mu.Lock()
	defer kept.mu.Unlock()
	if !kept.Leaves || kept.State != stateOpen && kept.State != stateHeld {
		return nil, ErrReturned
	}
	how := PauseStep
	if now {
		how = PauseNow
	}
	all := local.Host.Passengers(foldersOf(kept.Root, worktreesOf(kept.Root)), nil)
	var beside []string
	for _, chat := range all {
		if chat.Running && !slices.Contains(kept.Seats, chat.ID) && !slices.Contains(kept.Beside, chat.ID) {
			beside = append(beside, chat.ID)
		}
	}
	if kept.State == stateOpen || len(beside) > 0 {
		if err := local.Transfers.change(kept, func() {
			kept.State, kept.Beside = stateHeld, append(kept.Beside, beside...)
		}); err != nil {
			return nil, err
		}
	}
	if kept.Remote && !kept.watched {
		kept.watched = true
		go local.watch(id)
	}
	busy, err := local.Host.Pause(id, kept.Device, kept.Seats, how)
	if err != nil {
		return nil, err
	}
	others, err := local.Host.Pause(id, kept.Device, kept.Beside, PauseBeside)
	if now { // what they still write is seen when it arrives (Commit)
		others = nil
	}
	return append(busy, others...), err
}

// watch lets the agents go on here when the leading device is not heard of.
func (local *Local) watch(id string) {
	for {
		time.Sleep(leaseLimit / 8)
		store := local.Transfers
		store.mu.Lock()
		kept := store.records[id]
		waiting := kept != nil && kept.State == stateHeld
		late := waiting && time.Since(kept.touched) > leaseLimit
		store.mu.Unlock()
		if !waiting {
			return
		}
		if late {
			local.giveBack(id, "the other device was not heard of any more", true)
			return
		}
	}
}

// Pack lists all that travels, now that no agent works: the files as they
// are, the chats and their sessions.
func (local *Local) Pack(ctx context.Context, id string, accounts []agent.TravelAccount, there map[string]ChatState) (Packed, error) {
	kept, err := local.Transfers.get(id)
	if err != nil {
		return Packed{}, err
	}
	kept.mu.Lock()
	defer kept.mu.Unlock()
	if kept.State != stateHeld {
		return Packed{}, ErrReturned
	}
	inventory, err := local.inventory(ctx, kept.Root, kept.Scope)
	if err != nil {
		return Packed{}, err
	}
	packed := Packed{Inventory: inventory, Packed: readRefs(kept.Root).onlyPacked(), Scope: kept.Scope, Modes: local.modes(), Scratch: local.Host.Scratch(kept.Root)}
	packed.Settings = local.Host.SettingsOf(kept.Root, kept.Seats)
	if !kept.Scope.All {
		packed.Settings.Env = nil
	}
	if kept.Opening.Chats != nil { // the project is not what moves
		packed.Settings.onlyChats()
	}
	folder := local.spool(id)
	if err := os.MkdirAll(folder, 0700); err != nil {
		return Packed{}, err
	}
	paths := map[string]string{}
	var cut []string
	for _, chat := range local.Host.Passengers(nil, kept.Seats) {
		if chat.Away == nil || chat.Away.Transfer != id {
			return Packed{}, ErrReturned
		}
		seat, older, err := local.seat(chat, kept, inventory.Worktrees, folder, accounts, there, paths)
		if err != nil {
			return Packed{}, fmt.Errorf("“%s”: %w", chat.Title, err)
		}
		if older {
			cut = append(cut, chat.ID)
		}
		packed.Seats = append(packed.Seats, seat)
	}
	kept.paths = paths
	return packed, local.Transfers.change(kept, func() {
		kept.Files, kept.Worktrees, kept.Cut = map[string]string{}, nil, cut
		for name, state := range inventory.Files {
			kept.Files[name] = state.Hash
		}
		for _, tree := range inventory.Worktrees {
			if slices.Contains(kept.Scope.Worktrees, tree.Name) {
				kept.Worktrees = append(kept.Worktrees, tree)
			}
		}
	})
}

// spool is where the chats that leave are written, to be sent.
func (local *Local) spool(id string) string {
	return filepath.Join(filepath.Dir(local.Transfers.Path), "transfers", id)
}

// seat is a chat that leaves, written to be sent unless it is there already
// with nothing to do. older says that only its recent part is.
func (local *Local) seat(chat Passenger, kept *record, trees []Worktree, folder string, accounts []agent.TravelAccount, there map[string]ChatState, paths map[string]string) (seat Seat, older bool, err error) {
	seat = Seat{ID: chat.ID, Title: chat.Title, Working: chat.Away.Working, Queue: chat.Away.Queue, Cut: chat.Away.Cut, Goal: chat.Away.Goal, ReportTo: chat.Away.ReportTo}
	if seat.Folder = seatFolder(kept.Root, trees, chat.Config.Workspace); seat.Folder == elsewhere {
		return seat, false, fmt.Errorf("it moved to another folder meanwhile")
	}
	if now, known := there[chat.ID]; known && !now.Running && !seat.Working && !seat.Goal && len(seat.Queue) == 0 && now.Folder == seat.Folder {
		if seat.Revision = chat.Revision(); seat.Revision == now.Revision {
			seat.Same = true
			return seat, false, nil
		}
	}
	session, files := agent.PackSession(chat.ID, chat.Config, accounts)
	if session != nil {
		// Counted among the items that travel (Portable leaves some out).
		seen := Chat{Items: chat.Items[:min(session.Mark, len(chat.Items))]}
		session.Mark = len(seen.Portable().Items)
		seat.Session = session
	}
	portable := chat.Chat.Portable()
	if kept.Recent && chat.weight() >= LargeChat {
		recent, left := portable.recent(local.Device)
		older = recent.partial()
		if added := len(recent.Items) + left - len(portable.Items); session != nil {
			session.Mark = max(0, session.Mark-left) + added
		}
		portable = recent
	}
	item := func(name, full string) (Item, error) {
		info, err := os.Stat(full)
		if err != nil {
			return Item{}, err
		}
		state, err := readState(full, info)
		paths[name] = full
		return Item{Name: name, FileState: state}, err
	}
	for name, full := range files {
		file, err := item(sessionsPrefix+name, full)
		if err != nil {
			return seat, older, err
		}
		seat.Files = append(seat.Files, file)
	}
	seat.Revision = portable.Revision()
	full := filepath.Join(folder, chat.ID+".json")
	file, err := os.OpenFile(full, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return seat, older, err
	}
	seat.Item.Name = chatsPrefix + chat.ID + ".json"
	paths[seat.Item.Name] = full
	pieces := newCutter(nil)
	err = portable.writeWhole(io.MultiWriter(file, pieces))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		seat.Item.FileState, err = pieces.end()
	}
	return seat, older, err
}

// The kinds of items, by the start of their name.
const (
	filesPrefix    = "files/"
	chatsPrefix    = "chats/"
	sessionsPrefix = "sessions/"
)

// Release lets the chats go: from here on they are on the other device,
// which this device writes on its disk before it answers. With a copy kept,
// they are free here too from then on (Stay.Twin).
func (local *Local) Release(_ context.Context, id string, placed Placed, base Base) error {
	kept, err := local.Transfers.get(id)
	if err != nil {
		return err
	}
	kept.mu.Lock()
	defer kept.mu.Unlock()
	switch kept.State {
	case stateReleased, stateErasing, stateErased: // asked again: the answer was lost
		local.wake(id, kept.Beside, "")
		if kept.Placed == nil { // stopped before it wrote it (recover)
			return local.Transfers.change(kept, func() { kept.Placed = &placed })
		}
		return nil
	case stateHeld:
	default:
		return ErrReturned
	}
	state := map[string]Stay{}
	for _, chat := range local.Host.Passengers(nil, kept.Seats) {
		if chat.Away == nil || chat.Away.Transfer != id {
			return ErrReturned
		}
		away := &Away{Transfer: id, Device: kept.Device, State: Gone, Between: kept.Between, Folder: placed.Folder, Chat: placed.Chats[chat.ID]}
		if state[chat.ID] = (Stay{Away: away}); kept.Keep {
			state[chat.ID] = Stay{Twin: away}
		}
	}
	if err := local.Host.Mark(state); err != nil {
		return err // nothing left: the disk does not say so
	}
	err = local.Transfers.change(kept, func() {
		kept.State, kept.Placed = stateReleased, &placed
		if kept.Keep {
			kept.Files = nil // only what is removed is compared again
		}
	})
	if local.Bases != nil {
		local.Bases.Put(kept.Between, kept.Root, kept.Between, placed.Folder, base)
	}
	local.wake(id, kept.Beside, "")
	os.RemoveAll(local.spool(id))
	return err
}

// free makes chats that left usable here again: a copy of them stays.
func (local *Local) free(kept *record, ids []string) error {
	state := map[string]Stay{}
	for _, chat := range local.Host.Passengers(nil, ids) {
		if chat.Away != nil && chat.Away.Transfer == kept.ID && chat.Away.State == Gone {
			state[chat.ID] = Stay{Twin: chat.Away}
		}
	}
	if len(state) == 0 {
		return nil
	}
	return local.Host.Mark(state)
}

// wake lets the chats this transfer holds go on here.
func (local *Local) wake(id string, chats []string, problem string) {
	for _, chat := range local.Host.Passengers(nil, chats) {
		if chat.Away == nil || chat.Away.Transfer != id || chat.Away.State != Leaving {
			continue
		}
		local.Host.Resume(chat.ID, func(away Away) agent.Message {
			if problem == "" {
				problem = "another conversation of the project left, and its files were read meanwhile"
			}
			return agent.NotTransferredMessage(problem)
		})
	}
}

// Return gives a transfer up: the agents go on here.
func (local *Local) Return(_ context.Context, id, problem string) error {
	return local.giveBack(id, problem, false)
}

func (local *Local) giveBack(id, problem string, late bool) error {
	kept, err := local.Transfers.get(id)
	if err != nil {
		return err
	}
	kept.mu.Lock()
	defer kept.mu.Unlock()
	if late && kept.State != stateHeld {
		return nil // it left meanwhile
	}
	switch kept.State {
	case stateReturned:
		return nil
	case stateOpen, stateHeld:
	default:
		return fmt.Errorf("The work already went on to %s", kept.Device)
	}
	// They go on first: stopped before it is written, it is done again.
	local.wake(id, append(slices.Clone(kept.Seats), kept.Beside...), problem)
	os.RemoveAll(local.spool(id))
	return local.Transfers.change(kept, func() { kept.State, kept.Files = stateReturned, nil })
}

// Erase removes what left from this device: the chats, and for a whole
// project its folder and its worktrees, unless something here did not leave:
// what stays is then a copy.
func (local *Local) Erase(ctx context.Context, id string) (Erased, error) {
	kept, err := local.Transfers.get(id)
	if err != nil {
		return Erased{}, err
	}
	kept.mu.Lock()
	defer kept.mu.Unlock()
	switch kept.State {
	case stateErased:
		return Erased{}, nil
	case stateReleased, stateErasing:
	default:
		return Erased{}, ErrReturned
	}
	if kept.Keep {
		return Erased{}, fmt.Errorf("This transfer keeps a copy here")
	}
	if kept.Stays != "" { // asked again: the answer was lost
		return Erased{Kept: kept.Stays}, local.free(kept, kept.Seats)
	}
	stays := func(ids []string, why string) (Erased, error) {
		if err := local.Transfers.change(kept, func() { kept.Stays = why }); err != nil {
			return Erased{}, err
		}
		return Erased{Kept: why}, local.free(kept, ids)
	}
	older := "" // what of it is only here
	for _, chat := range local.Host.Passengers(nil, kept.Cut) {
		older = fmt.Sprintf("the older messages of “%s” did not leave", chat.Title)
	}
	if kept.Opening.Chats != nil { // the folder is still the project's
		gone := slices.DeleteFunc(slices.Clone(kept.Seats), func(id string) bool { return slices.Contains(kept.Cut, id) })
		if err := local.Host.Forget("", nil, gone); err != nil {
			return Erased{}, err
		}
		if older != "" {
			return stays(kept.Cut, older)
		}
		return Erased{}, local.Transfers.change(kept, func() { kept.State, kept.Files = stateErased, nil })
	}
	if older != "" {
		return stays(kept.Seats, older)
	}
	folders := foldersOf(kept.Root, kept.Worktrees)
	aside := make([]string, len(folders))
	for i, folder := range folders {
		aside[i] = filepath.Join(filepath.Dir(folder), fmt.Sprintf(".1loop-removed-%s-%d", id, i))
	}
	if kept.State == stateReleased {
		reason, err := local.setAside(ctx, kept, folders, aside)
		if err != nil {
			return Erased{}, err
		}
		if reason != "" {
			return stays(kept.Seats, reason)
		}
		if err := local.Transfers.change(kept, func() { kept.State = stateErasing }); err != nil {
			return Erased{}, err
		}
	}
	var erased Erased
	ids := slices.Clone(kept.Seats)
	for _, chat := range local.Host.Passengers(folders, nil) {
		if chat.Away != nil && chat.Away.State == Gone && !slices.Contains(ids, chat.ID) {
			ids = append(ids, chat.ID) // left before, for another device
		}
	}
	if err := local.Host.Forget(kept.Root, kept.Worktrees, ids); err != nil {
		return Erased{}, err
	}
	for _, folder := range aside {
		erased.Bytes += folderSize(folder)
		if err := removeAll(folder); err != nil {
			return erased, err
		}
	}
	return erased, local.Transfers.change(kept, func() { kept.State, kept.Files = stateErased, nil })
}

// setAside renames the folders of a project that left, or says why they stay
// where they are. Nothing is deleted before: stopped in between, they come
// back and are looked at again.
func (local *Local) setAside(ctx context.Context, kept *record, folders, aside []string) (string, error) {
	back := func() {
		for i, folder := range folders { // the project first: its worktrees may be in it
			if exists(aside[i]) && !exists(folder) {
				rename(aside[i], folder)
			}
		}
	}
	back()
	began := time.Now()
	if reason, err := local.stays(ctx, kept, folders); err != nil || reason != "" {
		return reason, err
	}
	for i := len(folders) - 1; i >= 0; i-- {
		if err := os.Rename(folders[i], aside[i]); err != nil && !errors.Is(err, fs.ErrNotExist) {
			back() // in use, on Windows
			return fmt.Sprintf("a program still uses %s", folders[i]), nil
		}
	}
	for _, folder := range aside {
		if name := writtenSince(folder, began); name != "" {
			back()
			return fmt.Sprintf("%s was just changed here", name), nil
		}
	}
	return "", nil
}

// writtenSince is a file of a folder that was written after a moment, but for
// what tools make again.
func writtenSince(folder string, moment time.Time) (found string) {
	filepath.WalkDir(folder, func(full string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		relative, _ := filepath.Rel(folder, full)
		name := filepath.ToSlash(relative)
		if entry.IsDir() {
			if name != "." && (rebuilt(name) || cacheFolder(full)) {
				return filepath.SkipDir
			}
			return nil
		}
		if info, err := entry.Info(); err == nil && info.ModTime().After(moment) {
			found = name
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// stays says what of a project that left is still only here.
func (local *Local) stays(ctx context.Context, kept *record, folders []string) (string, error) {
	if err := local.removable(kept.Root, kept.Worktrees); err != nil {
		return err.Error(), nil
	}
	if kept.Placed == nil {
		return "it is not known what arrived", nil
	}
	if skipped := kept.Placed.Skipped; len(skipped) > 0 {
		return fmt.Sprintf("%d file(s) cannot exist on %s (%s)", len(skipped), kept.Device, skipped[0]), nil
	}
	for _, chat := range local.Host.Passengers(folders, nil) {
		if chat.Away == nil || chat.Away.State != Gone {
			return fmt.Sprintf("“%s” is used here", chat.Title), nil
		}
	}
	if len(worktreesOf(kept.Root)) != len(kept.Worktrees) {
		return "it has a new worktree", nil
	}
	now, err := takeInventory(kept.Root, kept.Scope, nil, ctx.Done())
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for name, why := range now.Refused {
		return fmt.Sprintf("%s could not be sent (%s)", name, why), nil
	}
	var changed []string
	for name, state := range now.Files {
		if kept.Files[name] != state.Hash {
			changed = append(changed, name)
		}
	}
	if len(changed) > 0 {
		slices.Sort(changed)
		return fmt.Sprintf("%d file(s) changed here since they were sent (%s)", len(changed), changed[0]), nil
	}
	return "", nil
}

// removeAll removes a folder, read-only files included (Git's, on Windows).
func removeAll(folder string) error {
	if os.RemoveAll(folder) == nil {
		return nil
	}
	filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type()&fs.ModeSymlink == 0 {
			if entry.IsDir() {
				os.Chmod(path, 0700)
			} else {
				os.Chmod(path, 0600)
			}
		}
		return nil
	})
	return os.RemoveAll(folder)
}

// Removable says why a project's folder cannot be deleted with it: others are
// the other projects, kept the folders 1loop and the user need.
func Removable(folder string, others []string, kept ...string) error {
	if info, err := os.Lstat(folder); err != nil {
		return err
	} else if info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%s is a link to a folder elsewhere", folder)
	}
	home, _ := os.UserHomeDir()
	real := realFolder(folder)
	for _, needed := range append(kept, home) {
		if needed != "" && core.Within(real, realFolder(needed)) {
			return fmt.Errorf("%s holds more than this project", folder)
		}
	}
	for _, other := range others {
		if other = realFolder(other); other != real && core.Within(real, other) {
			return fmt.Errorf("the project %s is in it", filepath.Base(other))
		}
	}
	return nil
}
