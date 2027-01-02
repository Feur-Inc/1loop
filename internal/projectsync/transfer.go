// SPDX-License-Identifier: MPL-2.0

package projectsync

// Leading a transfer (transfer_types.go) from one of its two devices: what
// is long is sent while the agents still work, they pause for what changed
// since, and go on on the other device.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"1loop/internal/core"
)

// The phases of a transfer, in order.
const (
	PhaseQueued    = "queued"    // after another transfer
	PhaseReading   = "reading"   // comparing both devices
	PhaseSending   = "sending"   // the agents still work
	PhaseWaiting   = "waiting"   // for the agents to end their step
	PhaseLast      = "last"      // sending what they changed since
	PhasePlacing   = "placing"   // putting everything in place
	PhaseChecking  = "checking"  // reading it again there, before anything is removed here
	PhaseStarting  = "starting"  // the work goes on there
	PhaseRemoving  = "removing"  // making room on the source
	PhaseReturning = "returning" // given up: the work goes on where it was
	PhaseDone      = "done"
	PhaseFailed    = "failed"
)

// Progress is where a transfer is.
type Progress struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	From    string   `json:"from"`
	To      string   `json:"to"`
	Phase   string   `json:"phase"`
	Bytes   int64    `json:"bytes"` // sent
	Total   int64    `json:"total"`
	Files   int      `json:"files"` // to send, in all
	Speed   int64    `json:"speed"` // bytes a second
	Left    int      `json:"left"`  // seconds, -1 unknown
	Waiting []string `json:"waiting,omitempty"`
	Trouble string   `json:"trouble,omitempty"` // it tries again: why
	// Cancel says that it can still be given up.
	Cancel bool   `json:"cancel"`
	Error  string `json:"error,omitempty"`
	Report string `json:"report,omitempty"` // once it is done
	Folder string `json:"folder,omitempty"` // the project's on the target
	// Again says that both devices had the project from an earlier transfer.
	Again bool `json:"again,omitempty"`
	// Here says that it comes to the device that leads it. Two devices can
	// have the same name.
	Here bool `json:"here,omitempty"`
	// Moved says that the work is on the target, even if a last step failed.
	Moved bool `json:"moved,omitempty"`
}

// Finished says that nothing more will happen.
func (progress Progress) Finished() bool {
	return progress.Phase == PhaseDone || progress.Phase == PhaseFailed
}

// Text says it in a line, for whoever watches.
func (progress Progress) Text() string {
	text := ""
	switch progress.Phase {
	case PhaseQueued:
		text = "Waiting for its turn"
	case PhaseReading:
		text = "Comparing both devices…"
	case PhaseSending, PhaseLast:
		text = "Sending"
		if progress.Phase == PhaseLast {
			text = "Sending the last changes"
		}
		if progress.Total > 0 && (progress.Phase == PhaseSending || progress.Bytes < progress.Total) { // else the chats are being packed
			text += fmt.Sprintf(" · %s of %s", core.ByteSize(progress.Bytes), core.ByteSize(progress.Total))
		}
		if progress.Speed > 0 && progress.Bytes < progress.Total {
			text += fmt.Sprintf(" · %s/s", core.ByteSize(progress.Speed))
		}
		if progress.Left > 1 {
			text += " · " + leftText(progress.Left)
		}
	case PhaseWaiting:
		text = "Waiting for the agents to end their step…"
		if len(progress.Waiting) == 1 {
			text = "Waiting for “" + progress.Waiting[0] + "” to end its step…"
		} else if n := len(progress.Waiting); n > 1 {
			text = fmt.Sprintf("Waiting for %d agents to end their step…", n)
		}
	case PhasePlacing:
		text = "Putting everything in place on " + progress.To + "…"
	case PhaseChecking:
		text = "Checking every file on " + progress.To + "…"
	case PhaseStarting:
		text = "Starting the work again on " + progress.To + "…"
	case PhaseRemoving:
		text = "Making room on " + progress.From + "…"
	case PhaseReturning:
		text = "Going back to " + progress.From + "…"
	case PhaseDone:
		text = progress.Report
	case PhaseFailed:
		text = "Not transferred: " + progress.Error + ". The work continues on " + progress.From + "."
		if progress.Moved {
			text = "Now on " + progress.To + ", but the transfer could not end: " + progress.Error + "."
		}
	}
	if progress.Trouble != "" {
		text = progress.Trouble
	}
	return text
}

func leftText(seconds int) string {
	if seconds < 90 {
		return fmt.Sprintf("%d s left", seconds)
	}
	if seconds < 90*60 {
		return fmt.Sprintf("%d min left", (seconds+30)/60)
	}
	return fmt.Sprintf("%d h left", (seconds+1800)/3600)
}

// Part is how much of the transfer is done, from 0 to 1: sending is most of
// it.
func (progress Progress) Part() float64 {
	switch progress.Phase {
	case PhaseQueued, PhaseReading:
		return 0
	case PhaseSending, PhaseWaiting, PhaseLast:
		if progress.Total == 0 {
			return 0.9
		}
		return 0.02 + 0.88*min(1, float64(progress.Bytes)/float64(progress.Total))
	case PhasePlacing, PhaseReturning:
		return 0.92
	case PhaseChecking:
		return 0.95
	case PhaseStarting, PhaseRemoving:
		return 0.98
	}
	return 1
}

// Transfer is a transfer led from this device.
type Transfer struct {
	Local    *Local
	Peer     Peer
	Name     string // this device's
	PeerName string
	Push     bool     // from this device to the peer; else from it
	Project  string   // its folder, or name, on the source
	Chats    []string // nil: the whole project
	Keep     bool     // a copy stays on the source
	All      bool     // what Git ignores and the secrets too
	Recent   bool     // of large chats, their recent part only
	Title    string

	id      string
	now     atomic.Bool
	cancel  context.CancelFunc
	started time.Time
	// cancelled before it started.
	cancelled bool
	mu        sync.Mutex
	state     Progress
	rate      rate
	last      atomic.Int64   // when a piece last arrived, in Unix nanoseconds
	after     sync.WaitGroup // the last steps, when a device did not answer in time
	remote    End            // tests: the peer, without a network
}

