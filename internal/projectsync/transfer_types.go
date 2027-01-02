// SPDX-License-Identifier: MPL-2.0

package projectsync

// A transfer takes work to another device and goes on with it there: some
// chats of a project, or the project with all of them. transfer.go leads it,
// from one of the two devices; source.go and target.go are what each does.
//
// What makes it safe:
//   - The target puts nothing in place before it has everything, checked by
//     hash. What it received stays for the next try.
//   - An agent never works on both devices. The chats arrive asleep. The
//     source writes on its disk that they left before the target is told to
//     start them. Cut before that, they go on where they were; after, they
//     are on the other device, whatever happens to this one.
//   - Every step can be asked again: a lost answer changes nothing.
//   - What arrives replaces what the target had: that goes to its trash
//     (TrashDir).
//   - The source removes its files only once the target read all of them
//     again from its disk, and none changed here since.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"1loop/internal/agent"
	"1loop/internal/core"
	"1loop/internal/remoteapi"
)

// Away is why a chat starts nothing on a device: it is leaving it, it is on
// another one, or it just came and was not told to start. Saved with the chat.
// It also says where the other copy of a chat is (Stay.Twin).
type Away struct {
	Transfer string `json:"transfer"`
	Device   string `json:"device"` // the other device's name
	State    string `json:"state"`
	// What it was doing: an agent at work, and the messages waiting.
	Working bool            `json:"working,omitempty"`
	Queue   []agent.Message `json:"queue,omitempty"`
	Cut     bool            `json:"cut,omitempty"`  // its last step was interrupted
	Goal    bool            `json:"goal,omitempty"` // it was working on its goal
	// ReportTo are the chats told when its turn ends.
	ReportTo []string `json:"reportTo,omitempty"`
	// Where it is once gone: the two devices (Between), and the project and
	// the chat there.
	Between string `json:"between,omitempty"`
	Folder  string `json:"folder,omitempty"`
	Chat    string `json:"chat,omitempty"`
}

const (
	Leaving  = "leaving"  // its agent pauses; it comes back if the transfer fails
	Gone     = "away"     // it goes on on the other device
	Arriving = "arriving" // it is here, asleep, until the other device let it go
)

// Holds says whether the chat starts nothing here.
func (away *Away) Holds() bool { return away != nil }

// Copy is away as it is now, for a save.
func (away *Away) Copy() *Away {
	if away == nil {
		return nil
	}
	saved := *away
	saved.Queue, saved.ReportTo = slices.Clone(away.Queue), slices.Clone(away.ReportTo)
	return &saved
}

// Stay is how a chat is on a device: held there (Away), or free there while
// another device has a copy that went on from it (Twin).
type Stay struct {
	Away *Away `json:"away,omitempty"`
	Twin *Away `json:"twin,omitempty"`
}

// Left says that a chat which was away now goes on elsewhere: what it did
// here ends, its commands and its goal.
func (stay Stay) Left(was *Away) bool {
	return was != nil && was.State != Arriving && (stay.Twin != nil || stay.Away != nil && stay.Away.State == Gone)
}

// Passenger is a chat as its device lists it for a transfer.
type Passenger struct {
	Chat
	Running bool
	Problem string // why it cannot be transferred, "" when it can
	Stay
}

// How a chat is asked to pause.
const (
	PauseStep   = "step"   // once its step is over; at once if it waits for the user
	PauseNow    = "now"    // at once
	PauseBeside = "beside" // it stays here: once its step is over, unless it waits for the user
)

// Host is what a transfer needs of the program it runs in: the desktop or a
// server. Its calls come from any goroutine.
type Host interface {
	// Find is the folder of a project of this device, by folder or by name.
	Find(project string) (string, error)
	// Place is where a project of that name goes on this device; scratch,
	// the folder of a chat that has none of the user's.
	Place(name string, scratch bool) (string, error)
	// Scratch says whether folder is the one of such a chat.
	Scratch(folder string) bool
	// Ready says why no agent could work here: no model.
	Ready() error
	// Register lists a project, its worktrees and its settings.
	Register(folder string, worktrees []Worktree, settings Settings) error
	// SettingsOf are a project's, and the places of these chats of it.
	SettingsOf(folder string, chats []string) Settings
	// Passengers are the chats that work in these folders, and the ones with
	// these identities.
	Passengers(folders, ids []string) []Passenger
	// Pause asks chats to pause, and to start nothing until they are told:
	// their away is then Leaving. It returns the titles of those still at
	// work, and is asked again until none is.
	Pause(transfer, device string, ids []string, how string) (busy []string, err error)
	// Mark changes how chats stay here, on the disk before it returns.
	Mark(state map[string]Stay) error
	// Resume lets a chat go on: its agent with message if it was at work, its
	// queue, its goal. A chat that is not held stays as it is.
	Resume(id string, message func(Away) agent.Message) error
	// Arrive stores chats, asleep, on the disk before it returns. Those that
	// are new come before the others, in this order.
	Arrive(chats []Arrival) error
	// Forget removes chats, and the project when folder is not "", on the
	// disk before it returns.
	Forget(folder string, worktrees []Worktree, ids []string) error
	// Removable says why a project's folder cannot be deleted here.
	Removable(folder string) error
	// SessionFolder is where the files of a session go for a chat that will
	// work in workspace, "" when no account here can go on with it.
	SessionFolder(session *agent.TravelSession, workspace string) string
	// Accounts are the model accounts connected here.
	Accounts() []agent.TravelAccount
}

// Settings are what 1loop keeps about a project outside its folder.
type Settings struct {
	Env map[string]string `json:"env,omitempty"` // its environment variables: with everything only
	// Where the sidebar lists it and its chats (remoteapi.SidebarOrder). Ranks
	// has every chat that travels; Rank is 0 when only some of them do.
	Rank  int64            `json:"rank,omitempty"`
	Ranks map[string]int64 `json:"ranks,omitempty"`
	// Its chat folders: all of them, in order, and how its chats sort, when
	// the whole project travels; else only those of the chats that do. Filed
	// is the folder of each of these chats.
	Whole   bool                   `json:"whole,omitempty"`
	Folders []remoteapi.ChatFolder `json:"folders,omitempty"`
	Filed   map[string]string      `json:"filed,omitempty"`
	Sort    string                 `json:"sort,omitempty"`
}

// PlaceIn puts them in a device's sidebar. A folder only that device has
// stays there, after the others, while it holds chats.
func (settings Settings) PlaceIn(order *remoteapi.SidebarOrder, project string) {
	key := remoteapi.ProjectKey(project)
	if order.Rank == nil {
		order.Rank = map[string]int64{}
	}
	if settings.Rank != 0 {
		order.Rank[key] = settings.Rank
	}
	for id, rank := range settings.Ranks {
		if order.Rank[remoteapi.ChatKey(id)] = rank; rank == 0 {
			delete(order.Rank, remoteapi.ChatKey(id))
		}
	}
	// A folder keeps its identity, for the next transfer to know it again.
	// One that is another project's here takes that of its like, or a new one.
	ids := map[string]string{}
	var came, rest []remoteapi.ChatFolder
	known := func(same func(remoteapi.ChatFolder) bool) int { return slices.IndexFunc(order.Folders, same) }
	for _, folder := range settings.Folders {
		from := folder.ID
		at := known(func(here remoteapi.ChatFolder) bool { return here.ID == from })
		if folder.Project = key; at >= 0 && order.Folders[at].Project != key {
			at = known(func(here remoteapi.ChatFolder) bool {
				return here.Project == key && here.Name == folder.Name && here.Color == folder.Color
			})
			if folder.ID = core.Identifier()[:12]; at >= 0 {
				folder.ID = order.Folders[at].ID
			}
		}
		if ids[from] = folder.ID; at < 0 || settings.Whole {
			came = append(came, folder)
		}
	}
	if order.Filed == nil {
		order.Filed = map[string]string{}
	}
	for id := range settings.Ranks {
		if folder := ids[settings.Filed[id]]; folder != "" {
			order.Filed[remoteapi.ChatKey(id)] = folder
		} else {
			delete(order.Filed, remoteapi.ChatKey(id))
		}
	}
	holds := map[string]bool{}
	for _, folder := range order.Filed {
		holds[folder] = true
	}
	for _, folder := range order.Folders {
		if slices.ContainsFunc(came, func(one remoteapi.ChatFolder) bool { return one.ID == folder.ID }) {
			continue
		}
		if folder.Project != key || !settings.Whole || holds[folder.ID] { // else it was removed on the source
			rest = append(rest, folder)
		}
	}
	if order.Folders = slices.Concat(rest, came); !settings.Whole {
		return
	}
	order.Folders = slices.Concat(came, rest)
	if order.Sorts == nil {
		order.Sorts = map[string]string{}
	}
	if order.Sorts[key] = settings.Sort; settings.Sort == "" {
		delete(order.Sorts, key)
	}
}