// Preview is what a transfer would do.
type Preview struct {
	Folder  string           `json:"folder"` // the project's, on the target
	New     bool             `json:"new"`
	Files   int              `json:"files"`
	Bytes   int64            `json:"bytes"`
	Free    int64            `json:"free"`
	Chats   []string         `json:"chats"`
	Working []string         `json:"working"`
	Left    map[string]int64 `json:"left,omitempty"`    // folders that do not travel, by size
	Refused []string         `json:"refused,omitempty"` // files that cannot
	All     bool             `json:"all"`               // ignored files and secrets too
	// Again: the target has the project from an earlier transfer. Only what
	// differs is sent: Same is how many of Chats are as they are here.
	Again bool `json:"again,omitempty"`
	Same  int  `json:"same,omitempty"`
	// Of what goes, what the target has already and changed: it is replaced.
	Replaced      int        `json:"replaced"` // files
	ReplacedChats []string   `json:"replacedChats,omitempty"`
	Stopped       []string   `json:"stopped,omitempty"` // those at work there
	Large         []LargeOne `json:"large,omitempty"`   // the user chooses how much of these goes (Transfer.Recent)
	Stays         []string   `json:"stays,omitempty"`   // of several transfers, those that cannot go, and why
	Problem       string     `json:"problem,omitempty"`
}

// LargeOne is a large chat: about how many bytes it is, and how many its
// recent part.
type LargeOne struct {
	Title  string `json:"title"`
	Size   int64  `json:"size"`
	Recent int64  `json:"recent"`
}

// LargeText asks the user how much of the large chats goes to the device
// named to. keep says that a copy stays.
func (preview Preview) LargeText(to string, keep bool) string {
	var size, part int64
	for _, chat := range preview.Large {
		size += chat.Size
		part += chat.Recent
	}
	text := fmt.Sprintf("“%s” is a large chat: about %s.", preview.Large[0].Title, core.ByteSize(size))
	if n := len(preview.Large); n > 1 {
		text = fmt.Sprintf("%d of these chats are large: about %s together.", n, core.ByteSize(size))
	}
	text += fmt.Sprintf(" All of it can go: it takes longer, and as much memory on %s.\n\nOr only the recent part, about %s. The older messages then stay where they are, and come together with the others again when you bring the chat back.", to, core.ByteSize(part))
	if !keep {
		text += " Nothing is removed in that case."
	}
	return text
}

// Changed is what of it was changed on the target since both were the same,
// "" when nothing was. It is lost if the transfer goes on: the user says so.
func (preview Preview) Changed() string {
	var list []string
	if n := len(preview.ReplacedChats) + len(preview.Stopped); n == 1 {
		list = append(list, "the chat “"+slices.Concat(preview.ReplacedChats, preview.Stopped)[0]+"”")
	} else if n > 1 {
		list = append(list, fmt.Sprintf("%d chats", n))
	}
	if preview.Replaced > 0 {
		list = append(list, counted(preview.Replaced, "file", "files"))
	}
	return strings.Join(list, " and ")
}

// ConflictText asks the user whether what changed on the device named to is
// overwritten; from is the one it comes from.
func (preview Preview) ConflictText(from, to string) string {
	since := "was used since the last transfer"
	if !preview.Again {
		since = "has other versions"
	}
	return fmt.Sprintf("%s %s: %s.\n\nOverwrite everything there with what is on %s? What is replaced stays in 1loop's trash on %s for 30 days.", to, since, preview.Changed(), from, to)
}

// Add counts another transfer in.
func (preview *Preview) Add(other Preview) {
	preview.Folder, preview.New, preview.Free = "", false, other.Free // each goes in its own
	preview.Again = preview.Again || other.Again
	preview.Same += other.Same
	preview.Files += other.Files
	preview.Bytes += other.Bytes
	preview.Replaced += other.Replaced
	preview.ReplacedChats = append(preview.ReplacedChats, other.ReplacedChats...)
	preview.Stopped = append(preview.Stopped, other.Stopped...)
	preview.Large = append(preview.Large, other.Large...)
	preview.Chats = append(preview.Chats, other.Chats...)
	preview.Working = append(preview.Working, other.Working...)
	preview.Refused = append(preview.Refused, other.Refused...)
	if preview.Left == nil {
		preview.Left = map[string]int64{}
	}
	maps.Copy(preview.Left, other.Left)
	if preview.Problem == "" {
		preview.Problem = other.Problem
	}
}

// PreviewAll says what transfers would do together, and which can go: of
// several, one that cannot stays without holding the others back.
func PreviewAll(ctx context.Context, transfers []*Transfer) (ready []*Transfer, total Preview, err error) {
	var stays []string
	for _, transfer := range transfers {
		preview, problem := transfer.Preview(ctx)
		switch {
		case problem != nil && (len(transfers) == 1 || ctx.Err() != nil):
			return nil, total, problem
		case problem != nil:
			err = problem
			stays = append(stays, fmt.Sprintf("%s: %s", transfer.Title, problem))
			continue
		case len(ready) == 0:
			total = preview
		default:
			total.Add(preview)
		}
		ready = append(ready, transfer)
	}
	if len(ready) == 0 {
		return nil, total, err
	}
	total.Stays = stays
	return ready, total, nil
}