// PlacesOf are their places in a device's sidebar.
func PlacesOf(order remoteapi.SidebarOrder, project string, chats []string) Settings {
	key := remoteapi.ProjectKey(project)
	settings := Settings{Whole: true, Rank: order.Rank[key], Ranks: map[string]int64{}, Filed: map[string]string{}, Folders: order.Of(key), Sort: order.Sorts[key]}
	for _, id := range chats {
		settings.Ranks[id] = order.Rank[remoteapi.ChatKey(id)]
		if folder, ok := order.In(key, order.Filed[remoteapi.ChatKey(id)]); ok {
			settings.Filed[id] = folder.ID
		}
	}
	return settings
}

// onlyChats leaves out what is the project's, not its chats'.
func (settings *Settings) onlyChats() {
	settings.Whole, settings.Rank, settings.Sort = false, 0, ""
	used := map[string]bool{}
	for _, folder := range settings.Filed {
		used[folder] = true
	}
	settings.Folders = slices.DeleteFunc(settings.Folders, func(folder remoteapi.ChatFolder) bool { return !used[folder.ID] })
}

// Arrival is a chat to store on the target.
type Arrival struct {
	Chat
	Folder  string // where it works here
	Scratch bool
	Away    *Away
	// Session is its harness's session, put in place for this account.
	Session *agent.TravelSession
}

// Opening starts a transfer on one side.
type Opening struct {
	ID      string   `json:"id"`
	Leaves  bool     `json:"leaves"`           // this side is the source
	Project string   `json:"project"`          // its folder, or its name
	Device  string   `json:"device"`           // the other device's name
	Chats   []string `json:"chats"`            // the source: nil for the whole project; the target: those that come
	Keep    bool     `json:"keep"`             // nothing is removed from the source
	Recent  bool     `json:"recent,omitempty"` // of a large chat, its recent part only
	Scope   Scope    `json:"scope"`
	Between string   `json:"between"`           // the two devices, for what they shared last time
	Folder  string   `json:"folder"`            // the project's folder on the source
	Scratch bool     `json:"scratch,omitempty"` // it is a chat's own folder, not a project of the user's
	Remote  bool     `json:"-"`                 // another device leads: the agents go on here without news of it
	// Pieces are those of the chats that come, by hash: the target takes the
	// ones it has in its own copies (seed).
	Pieces []string `json:"pieces,omitempty"`
}

// Opened is what a side says of the project.
type Opened struct {
	Project   string                `json:"project"` // its name
	New       bool                  `json:"new"`     // it is not on the target yet
	Inventory Inventory             `json:"inventory"`
	Scope     Scope                 `json:"scope"`
	Chats     map[string]ChatState  `json:"chats"`
	Working   []string              `json:"working"` // titles of the chats at work
	Modes     bool                  `json:"modes"`
	Scratch   bool                  `json:"scratch,omitempty"`
	NotReady  string                `json:"notReady,omitempty"` // why no agent could work on the target
	Names     string                `json:"names,omitempty"`    // which file names it refuses (unusable)
	Base      *Base                 `json:"base,omitempty"`
	Free      int64                 `json:"free"` // bytes left on the target's disk, -1 unknown
	Have      []string              `json:"have"` // what an earlier try left there
	Accounts  []agent.TravelAccount `json:"accounts,omitempty"`
}

// Item is something the target receives, by name: a project's file, a chat, a
// file of a chat's session.
type Item struct {
	Name string `json:"name"`
	FileState
}

// Seat is a chat in an order.
type Seat struct {
	ID       string               `json:"id"`
	Title    string               `json:"title"`
	Revision string               `json:"revision"`
	Folder   string               `json:"folder"`         // "" or its worktree's prefix
	Same     bool                 `json:"same,omitempty"` // the target has it like that already: nothing of it comes
	Working  bool                 `json:"working,omitempty"`
	Queue    []agent.Message      `json:"queue,omitempty"`
	Cut      bool                 `json:"cut,omitempty"`
	Goal     bool                 `json:"goal,omitempty"`
	ReportTo []string             `json:"reportTo,omitempty"`
	Item     Item                 `json:"item"`
	Session  *agent.TravelSession `json:"session,omitempty"`
	Files    []Item               `json:"files,omitempty"` // the session's
}

// Packed is the source once its agents are paused: all that travels.
type Packed struct {
	Inventory Inventory         `json:"inventory"`
	Seats     []Seat            `json:"seats"`
	Settings  Settings          `json:"settings"`
	Packed    map[string]string `json:"packed"` // the refs that are only in packed-refs
	Scope     Scope             `json:"scope"`
	Modes     bool              `json:"modes"`
	Scratch   bool              `json:"scratch,omitempty"`
}

// Order is what the target puts in place once it has everything. Its plan
// has no Copy: every file that comes is in Files.
type Order struct {
	Plan      Plan              `json:"plan"`
	Files     []Item            `json:"files"`
	Seats     []Seat            `json:"seats"`
	Worktrees []Worktree        `json:"worktrees,omitempty"`
	Settings  Settings          `json:"settings"`
	Packed    map[string]string `json:"packed,omitempty"`
	Base      Base              `json:"base"` // what both share after it
	Modes     bool              `json:"modes"`
}

// Placed is what the target did with an order.
type Placed struct {
	Folder    string            `json:"folder"`
	Chats     map[string]string `json:"chats"`               // identity on the source → on the target
	Conflicts []string          `json:"conflicts,omitempty"` // the branches it had moved too, kept under another name
	Skipped   []string          `json:"skipped,omitempty"`   // files the target cannot have
}

// Want is a piece of an item to fetch.
type Want struct {
	Name   string `json:"name"`
	Offset int64  `json:"offset"`
	Hash   string `json:"hash"`
	Size   int64  `json:"size"`
}

// End is one of the two devices of a transfer: this one (Local) or a paired
// one (Peer). Each call can be made again with the same result.
type End interface {
	ID() string
	Open(ctx context.Context, opening Opening) (Opened, error)
	// The source's.
	Fetch(ctx context.Context, id string, wants []Want, w io.Writer) error
	Hold(ctx context.Context, id string, now bool) (busy []string, err error)
	// Pack is told of the target's accounts, and of the chats as it has them.
	Pack(ctx context.Context, id string, accounts []agent.TravelAccount, there map[string]ChatState) (Packed, error)
	Release(ctx context.Context, id string, placed Placed, base Base) error
	Return(ctx context.Context, id, problem string) error
	Erase(ctx context.Context, id string) (Erased, error)
	// The target's.
	Put(ctx context.Context, id string, r io.Reader) (stored []string, err error)
	Commit(ctx context.Context, id string, order Order) (Placed, error)
	Verify(ctx context.Context, id string, expected map[string]string) (wrong []string, err error)
	Start(ctx context.Context, id string) error
	Drop(ctx context.Context, id string, forget bool) error
}