func counted(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Lines say it to the user: what goes to the device named to, what does not.
// keep says that a copy stays where it was.
func (preview Preview) Lines(to string, keep bool) []string {
	chats, files := counted(len(preview.Chats), "chat", "chats"), ""
	if preview.Same > 0 {
		chats = fmt.Sprintf("%d of %s", len(preview.Chats)-preview.Same, chats)
	}
	if n := len(preview.Working); n > 0 {
		chats += fmt.Sprintf(" (%d at work)", n)
	}
	if preview.Files > 0 {
		files = fmt.Sprintf("%s (%s)", counted(preview.Files, "file", "files"), core.ByteSize(preview.Bytes))
	}
	what := chats + "; the files are there already."
	switch {
	case preview.Again && files == "" && preview.Same == len(preview.Chats):
		what = "Nothing to send: both are the same already."
	case preview.Again && files == "":
		what = "Only what changed is sent: " + chats + ". The files are the same already."
	case preview.Again && preview.Same == len(preview.Chats):
		what = "Only what changed is sent: " + files + ". The chats are the same already."
	case preview.Again:
		what = "Only what changed is sent: " + chats + " and " + files + "."
	case files != "":
		what = chats + " and " + files + " to send."
	}
	lines := []string{what}
	switch {
	case preview.Folder != "" && preview.New:
		lines = append(lines, "In a new folder: "+preview.Folder)
	case preview.Folder != "":
		lines = append(lines, "In the project already on "+to+": "+preview.Folder)
	}
	if len(preview.Left) > 0 {
		var size int64
		for _, bytes := range preview.Left {
			size += bytes
		}
		names, more := slices.Sorted(maps.Keys(preview.Left)), ""
		if len(names) > 3 {
			names, more = names[:3], "…"
		}
		why := "Not sent, because tools make them again: "
		if !keep {
			why = "Removed without being sent, because tools make them again: "
		}
		lines = append(lines, fmt.Sprintf("%s%s%s (%s).", why, strings.Join(names, ", "), more, core.ByteSize(size)))
	}
	if changed := preview.Changed(); changed != "" {
		since := "Used since the last transfer on "
		if !preview.Again {
			since = "Different on "
		}
		lines = append(lines, since+to+": "+changed+". You are asked before anything is replaced.")
	}
	if n := len(preview.Stopped); n > 0 {
		lines = append(lines, fmt.Sprintf("%s at work on %s: stopped there if you go on.", counted(n, "of them is", "of them are"), to))
	}
	if n := len(preview.Refused); n > 0 {
		lines = append(lines, fmt.Sprintf("%s cannot be written on %s, such as %s.", counted(n, "file", "files"), to, preview.Refused[0]))
	}
	for _, stay := range preview.Stays {
		lines = append(lines, "Stays: "+stay+".")
	}
	if !preview.All {
		return append(lines, "What Git ignores, secrets such as .env, terminals, background commands and browser tabs do not go.")
	}
	return append(lines, "Terminals, background commands and browser tabs do not go.")
}

// ID names the transfer on both devices.
func (transfer *Transfer) ID() string {
	transfer.mu.Lock()
	defer transfer.mu.Unlock()
	if transfer.id == "" {
		transfer.id = core.Identifier()[:16]
	}
	return transfer.id
}

// GoOnFrom makes it the transfer that was previewed under this ID.
func (transfer *Transfer) GoOnFrom(id string) {
	transfer.mu.Lock()
	defer transfer.mu.Unlock()
	transfer.id = id
}

func (transfer *Transfer) ends() (from, to End) {
	other := transfer.remote
	if other == nil {
		other = &transfer.Peer
	}
	if transfer.Push {
		return transfer.Local, other
	}
	return other, transfer.Local
}

func (transfer *Transfer) names() (from, to string) {
	if transfer.Push {
		return transfer.Name, transfer.PeerName
	}
	return transfer.PeerName, transfer.Name
}

// Hurry stops waiting for the agents to end their step.
func (transfer *Transfer) Hurry() { transfer.now.Store(true) }

// Cancel gives the transfer up, unless the work already went on.
func (transfer *Transfer) Cancel() {
	transfer.mu.Lock()
	defer transfer.mu.Unlock()
	if !transfer.state.Cancel {
		return
	}
	transfer.cancelled = true
	if transfer.cancel != nil {
		transfer.cancel()
	}
}

// Progress is where the transfer is now.
func (transfer *Transfer) Progress() Progress {
	id := transfer.ID()
	transfer.mu.Lock()
	defer transfer.mu.Unlock()
	state := transfer.state
	state.ID, state.Title = id, transfer.Title
	state.From, state.To = transfer.names()
	state.Here = !transfer.Push
	state.Waiting = slices.Clone(state.Waiting)
	state.Speed = transfer.rate.speed(time.Now())
	state.Left = -1
	if state.Speed > 0 && (state.Phase == PhaseSending || state.Phase == PhaseLast) {
		state.Left = int(max(0, state.Total-state.Bytes) / max(1, state.Speed))
	}
	return state
}

func (transfer *Transfer) update(edit func(*Progress)) {
	transfer.mu.Lock()
	edit(&transfer.state)
	transfer.mu.Unlock()
}

func (transfer *Transfer) phase(name string) {
	transfer.update(func(state *Progress) { state.Phase, state.Trouble = name, "" })
}

// rate is the speed over the last seconds.
type rate struct {
	at    [16]time.Time
	bytes [16]int64
	next  int
}

func (rate *rate) add(now time.Time, bytes int64) {
	if current := &rate.at[rate.next]; now.Sub(*current) >= time.Second/2 {
		rate.next = (rate.next + 1) % len(rate.at)
		rate.at[rate.next], rate.bytes[rate.next] = now, 0
	}
	rate.bytes[rate.next] += bytes
}

func (rate *rate) speed(now time.Time) int64 {
	var total int64
	oldest := now
	for i, at := range rate.at {
		if since := now.Sub(at); since < 8*time.Second {
			total += rate.bytes[i]
			if at.Before(oldest) {
				oldest = at
			}
		}
	}
	return int64(float64(total) / max(0.5, now.Sub(oldest).Seconds()))
}

// sides is both devices as they are now, and what makes the target like the
// source.
type sides struct {
	source, target Opened
	folder         string // the project's on the source
	plan           Plan
	files          []Item
	replaced       int // files the target changed
	refused        []string
	base           Base
}

func (transfer *Transfer) openings() (source, target Opening) {
	from, to := transfer.ends()
	fromName, toName := transfer.names()
	opening := Opening{ID: transfer.ID(), Project: transfer.Project, Keep: transfer.Keep, Recent: transfer.Recent, Scope: Scope{All: transfer.All || !transfer.Keep && transfer.Chats == nil}, Between: between(from.ID(), to.ID())}
	source, target = opening, opening
	source.Leaves, source.Device, source.Chats = true, toName, transfer.Chats
	target.Device = fromName
	return source, target
}

// open reads both devices and compares them.
func (transfer *Transfer) open(ctx context.Context) (*sides, error) {
	from, to := transfer.ends()
	source, target := transfer.openings()
	fromName, toName := transfer.names()
	both := &sides{}
	var err error
	if both.source, err = from.Open(ctx, source); err != nil {
		return nil, named(fromName, err)
	}
	target.Project, target.Scope, target.Folder, target.Scratch = both.source.Project, both.source.Scope, both.source.Inventory.Folder, both.source.Scratch
	target.Chats = slices.Sorted(maps.Keys(both.source.Chats))
	if both.target, err = to.Open(ctx, target); err != nil {
		return nil, named(toName, err)
	}
	both.compare(both.source.Inventory)
	transfer.update(func(state *Progress) { state.Again = both.again() })
	return both, nil
}

// again says that the target has the project from an earlier transfer.
func (both *sides) again() bool {
	base := both.target.Base
	return !both.target.New && base != nil && len(base.Files)+len(base.Chats) > 0
}

func named(device string, err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	return fmt.Errorf("%s: %w", device, err)
}

// compare plans what the target needs of an inventory of the source.
func (both *sides) compare(inventory Inventory) {
	scope, trees := both.source.Scope, append(slices.Clone(inventory.Worktrees), both.target.Inventory.Worktrees...)
	files := maps.Clone(inventory.Files)
	both.folder = inventory.Folder
	both.refused = unusable(files, both.target.Names)
	for _, name := range both.refused {
		delete(files, name)
	}
	both.refused = append(both.refused, slices.Sorted(maps.Keys(inventory.Refused))...)
	base := Base{}
	if both.target.Base != nil {
		base = *both.target.Base
	}
	source := Manifest{Workspace: inventory.Folder, Files: files, Modes: both.source.Modes}
	target := Manifest{Files: both.target.Inventory.Files, Modes: both.target.Modes}
	if !both.target.New {
		target.Workspace = both.target.Inventory.Folder
	}
	both.plan = MakePlan(source, target, base)
	both.replaced = both.plan.overwrite(source, target, base)
	both.base = BaseAfter(source, target, base, both.plan)
	if !source.Modes { // the target's own are right
		for name, state := range files {
			if there, ok := target.Files[name]; ok && target.Modes {
				state.Mode = there.Mode
				files[name] = state
			}
		}
	}
	if !source.Modes || !target.Modes { // remembered where there are none, for the way back
		both.base.Exec = map[string]bool{}
		for name, state := range files {
			both.base.Exec[name] = state.exec()
		}
	}
	for name, hash := range base.Files { // not looked at this time
		if !scope.carried(name, trees) {
			both.base.Files[name] = hash
			if run, ok := base.Exec[name]; ok && both.base.Exec != nil {
				both.base.Exec[name] = run
			}
		}
	}
	both.base.Chats = maps.Clone(base.Chats)
	if both.base.Chats == nil {
		both.base.Chats = map[string]string{}
	}
	both.files = nil
	for _, name := range slices.Concat(both.plan.Copy, both.plan.Conflicts) {
		both.files = append(both.files, Item{Name: name, FileState: files[name]})
	}
	// Folders come first, links last: nothing is written through one.
	rank := func(item Item) int {
		switch {
		case item.Dir:
			return 0
		case item.Link != "":
			return 2
		}
		return 1
	}
	slices.SortStableFunc(both.files, func(a, b Item) int { return rank(a) - rank(b) })
}

// overwrite makes the source's version win everywhere: what goes replaces what
// is there, and what the source deleted goes there too. Only files the source
// never had stay as they are. It says how many that the target changed are
// replaced.
func (plan *Plan) overwrite(source, target Manifest, base Base) (replaced int) {
	set := func(name string) {
		plan.SourceHashes[name], plan.TargetHashes[name] = source.Files[name].Hash, target.Files[name].Hash
	}
	changed, counted := slices.Concat(plan.Conflicts, plan.Kept), len(plan.Conflicts)
	plan.Conflicts, plan.Kept = nil, nil
	for i, name := range changed {
		state, sent := source.Files[name]
		ref := refConflict(name, "-") != ""
		if ref && !sent {
			continue // the commits of a branch that is only there now
		}
		if !strings.HasPrefix(name, ".git/") {
			replaced++
		}
		set(name)
		switch {
		case !sent:
			plan.Delete = append(plan.Delete, name)
		case ref || name == ".git/packed-refs": // settleRefs keeps the commits that only the target has
			plan.Conflicts = append(plan.Conflicts, name)
		default:
			plan.Copy = append(plan.Copy, name)
		}
		if i >= counted {
			plan.Bytes += state.Size
		}
	}
	for name, state := range source.Files { // deleted there
		if _, there := target.Files[name]; !there && base.Files[name] == state.Hash {
			plan.Copy = append(plan.Copy, name)
			plan.Bytes += state.Size
			set(name)
		}
	}
	for _, list := range [][]string{plan.Copy, plan.Conflicts, plan.Delete} {
		slices.Sort(list)
	}
	return replaced
}

// unusable are the names a system refuses, or takes for one another.
func unusable(files map[string]FileState, system string) []string {
	if system != "windows" && system != "darwin" {
		return nil
	}
	var refused []string
	seen := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		bad := system == "windows" && !windowsName(name)
		// Folders too: "Doc/a" and "doc/b" would share one, which is harmless
		// but for a file of the same name.
		folded := strings.ToLower(name)
		if other, taken := seen[folded]; taken && other != name {
			bad = true
		}
		if bad {
			refused = append(refused, name)
			continue
		}
		seen[folded] = name
	}
	return refused
}