// Erased is what the source freed.
type Erased struct {
	Bytes int64  `json:"bytes"`
	Kept  string `json:"kept,omitempty"` // why the folder is still there
}

// Problems a side reports that the other handles.
var (
	ErrChanged  = errors.New("The project changed on the other device meanwhile")
	ErrReturned = errors.New("This transfer was given up: the work went on where it was")
	ErrMissing  = errors.New("Some of the files did not arrive")
	errUnknown  = errors.New("This transfer is not known here")
	errBusy     = errors.New("Another transfer of this project is going on")
)

// The states of a transfer on a side.
const (
	stateOpen     = "open"
	stateHeld     = "held"     // source: the agents are paused
	stateReturned = "returned" // source: they went on here
	stateReleased = "released" // source: they are on the other device
	stateErasing  = "erasing"  // source: what is left here is being removed
	stateErased   = "erased"   // source: nothing is left here
	statePlacing  = "placing"  // target: the order is written, being applied
	statePlaced   = "placed"   // target: everything is in place, asleep
	stateStarted  = "started"  // target
	stateDropped  = "dropped"  // target: given up
)

// record is a transfer as a side remembers it.
type record struct {
	Opening
	State     string            `json:"state"`
	Root      string            `json:"root"`            // the project's folder here
	Seats     []string          `json:"seats,omitempty"` // the chats that travel, by identity here
	Placed    *Placed           `json:"placed,omitempty"`
	Cut       []string          `json:"cut,omitempty"`       // source: the chats whose older part did not leave
	Beside    []string          `json:"beside,omitempty"`    // source: chats paused only while the files were read; target: those stopped to be replaced
	Files     map[string]string `json:"files,omitempty"`     // source: what left, by hash
	Worktrees []Worktree        `json:"worktrees,omitempty"` // source: those that left
	New       bool              `json:"new,omitempty"`       // target: the project was not here
	Known     map[string]Stay   `json:"known,omitempty"`     // target: the chats that were, as they were
	Stays     string            `json:"stays,omitempty"`     // source: why what was to be removed is still here
	At        time.Time         `json:"at"`

	paths   map[string]string // source: where each item is, but the project's files
	touched time.Time         // when the leading device last asked something
	watched bool
	mu      sync.Mutex // one step at a time
}

// errand is a transfer this device leads, until both sides are done with it:
// it is taken up again after a cut or a restart (Transfer.finish).
type errand struct {
	ID       string    `json:"id"`
	Peer     Peer      `json:"peer"`
	PeerName string    `json:"peerName"`
	Push     bool      `json:"push"` // from this device
	Keep     bool      `json:"keep"`
	Title    string    `json:"title"`
	At       time.Time `json:"at"`
	// Placed is set once the target has everything. Without it, the transfer
	// is given up: Problem says why.
	Placed   *Placed `json:"placed,omitempty"`
	Base     Base    `json:"base"`
	Problem  string  `json:"problem,omitempty"`
	Released bool    `json:"released"`
	Started  bool    `json:"started"`
}

// Transfers are the transfers of a device, kept in a file.
type Transfers struct {
	Path string

	mu      sync.Mutex
	loaded  bool
	records map[string]*record
	errands map[string]*errand
	caches  map[string]*hashCache // by project folder: a second look reads only what changed
}

type savedTransfers struct {
	Records map[string]*record `json:"records"`
	Errands map[string]*errand `json:"errands,omitempty"`
}