func windowsName(name string) bool {
	for _, part := range strings.Split(name, "/") {
		stem, _, _ := strings.Cut(strings.ToLower(part), ".")
		switch stem {
		case "con", "prn", "aux", "nul":
			return false
		}
		if len(stem) == 4 && (strings.HasPrefix(stem, "com") || strings.HasPrefix(stem, "lpt")) && stem[3] >= '1' && stem[3] <= '9' {
			return false
		}
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || strings.ContainsFunc(part, func(r rune) bool { return r < 32 || strings.ContainsRune(`<>:"|?*\`, r) }) {
			return false
		}
	}
	return true
}

// wants are the pieces of items that are not on the target.
func wants(items []Item, have []string) ([]Want, int64) {
	known := map[string]bool{}
	for _, hash := range have {
		known[hash] = true
	}
	var list []Want
	var total int64
	for _, item := range items {
		var offset int64
		for part, hash := range item.pieces() {
			at, size := offset, item.pieceSize(part)
			if offset += size; known[hash] {
				continue
			}
			known[hash] = true
			list = append(list, Want{Name: item.Name, Offset: at, Hash: hash, Size: size})
			total += size
		}
	}
	return list, total
}

// items are what travels of a chat.
func (seat Seat) items() []Item {
	if seat.Same {
		return nil
	}
	return append([]Item{seat.Item}, seat.Files...)
}

func projectFiles(items []Item) []Item {
	named := slices.Clone(items)
	for i := range named {
		named[i].Name = filesPrefix + named[i].Name
	}
	return named
}

// room says whether the target's disk can take what comes: a large file is
// there twice, in pieces then whole, for a moment.
func room(items []Item, missing, free int64) error {
	var largest int64
	for _, item := range items {
		if len(item.Parts) > 0 && item.Sizes == nil { // a chat is read from its pieces
			largest = max(largest, item.Size)
		}
	}
	const spare = 64 << 20
	if need := missing + largest + spare; free >= 0 && need > free {
		return fmt.Errorf("not enough room: it needs %s and has %s", core.ByteSize(need), core.ByteSize(free))
	}
	return nil
}

// Preview compares both devices and changes nothing. Run goes on from it.
func (transfer *Transfer) Preview(ctx context.Context) (Preview, error) {
	both, err := transfer.open(ctx)
	if err != nil {
		return Preview{}, err
	}
	items := projectFiles(both.files)
	missing, bytes := wants(items, both.target.Have)
	files := map[string]bool{}
	for _, want := range missing {
		files[want.Name] = true
	}
	preview := Preview{Folder: both.target.Inventory.Folder, New: both.target.New, Files: len(files), Bytes: bytes, Free: both.target.Free,
		Working: both.source.Working, Left: both.source.Inventory.Left, Refused: both.refused, All: both.source.Scope.All, Replaced: both.replaced, Again: both.again()}
	chats := int64(0) // at least
	for _, id := range slices.Sorted(maps.Keys(both.source.Chats)) {
		chat := both.source.Chats[id]
		preview.Chats = append(preview.Chats, chat.Title)
		here, known := both.target.Chats[id]
		if known && !here.Running && here.Revision == chat.Revision {
			preview.Same++
			continue
		}
		// Of one that is there already, whole, only what is new travels: that is
		// not asked about.
		if whole := known && here.Size >= chat.Size/2; chat.Recent > 0 && !whole {
			preview.Large = append(preview.Large, LargeOne{chat.Title, chat.Size, chat.Recent})
			chats += chat.Recent
		} else {
			chats += chat.Size
		}
		switch {
		case here.Running:
			preview.Stopped = append(preview.Stopped, chat.Title)
		case known && !chat.Part && (both.target.Base == nil || both.target.Base.Chats[id] != here.Revision):
			preview.ReplacedChats = append(preview.ReplacedChats, chat.Title)
		}
	}
	slices.Sort(preview.Chats)
	if err := room(items, bytes+chats, both.target.Free); err != nil {
		preview.Problem = err.Error()
	} else if len(preview.Working) > 0 {
		preview.Problem = both.target.NotReady
	}
	return preview, nil
}

// Forget drops a transfer that was only previewed.
func (transfer *Transfer) Forget() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	from, to := transfer.ends()
	from.Return(ctx, transfer.ID(), "")
	to.Drop(ctx, transfer.ID(), false)
}

// Run makes the transfer. When it returns an error, the work goes on where
// it was. It returns nil once the work left the source, even if a last step
// waits for a device that does not answer: it is asked again as long as ctx,
// the application's, lasts, then by Resume. Only PhaseDone says that nothing
// is left to do.
func (transfer *Transfer) Run(ctx context.Context) error {
	app := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	transfer.mu.Lock()
	transfer.cancel, transfer.started = cancel, time.Now()
	transfer.state = Progress{Phase: PhaseReading, Cancel: true}
	if transfer.cancelled {
		cancel()
	}
	transfer.mu.Unlock()
	task := &errand{ID: transfer.ID(), Peer: transfer.Peer, PeerName: transfer.PeerName, Push: transfer.Push, Keep: transfer.Keep, Title: transfer.Title, At: time.Now(),
		Problem: "1loop was closed during the transfer"}
	err := transfer.Local.Transfers.setErrand(task.ID, task)
	if err == nil {
		err = transfer.prepare(ctx, task)
	}
	// From here on the caller cannot stop it half way.
	transfer.update(func(state *Progress) { state.Cancel = false })
	later := context.WithoutCancel(ctx)
	if err != nil {
		if ctx.Err() != nil {
			err = errors.New("the transfer was cancelled")
		}
		task.Placed, task.Problem = nil, err.Error()
		transfer.phase(PhaseReturning)
		undone := transfer.finish(later, task, min(patience, 30*time.Second))
		transfer.fail(err, false)
		if undone != nil {
			transfer.after.Go(func() { transfer.Finish(app, task) }) // the other device hears of it later
		}
		return err
	}
	switch err := transfer.finish(later, task, patience); {
	case errors.Is(err, ErrReturned):
		transfer.fail(err, false)
		return err
	case err != nil: // nobody works twice meanwhile: the source or the target waits
		transfer.after.Go(func() { transfer.Finish(app, task) })
		if task.Placed == nil {
			return ErrReturned
		}
	}
	return nil
}

// wait says which device is waited for.
func (state *Progress) wait(device string) {
	if !state.Finished() {
		state.Trouble = device + " does not answer, trying again"
	}
}

func (transfer *Transfer) fail(err error, moved bool) {
	transfer.update(func(state *Progress) {
		state.Phase, state.Error, state.Trouble, state.Waiting, state.Moved = PhaseFailed, err.Error(), "", nil, moved
	})
}

// prepare brings everything to the target and puts it in place, its chats
// asleep. The agents of the source are then paused.
func (transfer *Transfer) prepare(ctx context.Context, task *errand) error {
	from, to := transfer.ends()
	fromName, toName := transfer.names()
	both, err := transfer.open(ctx)
	if err != nil {
		return err
	}
	if both.target.NotReady != "" && len(both.source.Working) > 0 {
		return named(toName, errors.New(both.target.NotReady))
	}
	// The agents work while most of it is sent, and again while what they
	// changed meanwhile is, if that was long.
	for range 3 {
		items := projectFiles(both.files)
		list, bytes := wants(items, both.target.Have)
		if err := room(items, bytes, both.target.Free); err != nil {
			return named(toName, err)
		}
		if bytes == 0 {
			break
		}
		transfer.phase(PhaseSending)
		if _, err := transfer.send(ctx, list, bytes); err != nil {
			return err
		}
		if bytes < 64<<20 || len(both.source.Working) == 0 {
			break
		}
		if both, err = transfer.open(ctx); err != nil {
			return err
		}
	}

	transfer.phase(PhaseWaiting)
	for {
		busy, err := retry(ctx, transfer, fromName, func(ctx context.Context) ([]string, error) { return from.Hold(ctx, task.ID, transfer.now.Load()) })
		if err != nil {
			return named(fromName, err)
		}
		transfer.update(func(state *Progress) { state.Waiting = busy })
		if len(busy) == 0 {
			break
		}
		if err := pause(ctx, 400*time.Millisecond); err != nil {
			return err
		}
	}
	// The source lets its agents go on when it does not hear of us.
	held, release := context.WithCancel(ctx)
	defer release()
	go func() {
		for pause(held, leaseLimit/8) == nil {
			asked, done := context.WithTimeout(held, max(10*time.Second, leaseLimit/8))
			from.Hold(asked, task.ID, true)
			done()
		}
	}()
	return transfer.deliver(ctx, task, both.target, fromName, toName, from, to)
}

// deliver sends what changed since the first look, and of the chats what the
// target, as it was last seen, does not have.
func (transfer *Transfer) deliver(ctx context.Context, task *errand, target Opened, fromName, toName string, from, to End) error {
	for try := 0; ; try++ {
		transfer.phase(PhaseLast)
		packed, err := retry(ctx, transfer, fromName, func(ctx context.Context) (Packed, error) {
			return from.Pack(ctx, task.ID, target.Accounts, target.Chats)
		})
		if err != nil {
			return named(fromName, err)
		}
		_, opening := transfer.openings()
		opening.Project, opening.Folder = path.Base(strings.ReplaceAll(packed.Inventory.Folder, `\`, "/")), packed.Inventory.Folder
		opening.Scope, opening.Scratch = packed.Scope, packed.Scratch
		for _, seat := range packed.Seats {
			opening.Chats = append(opening.Chats, seat.ID)
			for _, item := range seat.items() {
				opening.Pieces = append(opening.Pieces, item.pieces()...)
			}
		}
		target, err = retry(ctx, transfer, toName, func(ctx context.Context) (Opened, error) { return to.Open(ctx, opening) })
		if err != nil {
			return named(toName, err)
		}
		both := &sides{source: Opened{Scope: packed.Scope, Modes: packed.Modes}, target: target}
		both.compare(packed.Inventory)
		order := Order{Plan: both.plan, Files: both.files, Settings: packed.Settings, Packed: packed.Packed, Base: both.base, Modes: packed.Modes}
		order.Plan.Kept, order.Plan.SourceHashes, order.Plan.Copy = nil, nil, nil // for reports only
		order.Plan.TargetHashes = maps.Clone(order.Plan.TargetHashes)
		maps.DeleteFunc(order.Plan.TargetHashes, func(_, hash string) bool { return hash == "" }) // nothing is there
		for _, tree := range packed.Inventory.Worktrees {
			if slices.Contains(packed.Scope.Worktrees, tree.Name) {
				order.Worktrees = append(order.Worktrees, tree)
			}
		}
		items := projectFiles(both.files)
		for _, seat := range packed.Seats {
			order.Base.Chats[seat.ID] = seat.Revision
			order.Seats = append(order.Seats, seat)
			items = append(items, seat.items()...)
		}
		if target.NotReady != "" && slices.ContainsFunc(order.Seats, func(seat Seat) bool { return seat.Working || seat.Goal || len(seat.Queue) > 0 }) {
			return named(toName, errors.New(target.NotReady))
		}
		list, bytes := wants(items, target.Have)
		if err := room(items, bytes, target.Free); err != nil {
			return named(toName, err)
		}
		if missing, err := transfer.send(ctx, list, bytes); err != nil {
			return err
		} else if missing > 0 && try < 5 {
			continue // written by something else than the agents: look again
		}
		transfer.phase(PhasePlacing)
		placed, err := retry(ctx, transfer, toName, func(ctx context.Context) (Placed, error) { return to.Commit(ctx, task.ID, order) })
		if (errors.Is(err, ErrChanged) || errors.Is(err, ErrMissing)) && try < 5 {
			continue
		}
		if err != nil {
			return named(toName, err)
		}
		placed.Skipped = append(placed.Skipped, both.refused...)
		if !transfer.Keep {
			transfer.phase(PhaseChecking)
			expected := map[string]string{} // what was sent, and what was the same already
			for _, item := range order.Files {
				expected[item.Name] = item.Hash
			}
			for name, state := range packed.Inventory.Files {
				if target.Inventory.Files[name].Hash == state.Hash {
					expected[name] = state.Hash
				}
			}
			for _, name := range placed.Skipped {
				delete(expected, name)
			}
			if len(order.Worktrees) > 0 {
				delete(expected, ".git/info/exclude") // where .worktrees was added
			}
			wrong, err := retry(ctx, transfer, toName, func(ctx context.Context) ([]string, error) { return to.Verify(ctx, task.ID, expected) })
			if err != nil {
				return named(toName, err)
			}
			if len(wrong) > 0 {
				return fmt.Errorf("%s: %d file(s) are not as they were sent (%s)", toName, len(wrong), wrong[0])
			}
		}
		task.Placed, task.Base, task.Problem = &placed, order.Base, ""
		return transfer.Local.Transfers.setErrand(task.ID, task)
	}
}

// finish ends a transfer whose target has everything, or gives it up. Each
// step is asked until its device answers, for limit; then Resume goes on.
func (transfer *Transfer) finish(ctx context.Context, task *errand, limit time.Duration) error {
	from, to := transfer.ends()
	fromName, toName := transfer.names()
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	step := func(device string, do func(ctx context.Context) error) error {
		_, err := retry(ctx, transfer, device, func(ctx context.Context) (struct{}, error) { return struct{}{}, do(ctx) })
		return err
	}
	store := transfer.Local.Transfers
	drop := func() error {
		back := step(fromName, func(ctx context.Context) error { return from.Return(ctx, task.ID, task.Problem) })
		if back != nil && !errors.Is(back, errUnknown) {
			return back
		}
		if err := step(toName, func(ctx context.Context) error { return to.Drop(ctx, task.ID, false) }); err != nil && !errors.Is(err, errUnknown) {
			return err
		}
		return store.setErrand(task.ID, nil)
	}
	if task.Placed == nil {
		return drop()
	}
	if !task.Released {
		transfer.phase(PhaseStarting)
		err := step(fromName, func(ctx context.Context) error { return from.Release(ctx, task.ID, *task.Placed, task.Base) })
		if errors.Is(err, ErrReturned) || errors.Is(err, errUnknown) {
			// It did not hear of us for too long: the work went on there.
			task.Placed, task.Problem = nil, ErrReturned.Error()
			if err := store.setErrand(task.ID, task); err != nil {
				return err
			}
			transfer.fail(ErrReturned, false)
			if err := drop(); err != nil { // Finish asks again: the target must not keep its chats asleep
				return err
			}
			return ErrReturned
		}
		if err != nil {
			return err
		}
		task.Released = true
		if err := store.setErrand(task.ID, task); err != nil {
			return err
		}
	}
	if !task.Started {
		transfer.phase(PhaseStarting)
		if err := step(toName, func(ctx context.Context) error { return to.Start(ctx, task.ID) }); err != nil {
			transfer.update(func(state *Progress) { state.Trouble = toName + " does not answer: " + err.Error() })
			return err
		}
		task.Started = true
		if err := store.setErrand(task.ID, task); err != nil {
			return err
		}
	}
	report := "Now on " + toName
	if transfer.Progress().Again {
		report = "Up to date on " + toName
	}
	if !task.Keep {
		transfer.phase(PhaseRemoving)
		var erased Erased
		if err := step(fromName, func(ctx context.Context) (err error) { erased, err = from.Erase(ctx, task.ID); return err }); err != nil {
			transfer.update(func(state *Progress) { state.Trouble = fromName + ": " + err.Error() })
			return err
		}
		switch {
		case erased.Kept != "":
			report += fmt.Sprintf(". It also stays on %s: %s", fromName, erased.Kept)
		case erased.Bytes > 0:
			report += fmt.Sprintf(". %s freed on %s", core.ByteSize(erased.Bytes), fromName)
		}
	}
	if n := len(task.Placed.Conflicts); n > 0 {
		report += fmt.Sprintf(". The commits that only %s had are kept there under %s", toName, counted(n, "branch", "branches")+" of their own")
	}
	if n := len(task.Placed.Skipped); n > 0 {
		report += fmt.Sprintf(". %d file(s) cannot exist on %s: %s", n, toName, strings.Join(task.Placed.Skipped[:min(3, n)], ", "))
	}
	if err := store.setErrand(task.ID, nil); err != nil {
		return err
	}
	transfer.update(func(state *Progress) {
		state.Phase, state.Report, state.Folder, state.Trouble, state.Waiting = PhaseDone, report+".", task.Placed.Folder, "", nil
	})
	return nil
}

func pause(ctx context.Context, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// patience is how long a device may not answer before a transfer is given up,
// firstWait how soon it is asked again.
var (
	patience  = 3 * time.Minute
	firstWait = 500 * time.Millisecond
)

// retry asks a device again while it cannot be reached.
func retry[T any](ctx context.Context, transfer *Transfer, device string, ask func(context.Context) (T, error)) (T, error) {
	started, wait := time.Now(), firstWait
	for {
		result, err := ask(ctx)
		if err == nil || ctx.Err() != nil || !unreachable(err) || time.Since(started) > patience {
			if err == nil {
				transfer.update(func(state *Progress) { state.Trouble = "" })
			}
			return result, err
		}
		transfer.update(func(state *Progress) { state.wait(device) })
		if pause(ctx, wait) != nil {
			return result, err
		}
		wait = min(2*wait, 10*time.Second)
	}
}

// send brings pieces to the target, several batches at a time: with many
// small files a single request after the other mostly waits. missing says how
// many the source did not have any more.
func (transfer *Transfer) send(ctx context.Context, list []Want, bytes int64) (missing int, err error) {
	files := map[string]bool{}
	for _, want := range list {
		files[want.Name] = true
	}
	transfer.update(func(state *Progress) {
		state.Total += bytes
		state.Files += len(files)
	})
	from, to := transfer.ends()
	fromName, toName := transfer.names()
	const batchSize, batchCount = 8 << 20, 256
	batches := make(chan []Want)
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() {
		defer close(batches)
		for start := 0; start < len(list); {
			end, size := start, int64(0)
			for end < len(list) && end-start < batchCount && (end == start || size+list[end].Size <= batchSize) {
				size += list[end].Size
				end++
			}
			select {
			case batches <- list[start:end]:
			case <-ctx.Done():
				return
			}
			start = end
		}
	}()
	transfer.last.Store(time.Now().UnixNano())
	var workers sync.WaitGroup
	var lost atomic.Int64
	for range 4 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for batch := range batches {
				wait := firstWait
				for {
					stored, sent, err := transfer.batch(ctx, from, to, batch)
					if err == nil {
						transfer.last.Store(time.Now().UnixNano())
						var size int64
						for _, want := range batch {
							size += want.Size
						}
						transfer.count(size - sent) // what the source did not have counts as done
						lost.Add(int64(len(batch) - stored))
						break
					}
					transfer.count(-sent)
					if ctx.Err() != nil {
						return
					}
					if !unreachable(err) || time.Since(time.Unix(0, transfer.last.Load())) > patience {
						cancel(err)
						return
					}
					device := toName
					if transfer.Push == false {
						device = fromName
					}
					transfer.update(func(state *Progress) { state.wait(device) })
					if pause(ctx, wait) != nil {
						return
					}
					wait = min(2*wait, 10*time.Second)
				}
			}
		}()
	}
	workers.Wait()
	if err := context.Cause(ctx); err != nil {
		return 0, err
	}
	return int(lost.Load()), nil
}

func (transfer *Transfer) count(bytes int64) {
	transfer.mu.Lock()
	transfer.state.Bytes += bytes
	if bytes > 0 {
		transfer.state.Trouble = ""
		transfer.rate.add(time.Now(), bytes)
	}
	transfer.mu.Unlock()
}

// stall is how long a batch may bring nothing before it is asked again: a
// phone that left the network does not close its connections.
var stall = 45 * time.Second

// batch brings pieces from one device to the other. sent is how much of them
// went through, whether or not it worked.
func (transfer *Transfer) batch(ctx context.Context, from, to End, batch []Want) (stored int, sent int64, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var stalled atomic.Bool
	silent := time.AfterFunc(stall, func() { stalled.Store(true); cancel() })
	defer silent.Stop()
	reader, writer := io.Pipe()
	fetched := make(chan error, 1)
	go func() {
		err := from.Fetch(ctx, transfer.ID(), batch, writer)
		writer.CloseWithError(err)
		fetched <- err
	}()
	var through atomic.Int64
	hashes, err := to.Put(ctx, transfer.ID(), &counter{reader, func(n int) {
		silent.Reset(stall)
		through.Add(int64(n))
		transfer.count(int64(n))
	}})
	reader.CloseWithError(io.ErrClosedPipe)
	if fetchErr := <-fetched; fetchErr != nil && !errors.Is(fetchErr, io.ErrClosedPipe) {
		err = fetchErr // the cause, if both failed
	}
	if err != nil && stalled.Load() {
		err = errCut
	}
	return len(hashes), through.Load(), err
}

type counter struct {
	io.Reader
	read func(int)
}

func (counter *counter) Read(p []byte) (int, error) {
	n, err := counter.Reader.Read(p)
	if n > 0 {
		counter.read(n)
	}
	return n, err
}

// Resume takes up the transfers this device led when it stopped, and what it
// had started on its own side. told is given each one that goes on.
func (local *Local) Resume(ctx context.Context, name string, told func(*Transfer)) {
	local.recover()
	store := local.Transfers
	store.mu.Lock()
	store.loadLocked()
	tasks := slices.Collect(maps.Values(store.errands))
	store.mu.Unlock()
	for _, saved := range tasks {
		task := *saved
		transfer := &Transfer{Local: local, Peer: task.Peer, Name: name, PeerName: task.PeerName, Push: task.Push, Keep: task.Keep, Title: task.Title, id: task.ID}
		if task.Placed != nil {
			told(transfer)
		}
		go transfer.Finish(ctx, &task)
	}
}

// Finish asks for the last steps of a transfer until both devices did them.
func (transfer *Transfer) Finish(ctx context.Context, task *errand) {
	refused := 0
	for wait := 10 * firstWait; ; wait = min(2*wait, 5*time.Minute) {
		err := transfer.finish(ctx, task, patience)
		switch {
		case err == nil || ctx.Err() != nil:
			return
		case errors.Is(err, ErrReturned):
			transfer.fail(err, false)
			return
		case unreachable(err):
			refused = 0
		default:
			refused++ // it answers, but cannot: a full disk may still be emptied
		}
		if refused > 8 || time.Since(task.At) > recordLimit {
			transfer.Local.Transfers.setErrand(task.ID, nil)
			transfer.fail(err, task.Released)
			return
		}
		if pause(ctx, wait) != nil {
			return
		}
	}
}

// recover ends what this device was doing for a transfer when it stopped.
func (local *Local) recover() {
	store := local.Transfers
	store.mu.Lock()
	store.loadLocked()
	records := slices.Collect(maps.Values(store.records))
	store.mu.Unlock()
	for _, kept := range records {
		if !kept.Leaves && kept.State == stateOpen {
			local.unhalt(kept)
		}
		switch {
		case kept.Leaves && (kept.State == stateHeld || kept.State == stateOpen):
			gone := slices.ContainsFunc(local.Host.Passengers(nil, kept.Seats), func(chat Passenger) bool {
				return chat.Away != nil && chat.Away.Transfer == kept.ID && chat.Away.State == Gone || chat.Twin != nil && chat.Twin.Transfer == kept.ID
			})
			if gone { // stopped while it wrote that they left
				store.change(kept, func() { kept.State = stateReleased })
				local.wake(kept.ID, kept.Beside, "")
				continue
			}
			local.giveBack(kept.ID, "1loop was closed during the transfer", false)
		case kept.Leaves && kept.State == stateReturned: // stopped before the chats that went on were saved
			local.wake(kept.ID, append(slices.Clone(kept.Seats), kept.Beside...), "1loop was closed during the transfer")
		case kept.Leaves && kept.State == stateReleased:
			local.wake(kept.ID, kept.Beside, "")
			if kept.Keep || kept.Stays != "" { // stopped before they were free
				local.free(kept, kept.Seats)
			}
		case kept.State == stateStarted:
			local.start(kept)
		case kept.State == stateErasing:
			local.Erase(context.Background(), kept.ID)
		case kept.State == statePlacing:
			kept.mu.Lock()
			local.place(kept)
			kept.mu.Unlock()
		case !kept.Leaves && (kept.State == stateOpen || kept.State == stateDropped) && time.Since(kept.At) > stagingLimit:
			removeAll(kept.staging())
			store.change(kept, func() { kept.State = stateDropped })
		}
	}
}

// stagingLimit is how long what arrived of a transfer given up waits for the
// next try.
const stagingLimit = 7 * 24 * time.Hour