func (store *Transfers) loadLocked() {
	if store.loaded {
		return
	}
	store.loaded = true
	var saved savedTransfers
	if data, err := os.ReadFile(store.Path); err == nil {
		json.Unmarshal(data, &saved)
	}
	store.records, store.errands = saved.Records, saved.Errands
	if store.records == nil {
		store.records = map[string]*record{}
	}
	if store.errands == nil {
		store.errands = map[string]*errand{}
	}
}

// recordLimit is how long a finished transfer is remembered: long enough for
// any step asked again.
const recordLimit = 14 * 24 * time.Hour

func (store *Transfers) saveLocked() error {
	for id, kept := range store.records {
		if time.Since(kept.At) > recordLimit {
			delete(store.records, id)
		}
	}
	data, err := json.Marshal(savedTransfers{store.records, store.errands})
	if err != nil {
		return err
	}
	return core.WriteFileSafely(store.Path, 0600, false, data)
}

func (store *Transfers) get(id string) (*record, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.loadLocked()
	if kept := store.records[id]; kept != nil {
		kept.touched = time.Now()
		return kept, nil
	}
	return nil, errUnknown
}

// now is a record's state and scope while another step may change them.
func (store *Transfers) now(kept *record) (string, Scope) {
	store.mu.Lock()
	defer store.mu.Unlock()
	return kept.State, kept.Scope
}

// change edits a record and writes it before it returns.
func (store *Transfers) change(kept *record, edit func()) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.loadLocked()
	edit()
	kept.At = time.Now()
	return store.saveLocked()
}

func (store *Transfers) cache(root string) *hashCache {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.caches == nil {
		store.caches = map[string]*hashCache{}
	}
	if store.caches[root] == nil {
		store.caches[root] = &hashCache{}
	}
	return store.caches[root]
}

func (store *Transfers) setErrand(id string, task *errand) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.loadLocked()
	if task == nil {
		delete(store.errands, id)
	} else {
		copied := *task
		store.errands[id] = &copied
	}
	return store.saveLocked()
}

// Active says whether another device leads a transfer with this one now: it
// asked something a moment ago, and is not done.
func (store *Transfers) Active() bool {
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, kept := range store.records {
		switch kept.State {
		case stateReturned, stateErased, stateStarted, stateDropped:
			continue
		case stateReleased:
			if kept.Keep {
				continue
			}
		}
		if time.Since(kept.touched) < leaseLimit {
			return true
		}
	}
	return false
}

// Choose is the account and the model a chat that comes works with here, nil
// when none suits. Its session's account comes first, even without its model:
// the session goes on with another one. Else it is its own model. session
// says that it is the session's account.
func (arrival *Arrival) Choose(choices map[string]agent.ModelChoice, base agent.Config) (best *agent.ModelChoice, session bool) {
	most := 0
	for _, label := range slices.Sorted(maps.Keys(choices)) {
		choice := choices[label]
		if choice.Connection.Provider != arrival.Config.Provider {
			continue
		}
		holds := arrival.Session != nil && arrival.Session.SessionFolder(choice.Connection, arrival.Folder) != ""
		rank := 1
		switch {
		case choice.ID == arrival.Config.Model:
			rank += 8
		case !holds:
			continue
		case choice.ID == base.Model:
			rank += 4
		case choice.ID == "default":
			rank += 2
		}
		if holds {
			rank += 16
		}
		if choice.Connection.ID == base.ConnectionID {
			rank++
		}
		if rank > most {
			best, session, most = &choice, holds, rank
		}
	}
	return best, session
}

// Is says whether the other device is this peer.
func (away *Away) Is(local *Local, peer Peer) bool {
	return away.Between != "" && away.Between == between(local.ID(), peer.ID())
}

// Peer is the identity of the other device, "" while it is not known.
func (away *Away) Peer(local *Local) string {
	own := Peer{Fingerprint: local.ID()}
	for _, id := range strings.Split(away.Between, "+") {
		if id != own.ID() {
			return id
		}
	}
	return ""
}

// Between names a pair of devices the same way from either (Away.Between).
func Between(a, b string) string { return between(a, b) }

// between names a pair of devices the same way from either.
func between(a, b string) string {
	clean := func(id string) string { return strings.ToLower(strings.ReplaceAll(id, ":", "")) }
	pair := []string{clean(a), clean(b)}
	slices.Sort(pair)
	return pair[0] + "+" + pair[1]
}

// PlaceIn is a free folder of that name in base.
func PlaceIn(base, name string) (string, error) {
	name = filepath.Base(filepath.Clean(name))
	if name == "." || name == string(filepath.Separator) || strings.HasPrefix(name, ".") || !windowsName(name) {
		return "", fmt.Errorf("A project called %q cannot come here", name)
	}
	base = realFolder(base)
	for i := 1; i < 1000; i++ {
		folder := filepath.Join(base, name)
		if i > 1 {
			folder += fmt.Sprintf("-%d", i)
		}
		if Vacant(folder) {
			return folder, nil
		}
	}
	return "", fmt.Errorf("No free folder for %s in %s", name, base)
}

// MergeEnv adds the variables that came to those of a project here, which
// win.
func MergeEnv(here, came map[string]string) map[string]string {
	merged := maps.Clone(came)
	if merged == nil {
		merged = map[string]string{}
	}
	maps.Copy(merged, here)
	return merged
}

// StaysAway is why the user cannot go on here with a chat yet, "" when they
// can.
func StaysAway(away *Away) string {
	switch {
	case away == nil:
		return ""
	case away.State == Leaving:
		return "It is being transferred: cancel the transfer instead"
	case away.State == Arriving:
		return "It is still arriving: it goes on by itself once the transfer ends"
	}
	return ""
}

// AwayText says in a line where a chat that starts nothing here is.
func AwayText(away *Away) string {
	switch away.State {
	case Leaving:
		return "This chat is being transferred to " + away.Device + ": write to it there in a moment"
	case Arriving:
		return "This chat is arriving from " + away.Device
	}
	return "This chat is on " + away.Device + " now: open it there, bring it back, or continue here"
}

// Worker is a chat at work, for a transfer of all of them.
type Worker struct {
	ID, Title, Folder string
	Scratch           bool
	Problem           string // why it cannot go
	// Above are the chats it is a subchat of, the nearest first: they go with
	// it, for its report to reach them.
	Above []Worker
}

// Staying are the chats at work that cannot go, and why.
func Staying(chats []Worker) []string {
	var list []string
	for _, chat := range chats {
		if chat.Problem != "" {
			list = append(list, "“"+chat.Title+"”: "+chat.Problem)
		}
	}
	return list
}

// OnMachine is the problem of a chat that works on an SSH machine: its agent
// runs here, its files are there.
const OnMachine = "it works on an SSH machine: add that machine on the other device instead"

// Work is what one transfer takes of it: the chats of a project.
type Work struct {
	Project, Title string
	Chats          []string // nil: a chat with its own folder
}

// Working groups the chats at work by project: each goes in one transfer.
func Working(chats []Worker) []Work {
	var list []Work
	for _, chat := range chats {
		if chat.Problem != "" {
			continue
		}
		project := MainFolder(chat.Folder)
		for _, above := range chat.Above {
			if MainFolder(above.Folder) != project {
				break
			}
			chat = above // its subchats go with it
		}
		i := slices.IndexFunc(list, func(work Work) bool { return work.Project == project })
		if i >= 0 && (list[i].Chats == nil || slices.Contains(list[i].Chats, chat.ID)) {
			continue
		}
		if chat.Scratch {
			list = append(list, Work{Project: project, Title: chat.Title})
			continue
		}
		if i < 0 {
			list = append(list, Work{Project: project, Title: chat.Title, Chats: []string{chat.ID}})
			continue
		}
		list[i].Chats = append(list[i].Chats, chat.ID)
		list[i].Title = fmt.Sprintf("%s (%d chats)", filepath.Base(project), len(list[i].Chats))
	}
	return list
}
