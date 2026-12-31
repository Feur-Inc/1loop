// SPDX-License-Identifier: MPL-2.0

package server

// The headless server's state: chats, settings and paired devices, kept as
// private JSON files in its data directory, and the runs of its agent loop.

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"1loop/internal/agent"
	"1loop/internal/browser"
	"1loop/internal/core"
	"1loop/internal/loopy/engine"
	"1loop/internal/platform"
	"1loop/internal/remoteapi"
	"1loop/internal/sshmachine"
	"1loop/internal/usage"
)

type serverChat struct {
	ID       string              `json:"id"`
	Title    string              `json:"title"`
	Config   agent.Config        `json:"config"`
	History  []agent.Message     `json:"history"`
	Items    []agent.ChatItem    `json:"items"`
	Version  string              `json:"version,omitempty"`
	Versions []agent.ChatVersion `json:"versions,omitempty"`
	Todo     *agent.TodoState    `json:"todo"`
	Goal     *agent.GoalState    `json:"goal,omitempty"` // its /goal (agent/goal.go)
	Cache    *agent.ContextCache `json:"contextCache,omitempty"`
	// Compaction is the one interrupted, and the last ones made (#128).
	Compaction *agent.CompactionState `json:"compaction,omitempty"`
	// ContextUsage is Claude Code's last count of the window by category.
	ContextUsage *agent.ContextUsage     `json:"contextUsage,omitempty"`
	grants       *agent.PermissionGrants // what request_permissions granted, until the server stops
	review       *agent.ReviewSession    // the Auto mode reviewer's conversation, until the server stops
	tasks        *agent.BackgroundTasks  // shell commands run in the background, until the server stops
	Browsers     []browser.Info          `json:"browsers,omitempty"`
	// Subchat links a subchat to the chat that started it (subchats.go).
	Subchat *agent.SubchatLink `json:"subchat,omitempty"`
	// ReportTo: the chats whose message caused the running turn, told when
	// it ends (chats.go). Saved, so a turn cut off by a restart shows so.
	ReportTo []string `json:"reportTo,omitempty"`
	// Working: a turn was running at the last save. Still set when the
	// server starts, the turn was cut off (agent.CutOffTurn, #584).
	Working bool `json:"working,omitempty"`
	// Resumed: 1loop resumed the chat after a restart cut its turn off,
	// and that turn has not ended yet: cut off again, it waits for a message.
	Resumed       bool `json:"resumed,omitempty"`
	hops          int  // messages between chats since the user last wrote (agent.TurnHops)
	run           *serverRun
	moving        bool // paused to move to another device: it starts nothing (chat_move.go)
	tabs          []*serverTab
	session       *browser.Session
	queue, steer  []agent.Message
	QueuedSubchat *agent.Message  `json:"queuedSubchat,omitempty"` // initial brief waiting in server.subchatQueue (#649)
	QueuedReason  string          `json:"queuedReason,omitempty"`  // why QueuedSubchat is waiting (#649)
	handoff       *pendingHandoff // how the next turn's new model receives the chat
}

type serverRun struct {
	capabilities chan struct{}
	cancel       context.CancelFunc
	calls        map[string]int
	states       map[int]string
	index        int
	used         int
	pause        *agent.PauseSignal
	ended        chan struct{} // closed once the run is over
	paused       bool          // it ended between two steps, to move
	label, mark  string
	tool         string // executing now, from tool_exec to its tool_result
	approval     *remoteapi.Approval
	question     *remoteapi.Question
	limit        agent.Activity // a usage limit wait, counted down in label (countLimitDown)
}

type serverSettings struct {
	Projects          []string           `json:"projects"`
	Config            agent.Config       `json:"config"`
	Connections       []agent.Connection `json:"connections"`
	Keys              map[string]string  `json:"keys"`
	UserInstructions  string             `json:"userInstructions"`
	ApprovalMode      string             `json:"approvalMode"`
	ClassicCompaction bool               `json:"classicCompaction"`
	MemoryOff         bool               `json:"memoryOff,omitempty"`
	WrapUpOff         bool               `json:"wrapUpOff,omitempty"`
	AutoResume        *agent.AutoResume  `json:"autoResume,omitempty"`
	NamingModel       *agent.NamingModel `json:"namingModel,omitempty"`
	MaxSubchats       int                `json:"maxSubchats,omitempty"` // 0 = automatic from machine memory (#649)
	// Worktrees of the projects, by folder: their chats belong to the project.
	Worktrees map[string]string `json:"worktrees,omitempty"`
	// SSH machines (machines.go), and the projects that are folders of one.
	SSHMachines     []serverMachine   `json:"sshMachines,omitempty"`
	ProjectMachines map[string]string `json:"projectMachines,omitempty"`
	// Projects' environment variables (#408), by project folder.
	ProjectEnv map[string]map[string]string `json:"projectEnv,omitempty"`
	// ProjectModels: each project's default model for its new chats (project_model.go).
	ProjectModels map[string]remoteapi.ProjectModel `json:"projectModels,omitempty"`
	// The sidebar's order of its projects and chats, for every client (#699).
	Sidebar *remoteapi.SidebarOrder `json:"sidebar,omitempty"`
}

type headlessServer struct {
	mu                         sync.Mutex
	loopyMu                    sync.Mutex // Loopy (loopy.go), woken on first use
	loopy                      *engine.Engine
	loopyClosed                bool
	loopyOnce                  sync.Once
	loopyEvents                chan func()
	loopyBrowser               *browser.Engine // Loopy's own
	adminReady                 atomic.Bool     // its admin socket listens: "1loop-server pair" reaches it
	usage                      *usage.Ledger   // every model call's tokens (internal/usage)
	prices                     *usage.Prices
	terminalRevision           uint64
	closing                    bool
	ctx                        context.Context
	shutdown                   context.CancelFunc
	backend                    *agent.App
	engine                     *browser.Engine
	lenders                    *browserLenders // the paired clients lending their browser (lent_browser.go)
	name, root, dir            string
	projects                   []string
	worktrees                  map[string]string                 // worktree folder → project (worktrees.go)
	machines                   []serverMachine                   // SSH machines (machines.go)
	projectMachines            map[string]string                 // project folder there → machine ID
	projectEnv                 map[string]map[string]string      // project folder → its environment variables (project_env.go)
	projectModels              map[string]remoteapi.ProjectModel // project folder → its new chats' model (project_model.go)
	connected                  map[string]*sshmachine.Machine    // machines used since the start, by ID
	trust                      *hostTrust
	cfg                        agent.Config
	connections                []agent.Connection
	keys                       map[string]string
	instructions, approvalMode string
	classic                    bool
	memoryOff                  bool                   // the agent's memory tool turned off
	wrapUpOff                  bool                   // the next-step card (wrap_up tool) turned off
	autoResume                 *agent.AutoResume      // what a rate limit does to a run, for every chat
	namingModel                *agent.NamingModel     // the model that names new chats, nil for none
	maxSubchats                int                    // 0 = automatic from machine memory (#649)
	sidebar                    remoteapi.SidebarOrder // pinned projects and chats, and their ranks (#699)
	readMemory                 func() platform.MemoryStatus
	subchatQueue               []*serverChat // subchats waiting for a slot or memory (#649)
	subchatQueueTimer          *time.Timer
	subchatQueuePoll           time.Duration
	panelHomes                 map[string]*serverChat // project panels before the first prompt; not persisted
	chats                      []*serverChat
	devices                    []remoteapi.PairedDevice
	pairing                    *remoteapi.PairingBook // the pairings waiting (security.go)
	hub                        *remoteapi.Events      // the clients' event and browser streams
	choices                    map[string]agent.ModelChoice
	modelReload                sync.Mutex
	modelRevision              uint64
	modelProblems              map[string]string
	limitsCache                map[string]agent.AccountLimits
	logins                     map[string]*mobileLogin
	claudeLogin                *mobileLogin
	loading                    bool
	local                      bool
	bridge                     *mobileBridge
	phoneAvailable             atomic.Bool
	saveTimer                  *time.Timer
	saveLock                   sync.Mutex // one state write at a time, the newest last
	saveCount, saveDone        int        // states taken (under mu), the newest written (under saveLock)
	// Local phone mode: the phone app's token hash, apart from the paired
	// network devices, and the network listener while the phone is shared.
	localHash   string
	sharing     *http.Server
	sharingPort int
	fingerprint string
	handler     http.Handler
	tlsConfig   *tls.Config
	webDir      string // the browser client, served at /app/ (web.go)
	// While no device is paired: the secret of the one-time setup link,
	// which pairs the first device without the console (security.go).
	setup     string
	setupPort int
	// proxied: a reverse proxy reaches it over plain HTTP (-http-listen),
	// so the setup link names the proxy's address (proxy.go).
	proxied bool
	// Changes waiting for the next flush to the clients: a streamed answer
	// reaches them at most ten times a second, as the desktop sends it.
	pending  map[*serverChat]map[int]bool
	flushing bool
	installs map[string]*installJob // Install Chromium / Claude Code (install.go)
	// The turns the last stop cut off, resumed and reported once the
	// models are loaded (resumeCutOffLocked).
	cutOffs []cutOffTurn
}

func newHeadlessServer(ctx context.Context, root, dir, configPath string) (*headlessServer, error) {
	host, _ := os.Hostname()
	server := &headlessServer{
		ctx:              ctx,
		name:             host,
		root:             root,
		dir:              dir,
		usage:            usage.Open(filepath.Join(dir, "usage.jsonl")),
		prices:           usage.OpenPrices(filepath.Join(dir, "usage-prices.json")),
		backend:          &agent.App{Approvals: map[string]chan agent.ApprovalAnswer{}},
		keys:             map[string]string{},
		pairing:          &remoteapi.PairingBook{Slots: maxPendingPairings, PerClient: pairingsPerAddress, Approval: true},
		hub:              remoteapi.NewEvents(ctx),
		choices:          map[string]agent.ModelChoice{},
		approvalMode:     "approval",
		loading:          true,
		trust:            &hostTrust{out: os.Stderr},
		cfg:              agent.Config{Provider: "compatible", Workspace: root},
		readMemory:       platform.ReadMemory,
		subchatQueuePoll: defaultSubchatQueuePoll,
	}
	var err error
	if server.chats, server.devices, err = readServerState(filepath.Join(dir, "state.json")); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	customConfig := configPath != ""
	if configPath == "" {
		configPath = filepath.Join(dir, "config.json")
	}
	data, err := os.ReadFile(configPath)
	if err == nil {
		var settings serverSettings
		if err = json.Unmarshal(data, &settings); err != nil {
			return nil, err
		}
		server.projects = settings.Projects
		server.worktrees = settings.Worktrees
		server.machines = settings.SSHMachines
		server.projectMachines = settings.ProjectMachines
		server.projectEnv = settings.ProjectEnv
		server.projectModels = settings.ProjectModels
		server.cfg = settings.Config
		server.connections = settings.Connections
		if settings.Keys != nil {
			server.keys = settings.Keys
		}
		server.instructions = settings.UserInstructions
		server.classic = settings.ClassicCompaction
		server.memoryOff = settings.MemoryOff
		server.wrapUpOff = settings.WrapUpOff
		server.autoResume = agent.SavedAutoResume(settings.AutoResume)
		server.namingModel = settings.NamingModel
		server.maxSubchats = settings.MaxSubchats
		if settings.Sidebar != nil {
			server.sidebar = *settings.Sidebar
		}
		if settings.ApprovalMode != "" {
			server.approvalMode = settings.ApprovalMode
		}
	} else if customConfig || !os.IsNotExist(err) {
		return nil, err
	}
	if server.projects == nil {
		server.projects = []string{root}
	}
	if !slices.Contains(server.projects, server.cfg.Workspace) && server.worktrees[server.cfg.Workspace] == "" {
		server.cfg.Workspace = ""
		if len(server.projects) > 0 {
			server.cfg.Workspace = server.projects[0]
		}
	}
	if server.connections == nil && (server.cfg.Model != "" || server.cfg.BaseURL != "") {
		server.connections = []agent.Connection{{
			ID:        core.Identifier(),
			Name:      agent.ProviderName(server.cfg.Provider),
			Provider:  server.cfg.Provider,
			BaseURL:   server.cfg.BaseURL,
			Enabled:   true,
			AllModels: true,
		}}
		server.cfg.ConnectionID = server.connections[0].ID
	}
	browser.BrowserProfileOverride = filepath.Join(dir, "browser") // and Install Chromium's, beside it
	agent.ClaudeInstallDir = filepath.Join(dir, "claude-code")
	server.engine = browser.NewBrowserEngine(ctx)
	server.lenders = &browserLenders{changed: server.lentBrowserChanged}
	server.engine.Remote = server.lenders
	for _, chat := range server.chats {
		if chat.Config.Workspace == "" {
			chat.Config.Workspace = root
		}
		if !chat.Config.InScratch() && !slices.Contains(server.projects, chat.Config.Workspace) && server.worktrees[chat.Config.Workspace] == "" {
			server.projects = append(server.projects, chat.Config.Workspace)
		}
		if chat.Todo == nil {
			chat.Todo = &agent.TodoState{}
		}
		if chat.Cache == nil {
			chat.Cache = &agent.ContextCache{}
		}
		if chat.Compaction == nil {
			chat.Compaction = &agent.CompactionState{}
		}
		chat.Versions = agent.ExpandVersions(chat.Versions, chat.History, chat.Items)
		// A queued subchat has not started its turn yet: keep its brief and
		// ReportTo and re-enqueue it instead of marking it interrupted (#649).
		if chat.QueuedSubchat != nil {
			server.subchatQueue = append(server.subchatQueue, chat)
			chat.Working, chat.Resumed = false, false
			continue
		}
		// A turn that was working (or, saved before Working, reporting) was
		// cut off: it shows so at once, and goes on or is told once the
		// models are loaded (#584).
		if cutOff := chat.Working || len(chat.ReportTo) > 0; cutOff {
			resume := chat.Subchat != nil || len(chat.ReportTo) > 0
			turn := agent.CutOffTurn(chat.Config, serverRestarted, resume, chat.Resumed)
			server.addLocked(chat, turn.Item)
			server.cutOffs = append(server.cutOffs, cutOffTurn{chat: chat, reportTo: chat.ReportTo, resume: turn.Resume})
			chat.Subchat.Restored(true)
		}
		chat.Working, chat.Resumed = false, false
		chat.ReportTo = nil
	}
	return server, nil
}

func (server *headlessServer) saveLocked() error {
	return server.stateLocked()()
}

// saveOutsideLocked saves the state with server.mu released while it is
// encoded and written (#520), and takes the lock back: whoever calls it
// must check, after it, what another request may have changed meanwhile.
func (server *headlessServer) saveOutsideLocked() error {
	write := server.stateLocked()
	server.mu.Unlock()
	defer server.mu.Lock()
	return write()
}

// stateLocked takes the state to save, under the lock, and returns what
// writes it: encoding and writing every chat can take seconds, during which
// the phone's requests and the agents' events must not wait for the lock.
func (server *headlessServer) stateLocked() (write func() error) {
	for _, chat := range server.chats {
		// Unopened chats still hold their saved tabs; no live session owns them yet.
		if chat.session == nil {
			continue
		}
		chat.Browsers = nil
		for _, tab := range chat.tabs {
			if tab.browser != nil {
				chat.Browsers = append(chat.Browsers, tab.browser.Snapshot())
			}
		}
	}
	// Messages are never edited in place: copying the lists is enough.
	chats := make([]*serverChat, len(server.chats))
	for i, chat := range server.chats {
		var queued *agent.Message
		if chat.QueuedSubchat != nil {
			msg := *chat.QueuedSubchat
			queued = &msg
		}
		chats[i] = &serverChat{ID: chat.ID, Title: chat.Title, Config: chat.Config, History: append([]agent.Message{}, chat.History...),
			Items: append([]agent.ChatItem{}, chat.Items...), Version: chat.Version, Versions: agent.CopyVersions(chat.Versions),
			Todo: chat.Todo.Copy(), Goal: chat.Goal.Copy(), Cache: chat.Cache.Copy(), Compaction: chat.Compaction.Copy(), ContextUsage: chat.ContextUsage, Browsers: append([]browser.Info{}, chat.Browsers...),
			Subchat: chat.Subchat.Copy(), ReportTo: append([]string(nil), chat.ReportTo...), // its parent: forgetting it detached every subchat on restart (#356)
			Working: chat.Working, Resumed: chat.Resumed, QueuedSubchat: queued, QueuedReason: chat.QueuedReason}
	}
	devices := append([]remoteapi.PairedDevice{}, server.devices...)
	server.saveCount++
	count, path := server.saveCount, filepath.Join(server.dir, "state.json")
	return func() error {
		server.saveLock.Lock()
		defer server.saveLock.Unlock()
		if count < server.saveDone {
			return nil // a newer state is already on disk
		}
		server.saveDone = count
		blobs := core.NewBlobStore(filepath.Join(filepath.Dir(path), "blobs")).BeginPass()
		err := core.WriteFileStreamed(path, 0600, false, func(w io.Writer) error { return writeServerState(w, chats, devices, blobs) })
		if err == nil {
			blobs.Prune()
		}
		return err
	}
}

// writeServerState writes the state, message by message (agent.WriteChatJSON):
// encoded whole, it took several times its size in memory at every save.
func writeServerState(w io.Writer, chats []*serverChat, devices []remoteapi.PairedDevice, blobs *core.BlobPass) error {
	writer := core.NewJSONWriter(w)
	writer.SetBlobs(blobs)
	writer.Raw([]byte(`{"chats":`))
	core.WriteJSONList(writer, chats, func(chat **serverChat) {
		copied := **chat
		copied.Versions = agent.CompactVersions(copied.Versions, copied.History, copied.Items)
		agent.WriteChatJSON(writer, &copied, &copied.History, &copied.Items, &copied.Versions)
	})
	writer.Raw([]byte(`,"devices":`))
	writer.Value(devices)
	writer.Raw([]byte{'}'})
	return writer.Err()
}

// readServerState reads it the same way; what is found several times (a
// picture, a tool's output) is kept once.
func readServerState(path string) (chats []*serverChat, devices []remoteapi.PairedDevice, err error) {
	type savedServer struct {
		Chats   []*serverChat
		Devices []remoteapi.PairedDevice
	}
	blobs := core.NewBlobStore(filepath.Join(filepath.Dir(path), "blobs"))
	var saved savedServer
	err = func() error {
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		reader := core.NewJSONReader(file)
		reader.SetBlobs(blobs)
		rest, err := reader.Object(map[string]func() error{"chats": func() (err error) {
			saved.Chats, err = core.ReadJSONList(reader, func(read **serverChat) error {
				chat := &serverChat{}
				null, err := agent.ReadChatJSON(reader, chat, &chat.History, &chat.Items, &chat.Versions)
				if !null {
					*read = chat
				}
				return err
			})
			return err
		}})
		if err == nil && rest != nil {
			err = json.Unmarshal(rest, &saved)
		}
		if err == nil {
			err = reader.End()
		}
		return err
	}()
	if err != nil && !os.IsNotExist(err) {
		// What is wrong with it is encoding/json's to say, from the whole file.
		var data []byte
		if data, err = os.ReadFile(path); err == nil {
			saved = savedServer{}
			if err = json.Unmarshal(data, &saved); err == nil {
				for _, chat := range saved.Chats {
					if chat != nil {
						agent.HydrateChatBlobs(blobs, chat.History, chat.Items, chat.Versions)
					}
				}
			}
		}
	}
	return saved.Chats, saved.Devices, err
}

func (server *headlessServer) scheduleSaveLocked() {
	if server.saveTimer != nil {
		server.saveTimer.Stop()
	}
	server.saveTimer = time.AfterFunc(400*time.Millisecond, func() {
		server.mu.Lock()
		write := server.stateLocked()
		server.mu.Unlock()
		if err := write(); err != nil {
			fmt.Fprintln(os.Stderr, "Save:", err)
		}
	})
}

func (server *headlessServer) close() {
	server.closeLoopy()
	server.mu.Lock()
	server.closing = true
	shared := server.sharing
	server.sharing = nil
	if server.saveTimer != nil {
		server.saveTimer.Stop()
	}
	if server.subchatQueueTimer != nil {
		server.subchatQueueTimer.Stop()
		server.subchatQueueTimer = nil
	}
	for _, chat := range server.chats {
		if chat.run != nil {
			chat.run.cancel()
		}
		chat.tasks.StopAll() // a background server must not outlive this one
	}
	agent.StopEveryClaude()
	if err := server.saveLocked(); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	var tabs []*serverTab
	for _, chat := range server.panelContextsLocked() {
		tabs = append(tabs, chat.tabs...)
		chat.tabs = nil
	}
	server.disconnectStreamsLocked()
	server.mu.Unlock()
	if shared != nil {
		shared.Close()
	}
	server.lenders.close()
	for _, tab := range tabs {
		tab.close()
	}
	server.engine.Cancel()
	server.engine.WaitClosed()
}

func (server *headlessServer) chatLocked(id string) *serverChat {
	for _, chat := range server.chats {
		if chat.ID == id {
			return chat
		}
	}
	return nil
}

func (server *headlessServer) loadModels() {
	server.modelReload.Lock()
	defer server.modelReload.Unlock()
	server.mu.Lock()
	connections := append([]agent.Connection(nil), server.connections...)
	keys := make(map[string]string, len(server.keys))
	for id, key := range server.keys {
		keys[id] = key
	}
	revision := server.modelRevision
	previous := server.choices
	server.mu.Unlock()
	choices := map[string]agent.ModelChoice{}
	problems := map[string]string{}
	for _, connection := range connections {
		if !connection.Enabled {
			continue
		}
		rows, err := server.backend.ConnectionModels(server.ctx, connection, keys[connection.ID])
		server.prices.Learn(agent.ListedPrices(rows)) // what the catalog says its models cost
		if err != nil {
			fmt.Fprintf(os.Stderr, "Models unavailable for %q: %v\n", connection.Name, err)
			problems[connection.ID] = "Models unavailable"
			for _, choice := range previous {
				if choice.Connection.ID == connection.ID && connection.Includes(choice.ID) {
					choice.Connection = connection
					choices[choice.ID+" · "+connection.Name] = choice
				}
			}
			continue
		}
		for _, choice := range rows {
			if connection.Includes(choice.ID) {
				choices[choice.ID+" · "+connection.Name] = choice
			}
		}
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.modelRevision != revision {
		return
	}
	server.choices = choices
	normalize := func(cfg *agent.Config) {
		for _, choice := range choices {
			if cfg.Model == "default" && choice.ID == cfg.Model && choice.Connection.ID == cfg.ConnectionID {
				cfg.DefaultPreset = len(choice.Connection.DefaultModels) > 0
				if cfg.DefaultPreset && !agent.Contains(choice.Efforts, cfg.Effort) {
					cfg.Effort = choice.DefaultEffort
				}
			}
		}
	}
	normalize(&server.cfg)
	for _, chat := range server.chats {
		normalize(&chat.Config)
	}
	server.modelProblems = problems
	server.loading = false
	if server.cfg.Model == "" {
		for _, choice := range choices {
			server.cfg = server.configFor(choice, server.cfg)
			break
		}
	}
	server.broadcastLocked("settings", server.settingsLocked())
	if server.bridge != nil {
		// Local phone can open a saved chat before its accounts finish loading.
		for _, chat := range server.chats {
			server.broadcastLocked("meta", server.metaLocked(chat))
		}
	}
}

func (server *headlessServer) configFor(choice agent.ModelChoice, previous agent.Config) agent.Config {
	workspace := previous.Workspace
	if workspace == "" {
		workspace = server.root
	}
	cfg := choice.Connection.Config(workspace)
	cfg.Model = choice.ID
	cfg.DefaultPreset = choice.IsDefaultPreset()
	cfg.Effort = previous.Effort
	cfg.ServiceTier = agent.TierFor(choice, previous.ServiceTier)
	cfg.ReasoningMode = choice.ReasoningMode
	cfg.InheritSession(previous)
	cfg.RanWith = previous.RanWith // its next turn knows the model changed
	if cfg.RanWith == nil && previous.Provider != "" && previous.Model != "" {
		identity := agent.IdentityOf(previous)
		cfg.RanWith = &identity
	}
	if cfg.ConnectionID == previous.ConnectionID && cfg.Model == previous.Model {
		cfg.Home = previous.Home // not another choice: the chat still goes back to its own
	}

	if !agent.Contains(choice.Efforts, cfg.Effort) {
		cfg.Effort = choice.DefaultEffort
	}
	options := choice.Connection.ModelOptions[choice.ID]
	cfg.Parameters = agent.MergeOptions(cfg.Parameters, options.Parameters)
	cfg.Routing = agent.MergeOptions(cfg.Routing, options.Provider)
	return cfg
}

func (server *headlessServer) labelLocked(cfg agent.Config) string {
	for label, choice := range server.choices {
		if choice.ID == cfg.Model && choice.Connection.ID == cfg.ConnectionID {
			return label
		}
	}
	return cfg.Model
}

func (server *headlessServer) settingsLocked() map[string]any {
	models := []remoteapi.Model{}
	for label, choice := range server.choices {
		model := remoteapi.Model{ID: choice.ID, Label: label, Name: choice.Display(), Detail: choice.Connection.Name, Account: choice.Connection.ID, Family: agent.FamilyOf(choice).Name, Efforts: []remoteapi.Effort{}, DefaultEffort: choice.DefaultEffort, ServiceTiers: choice.ServiceTiers, DefaultServiceTier: choice.DefaultServiceTier}
		if connection, ok := server.connectionLocked(choice.Connection.ID); ok {
			model.CompactAt = connection.ModelOptions[choice.ID].CompactAt
			cfg := connection.Config("")
			cfg.Model = choice.ID
			model.CompactDefault, _ = agent.CompactDefault(cfg)
			model.CompactHelp = agent.CompactHelp(cfg)
			model.CompactSupported = !choice.IsDefaultPreset()
		}
		for _, effort := range choice.Efforts {
			model.Efforts = append(model.Efforts, remoteapi.Effort{Value: effort, Label: agent.EffortLabel(effort), About: choice.DefaultAbout(effort)})
		}
		models = append(models, model)
	}
	slices.SortFunc(models, func(left, right remoteapi.Model) int {
		if left.Account != right.Account {
			return strings.Compare(left.Account, right.Account)
		}
		if order := agent.CompareModels(server.choices[left.Label], server.choices[right.Label]); order != 0 {
			return order
		}
		return strings.Compare(left.Label, right.Label)
	})
	accounts := []remoteapi.Account{}
	for _, connection := range server.connections {
		if connection.Enabled {
			accounts = append(accounts, remoteapi.Account{ID: connection.ID, Name: connection.Name, Provider: connection.Provider, Kind: agent.ProviderName(connection.Provider), Problem: server.modelProblems[connection.ID], DefaultModels: connection.DefaultModels})
		}
	}
	return map[string]any{
		"defaultPresets":      true,
		"autoResume":          server.autoResume,
		"resumePlan":          true, // it follows AutoResume.Plan
		"namingModel":         server.namingModel,
		"maxSubchats":         server.maxSubchats,
		"defaultMaxSubchats":  server.defaultMaxSubchats(),
		"memoryTotalBytes":    server.memoryStatus().TotalBytes,
		"userPreferences":     server.instructions,
		"preferencesEditable": true,
		"memory":              !server.memoryOff,
		"wrapUp":              !server.wrapUpOff,
		"dynamicCompaction":   !server.classic,
		"models":              models,
		"accounts":            accounts,
		"model":               server.labelLocked(server.cfg),
		"effort":              server.cfg.Effort,
		"tier":                server.cfg.ServiceTier,
		"window":              agent.ModelContextWindow(server.resolveModelLocked(server.cfg)),
		"approvalMode":        server.approvalMode,
		"autoMode":            agent.AutoModeOffered(server.cfg),
		"loading":             server.loading,
		"computerUse":         false,
		"messageVersions":     true,
		"attachments":         true,
	}
}

// chatsEventLocked is the "chats" event: the chats and the sidebar's order.
func (server *headlessServer) chatsEventLocked() map[string]any {
	return map[string]any{"chats": server.summariesLocked(), "sidebar": server.sidebarLocked()}
}

// sidebarLocked is the sidebar's order as clients read it: never null,
// cloned so callers can marshal it after releasing server.mu.
func (server *headlessServer) sidebarLocked() remoteapi.SidebarOrder {
	order := remoteapi.SidebarOrder{
		Pinned: slices.Clone(server.sidebar.Pinned),
		Rank:   maps.Clone(server.sidebar.Rank),
	}
	if order.Pinned == nil {
		order.Pinned = []string{}
	}
	if order.Rank == nil {
		order.Rank = map[string]int64{}
	}
	return order
}

func (server *headlessServer) summariesLocked() []remoteapi.Chat {
	out := []remoteapi.Chat{}
	for _, chat := range server.chats {
		status, blocked := agent.WrapUpStatus(chat.Items)
		summary := remoteapi.Chat{ID: chat.ID, Title: chat.Title, Workspace: chat.Config.Workspace, Scratch: chat.Config.InScratch(), Machine: server.machineLabelLocked(chat.Config.MachineID), Running: chat.run != nil, Queued: chat.QueuedSubchat != nil, Items: len(chat.Items), Status: status, Blocked: blocked}
		if chat.Subchat != nil {
			summary.Parent, summary.Ended = chat.Subchat.Parent, chat.Subchat.Ended
			if server.subchatWorktreeLocked(chat) != "" {
				summary.Branch = chat.Subchat.Branch
			}
		}
		out = append(out, summary)
	}
	return out
}

func (server *headlessServer) metaLocked(chat *serverChat) remoteapi.Meta {
	meta := remoteapi.Meta{
		Chat:    chat.ID,
		Title:   chat.Title,
		Running: chat.run != nil,
		Items:   len(chat.Items),
		Queue:   []string{},
		Steer:   []string{},
		Model:   server.labelLocked(chat.Config),
		Effort:  chat.Config.Effort,
		Tier:    chat.Config.ServiceTier,
		Window:  agent.ModelContextWindow(server.resolveModelLocked(chat.Config)),
		Todo:    []remoteapi.Todo{},
		Tasks:   append([]agent.BackgroundTaskInfo{}, chat.tasks.Snapshot()...),
	}
	meta.Provider = chat.Config.Provider
	for _, m := range chat.queue {
		meta.Queue = append(meta.Queue, m.Typed())
	}
	for _, m := range chat.steer {
		meta.Steer = append(meta.Steer, m.Typed())
	}
	for _, task := range chat.Todo.Snapshot() {
		item := remoteapi.Todo{ID: task.ID, Text: task.Text, Status: task.Status}
		if task.StartedAt != nil {
			item.Started = task.StartedAt.UnixMilli()
		}
		if task.CompletedAt != nil {
			item.Completed = task.CompletedAt.UnixMilli()
		}
		meta.Todo = append(meta.Todo, item)
	}
	meta.Goal = remoteapi.GoalOf(chat.Goal.Snapshot())
	meta.Used = agent.HistoryEstimate(chat.History) + agent.ContextOverhead(chat.Config)
	if chat.Config.Provider == "claudecode" && chat.ContextUsage != nil {
		meta.Used = chat.ContextUsage.Used // Claude Code keeps its own history
	}
	if chat.run != nil {
		meta.Label, meta.Mark, meta.Approval, meta.Question = chat.run.label, chat.run.mark, chat.run.approval, chat.run.question
		meta.Tool = chat.run.tool
		if chat.run.used > 0 {
			meta.Used = chat.run.used
		}
	} else if chat.QueuedSubchat != nil {
		meta.Label, meta.Mark = queuedSubchatLabel(chat.QueuedReason), "wait"
	}
	if parent := server.parentLocked(chat); parent != nil {
		meta.Parent, meta.ParentTitle = parent.ID, parent.Title
	}
	for _, sub := range server.subchatsLocked(chat) {
		meta.Subchats = append(meta.Subchats, server.subchatInfoLocked(sub))
	}
	meta.ContextStatus = agent.TaskContextText(chat.Config, meta.Used, meta.Window, server.classic, meta.Mark)
	meta.ContextUsage = agent.ChatContextUsage(chat.Config, chat.History, chat.ContextUsage, server.classic).Summary()
	meta.Spent = server.usage.ChatSpend(server.prices, chat.ID)
	return meta
}

func (server *headlessServer) itemLocked(chat *serverChat, index int) remoteapi.Item {
	state := chat.branching()
	if chat.Items[index].ID == "" { // the whole chat: per item, a page cost its square
		state.IdentifyMessages()
		chat.applyBranch(state)
	}
	item := chat.Items[index]
	out := remoteapi.Item{
		ID:       item.ID,
		Versions: remoteapi.ItemVersions(&state, index),
		Kind:     item.Kind,
		Text:     agent.ToolText(item),
		Images:   agent.ToolImageCount(item),
		Files:    remoteapi.FileNames(item.Files),
		Tool:     item.Tool,
		Args:     item.Args,
		Diff:     item.Diff,
		Millis:   item.Millis,
		Failed:   item.Failed,
		From:     item.From,
		Until:    item.Until,
		State:    "done",
	}
	out.Dismissed = item.Dismissed
	if chat.run != nil {
		if state := chat.run.states[index]; state != "" {
			out.State = state
		}
	}
	if item.Kind != "tool" {
		return out
	}
	out.Verb, out.Target, out.Mono = agent.DescribeTool(item, out.State != "done")
	out.Questions, _ = agent.AskedQuestions(item)
	if item.Failed != "" {
		out.Meta, out.Tone = item.Failed, "danger"
	}
	return out
}

func (server *headlessServer) broadcastLocked(kind string, value any) {
	server.hub.Broadcast(kind, value)
}

func (server *headlessServer) disconnectStreamsLocked() {
	server.hub.Disconnect()
}

// changedLocked queues a chat's change (an item, or only its meta when
// index is -1) for the clients.
func (server *headlessServer) changedLocked(chat *serverChat, index int) {
	if server.pending == nil {
		server.pending = map[*serverChat]map[int]bool{}
	}
	if server.pending[chat] == nil {
		server.pending[chat] = map[int]bool{}
	}
	if index >= 0 {
		server.pending[chat][index] = true
	}
	if !server.flushing {
		server.flushing = true
		time.AfterFunc(100*time.Millisecond, server.flushChanges)
	}
	server.scheduleSaveLocked()
}

// flushChanges sends the queued changes as they stand now: one item event
// per changed item, however many pieces of text it got meanwhile.
func (server *headlessServer) flushChanges() {
	server.mu.Lock()
	defer server.mu.Unlock()
	server.flushing = false
	pending := server.pending
	server.pending = nil
	for chat, indexes := range pending {
		if server.chatLocked(chat.ID) != chat {
			continue // deleted meanwhile
		}
		changed := make([]int, 0, len(indexes))
		for index := range indexes {
			changed = append(changed, index)
		}
		slices.Sort(changed)
		for _, index := range changed {
			if index < len(chat.Items) {
				server.broadcastLocked("item", map[string]any{"chat": chat.ID, "index": index, "item": server.itemLocked(chat, index)})
			}
		}
		server.broadcastLocked("meta", server.metaLocked(chat))
	}
}

func (server *headlessServer) addLocked(chat *serverChat, item agent.ChatItem) int {
	if item.ID == "" {
		item.ID = core.Identifier()[:16]
	}
	chat.Items = append(chat.Items, item)
	return len(chat.Items) - 1
}

func (server *headlessServer) runLocked(chat *serverChat, m agent.Message) {
	server.runWithIDLocked(chat, m, "")
}

// chatTasksLocked are the chat's background tasks, made on first use: their
// end wakes the agent (joining its turn, or starting one), any change
// reaches the clients.
func (server *headlessServer) chatTasksLocked(chat *serverChat) *agent.BackgroundTasks {
	if chat.tasks == nil {
		chat.tasks = &agent.BackgroundTasks{
			OnFinish: func(_ agent.BackgroundTaskInfo, message agent.Message) {
				server.mu.Lock()
				defer server.mu.Unlock()
				server.wakeLocked(chat, message)
			},
			OnChange: func() {
				server.mu.Lock()
				defer server.mu.Unlock()
				if server.chatLocked(chat.ID) == chat {
					server.broadcastLocked("meta", server.metaLocked(chat))
				}
			},
		}
	}
	return chat.tasks
}

// runConfigLocked is the chat's configuration for a turn, with the server's
// secrets, preferences and tools.
func (server *headlessServer) runConfigLocked(chat *serverChat, capabilities chan struct{}) agent.Config {
	cfg := chat.Config
	if connection, ok := server.connectionLocked(cfg.ConnectionID); ok {
		cfg = agent.ResolveDefault(cfg, connection, server.choices)
		cfg.CompactAt = connection.ModelOptions[cfg.Model].CompactAt
		cfg.ConnectionName = connection.Name
	}
	cfg.APIKey = server.keys[cfg.ConnectionID]
	if machine := server.machineLocked(cfg.MachineID); machine != nil {
		cfg.Machine = machine // else the run refuses: its machine was removed
	}
	cfg.Env = server.projectEnvLocked(cfg.Workspace)
	cfg.UserInstructions = server.instructions
	cfg.WrapUpOff = server.wrapUpOff
	if !server.memoryOff {
		cfg.Preferences = server.updatePreferences
	}
	cfg.Settings = server.settingsAccess()
	cfg.Subchats = server.subchatAccess(chat)
	cfg.Chats = server.chatAccess(chat)
	cfg.ApprovalMode = agent.ApprovalFor(server.approvalMode, cfg)
	if cfg.InScratch() { // change_directory; the phone has no folder picker for request_directory yet
		cfg.Move = &agent.WorkspaceMove{}
		if server.local {
			cfg.Move.Within = server.projectBase()
		}
		cfg.RecentProjects = append([]string(nil), server.projects...)
	}
	cfg.ClassicCompaction = server.classic
	cfg.Todo = chat.Todo
	if chat.Goal == nil {
		chat.Goal = &agent.GoalState{}
	}
	cfg.Goal = chat.Goal
	cfg.Tasks = server.chatTasksLocked(chat)
	if chat.Compaction == nil {
		chat.Compaction = &agent.CompactionState{}
	}
	cfg.Cache, cfg.Compaction = chat.Cache, chat.Compaction
	if chat.grants == nil {
		chat.grants = &agent.PermissionGrants{}
	}
	cfg.Grants = chat.grants
	if chat.review == nil {
		chat.review = &agent.ReviewSession{}
	}
	cfg.Review = chat.review
	cfg.ContextKey = chat.ID + chat.Version
	cfg.Usage = &agent.UsageTag{Ledger: server.usage, Chat: chat.ID}
	if chat.Subchat != nil {
		cfg.Usage.Parent = chat.Subchat.Parent
	}
	cfg.Browser = server.browserTools(chat)
	cfg.Terminal = server.terminalTools(chat)
	if server.bridge != nil {
		cfg.CapabilitiesChanged = capabilities
		cfg.Phone = server.bridge.phoneTools
		cfg.Packages = server.bridge.packageTools
		cfg.ToolAllowed = func(name string) bool {
			switch {
			case agent.IsAPKTool(name):
				return true // the installer, not ADB: no Shizuku, and one approval per call even in Approval mode
			case name == "phone_use" || name == "adb_shell":
				// Android publishes grant/connection changes; a slow bridge must
				// not silently remove tools from a model request. In Approval
				// mode the phone is not offered: each tap would wait for the user.
				return server.phoneAvailable.Load() && cfg.ApprovalMode != "approval"
			case strings.HasPrefix(name, "browser_"):
				return true // WebView is built in; only ADB needs an optional grant.
			case name == "request_permissions":
				return false // Phone mode does not expose filesystem grant expansion.
			default:
				return true
			}
		}
	}
	cfg.Recall = func(ctx context.Context) ([]agent.ChatItem, error) {
		server.mu.Lock()
		defer server.mu.Unlock()
		return append([]agent.ChatItem{}, chat.Items...), ctx.Err()
	}
	cfg.AutoResume = server.autoResume
	cfg.ResumeModel = func(ctx context.Context, step agent.ResumeStep) (agent.Config, error) {
		server.mu.Lock()
		defer server.mu.Unlock()
		if ctx.Err() != nil {
			return agent.Config{}, ctx.Err()
		}
		for _, choice := range server.choices {
			if choice.Connection.ID == step.ConnectionID && choice.ID == step.Model && choice.Connection.Enabled {
				return agent.ResumeStepConfig(server.runConfigLocked(chat, capabilities), choice, server.keys[choice.Connection.ID], step), nil
			}
		}
		return agent.Config{}, fmt.Errorf("the selected model is no longer available")
	}
	cfg.ResumeLimits = server.resumeLimits
	cfg.ResumeSwitched = func(ctx context.Context, next agent.Config) error {
		server.mu.Lock()
		defer server.mu.Unlock()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		identity := agent.IdentityOf(next)
		chat.Config = agent.ResumeStoredConfig(next)
		chat.Config.RanWith = &identity
		server.changedLocked(chat, -1)
		server.scheduleSaveLocked()
		return nil
	}
	return cfg
}

func (server *headlessServer) runWithIDLocked(chat *serverChat, m agent.Message, id string) {
	if chat.moving { // it goes on with the chat, wherever that is
		chat.queue = append(chat.queue, m)
		return
	}
	chat.History = append(chat.History, m)
	chat.hops = agent.TurnHops(chat.hops, false, m)
	chat.Working = true
	// The user's words, another chat's under its name, or a note for
	// 1loop's own (a task's end, a report).
	index := server.addLocked(chat, agent.MessageItem(id, m))
	ctx, cancel := context.WithCancel(server.ctx)
	run := &serverRun{cancel: cancel, capabilities: make(chan struct{}, 1), calls: map[string]int{}, states: map[int]string{}, index: -1, label: "Waiting for the model…", mark: "wait",
		pause: agent.NewPauseSignal(), ended: make(chan struct{})}
	chat.run = run
	if parent := server.parentLocked(chat); parent != nil { // its state in the parent's Tasks
		server.broadcastLocked("meta", server.metaLocked(parent))
	}
	cfg := server.runConfigLocked(chat, run.capabilities)
	cfg.Pause = run.pause
	history := append([]agent.Message{}, chat.History...)
	server.changedLocked(chat, index)
	server.broadcastLocked("chats", server.chatsEventLocked())
	inboxValue := agent.Inbox{Steer: func() []agent.Message {
		server.mu.Lock()
		defer server.mu.Unlock()
		out := chat.steer
		chat.steer = nil
		return out
	}, Next: func() (agent.Message, bool) {
		server.mu.Lock()
		defer server.mu.Unlock()
		if len(chat.queue) == 0 {
			return agent.Message{}, false
		}
		out := chat.queue[0]
		chat.queue = chat.queue[1:]
		return out, true
	}}
	// A handoff to apply first: the one chosen, or the recommended one for a
	// turn that did not come from the prompt (a queued message, a wake-up).
	handoff := chat.handoff
	chat.handoff = nil
	if handoff == nil && agent.HandoffNeeded(cfg, history[:len(history)-1]) {
		plan, previous := server.handoffPlanLocked(chat, cfg, history[:len(history)-1])
		handoff = &pendingHandoff{choice: plan.Recommended, plan: plan, previous: previous}
	}
	go func() {
		defer cancel()
		emit := func(kind string, value any) { server.emit(chat, run, kind, value) }
		var err error
		if handoff != nil {
			prompt := history[len(history)-1]
			var result agent.HandoffResult
			result, err = server.backend.ApplyHandoff(ctx, handoff.previous, cfg, history[:len(history)-1], handoff.choice, handoff.plan, emit)
			if err == nil {
				history = append(result.History, prompt)
				cfg.HandoffSummary = result.Summary
				cfg.HandoffApplied = true
				emit("history", append([]agent.Message(nil), history...))
				emit("context_note", result.Note)
			}
		}
		if err == nil {
			identity := agent.IdentityOf(cfg)
			server.mu.Lock()
			if chat.run == run {
				chat.Config.RanWith = &identity
			}
			server.mu.Unlock()
			err = server.backend.Run(ctx, cfg, history, inboxValue, emit)
		}
		server.mu.Lock()
		defer server.mu.Unlock()
		if chat.run != run {
			return
		}
		chat.run = nil
		defer close(run.ended)
		if server.ctx.Err() != nil && err != nil {
			// The server stops: the turn stays working in the state it
			// saves, cut off, which its next start shows (#584).
			return
		}
		chat.Working = false
		ended := agent.SubchatDone
		paused := errors.Is(err, agent.ErrPaused)
		if paused {
			run.paused = true
		} else if err != nil {
			ended = agent.SubchatFailed
			text := err.Error()
			if ctx.Err() == context.Canceled { // the user's Stop, as on the desktop (#687)
				ended, text = agent.SubchatStopped, agent.StoppedText
			}
			server.addLocked(chat, agent.ChatItem{Kind: "error", Text: text})
		}
		moved := server.finishMoveLocked(chat, cfg.Move)
		server.broadcastLocked("replace", map[string]string{"chat": chat.ID})
		server.broadcastLocked("meta", server.metaLocked(chat))
		server.broadcastLocked("chats", server.chatsEventLocked())
		server.scheduleSaveLocked()
		// The turn used the account: its limits are asked again the next
		// time someone looks at them, as on the desktop.
		if limits, ok := server.limitsCache[chat.Config.ConnectionID]; ok {
			limits.Checked = time.Time{}
			server.limitsCache[chat.Config.ConnectionID] = limits
		}
		// And noted for the Usage page's pace (at most every 5 minutes for
		// Antigravity, 10 minutes for other subscriptions).
		if connection, ok := server.connectionLocked(chat.Config.ConnectionID); ok {
			go server.noteLimits(connection, server.keys[connection.ID], agent.TurnLimitsInterval(connection.Provider))
		}
		if server.ctx.Err() != nil || paused || chat.moving {
			return
		}
		if moved != "" { // the agent goes on in the new folder
			server.runLocked(chat, agent.Message{Role: "user", Internal: true, Content: moved})
			return
		}
		// A message can arrive after the agent's last look at its inbox and
		// before this: it starts the next turn rather than wait unseen. So
		// does one a failed turn never read: a subchat's report, left there,
		// was never heard (#584). After a stop, it waits for the next turn.
		if len(chat.steer) > 0 && ended != agent.SubchatStopped {
			next := chat.steer[0]
			chat.steer = chat.steer[1:]
			server.runLocked(chat, next)
		} else if len(chat.queue) > 0 {
			next := chat.queue[0]
			chat.queue = chat.queue[1:]
			server.runLocked(chat, next)
		} else if next, ok := chat.Goal.Next(chat.Config.Provider); ok && err == nil {
			server.runLocked(chat, next) // the goal's next turn (agent/goal.go)
		}
		if chat.run == nil { // the last turn of the chain: it reports to who caused it
			server.loopyEnded(chat, ended)
			server.turnEndedLocked(chat, ended)
			server.drainSubchatQueueLocked()
		}
	}()
}

func (server *headlessServer) emit(chat *serverChat, run *serverRun, kind string, value any) {
	server.mu.Lock()
	defer server.mu.Unlock()
	if chat.run != run {
		return
	}
	index := -1
	run.limit = agent.Activity{} // anything new ends the countdown
	switch kind {
	case "delta":
		if run.index < 0 {
			run.index = server.addLocked(chat, agent.ChatItem{Kind: "assistant"})
		}
		index = run.index
		chat.Items[index].Text += value.(string)
		run.label, run.mark = "Writing…", "write"
	case "message_end":
		run.index = -1
	case "history":
		chat.History = value.([]agent.Message)
	case "injected":
		m := value.(agent.Message)
		chat.hops = agent.TurnHops(chat.hops, true, m)
		index = server.addLocked(chat, agent.MessageItem("", m))
	case "activity":
		// In the desktop's words (agent.ActivityLabel), with its ring glyphs.
		status := value.(agent.Activity)
		run.mark, run.label = status.State, agent.ActivityLabel(status, time.Now())+"…"
		switch status.State {
		case "call":
			run.mark = agent.CallMark(status.Tool)
		case "question":
			run.mark = "approval"
		case "background":
			run.mark = "wait"
		case "limit":
			run.mark, run.limit = "wait", status
			go server.countLimitDown(chat, run, status)
		}
	case "tool":
		outcome := value.(agent.ToolOutcome)
		index = server.addLocked(chat, agent.ChatItem{ID: outcome.RecallID, Kind: "tool", Tool: outcome.Name, Args: outcome.Args})
		run.calls[outcome.ID] = index
		run.states[index] = "running"
	case "tool_exec":
		outcome := value.(agent.ToolOutcome)
		if at, ok := run.calls[outcome.ID]; ok {
			index = at
			run.states[index] = "running"
		}
		run.approval = nil
		run.tool = outcome.Name
		// The row's own words, as the desktop says them (agent.DescribeTool).
		verb, target, _ := agent.DescribeTool(agent.ChatItem{Tool: outcome.Name, Args: outcome.Args}, true)
		run.mark, run.label = agent.CallMark(outcome.Name), strings.TrimSpace(verb+" "+target)+"…"
	case "tool_output": // a running command's output so far
		outcome := value.(agent.ToolOutcome)
		if at, ok := run.calls[outcome.ID]; ok {
			index = at
			chat.Items[index].Text = outcome.Output
		}
	case "tool_result":
		outcome := value.(agent.ToolOutcome)
		if run.tool == outcome.Name {
			run.tool = ""
		}
		if at, ok := run.calls[outcome.ID]; ok {
			index = at
			item := &chat.Items[index]
			item.Text, item.Diff, item.Millis, item.Images = outcome.Output, outcome.Diff, outcome.Elapsed.Milliseconds(), outcome.Images
			if outcome.Err != nil {
				item.Failed = outcome.Err.Error()
			}
			delete(run.states, index)
		}
		run.approval, run.question = nil, nil
		// The model takes over once every call it sent has its result.
		running := false
		for _, state := range run.states {
			running = running || state == "running"
		}
		if !running {
			run.mark, run.label = "wait", agent.ActivityLabel(agent.Activity{State: "wait"}, time.Now())+"…"
		}
	case "question":
		request := value.(agent.QuestionRequest)
		run.question = &remoteapi.Question{Chat: chat.ID, ID: request.ID, Questions: request.Questions}
		run.mark, run.label = "approval", "Waiting for your answer"
	case "approval":
		data := value.(map[string]any)
		run.approval = &remoteapi.Approval{Chat: chat.ID, ID: fmt.Sprint(data["id"]), Title: fmt.Sprint(data["title"]), Preview: fmt.Sprint(data["preview"]), Review: data["review"] == true}
		run.mark, run.label = "approval", "Waiting for your approval"
	case "context_note", "note":
		index = server.addLocked(chat, agent.ChatItem{Kind: "note", Text: value.(string)})
	case "wait_note": // a usage limit wait: each client counts it down (agent.LiveNoteText)
		index = server.addLocked(chat, value.(agent.ChatItem))
	case "wait_over": // before the time its note counts down to: usage came back, or true when it did not
		if at := agent.EndLimitWait(chat.Items, time.Now(), value == true); at >= 0 {
			index = at
		}
	case "usage":
		run.used = value.(int)
		if chat.Config.Provider == "claudecode" { // its own count comes when the turn ends
			chat.ContextUsage = chat.ContextUsage.At(run.used)
		}
	case "context_usage":
		usage := value.(agent.ContextUsage)
		chat.ContextUsage = &usage
	case "session":
		chat.Config.SetClaudeSession(value.(string))
	case "session_synced": // the session has seen everything shown so far
		chat.Config.SyncClaudeSession(len(chat.Items))
	case "notice":
		run.label = value.(string)
	case "goal": // its state, time or tokens changed: the meta goes out with the change
	}
	server.loopyFollow(chat, run, kind)
	server.changedLocked(chat, index)
}

// countLimitDown rewrites the line of a chat waiting for usage to come back
// each second, so the phone shows the time left, until the wait is over.
func (server *headlessServer) countLimitDown(chat *serverChat, run *serverRun, wait agent.Activity) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-run.ended:
			return
		case <-server.ctx.Done():
			return
		case now := <-tick.C:
			server.mu.Lock()
			if chat.run != run || run.limit != wait {
				server.mu.Unlock()
				return
			}
			run.label = agent.ActivityLabel(wait, now) + "…"
			server.changedLocked(chat, -1)
			server.mu.Unlock()
		}
	}
}

func (server *headlessServer) saveSettingsLocked() error {
	return saveServerJSON(filepath.Join(server.dir, "config.json"), serverSettings{
		Config:            server.cfg,
		Projects:          server.projects,
		Connections:       server.connections,
		Keys:              server.keys,
		UserInstructions:  server.instructions,
		ApprovalMode:      server.approvalMode,
		ClassicCompaction: server.classic,
		MemoryOff:         server.memoryOff,
		WrapUpOff:         server.wrapUpOff,
		AutoResume:        server.autoResume,
		NamingModel:       server.namingModel,
		MaxSubchats:       server.maxSubchats,
		Worktrees:         server.worktrees,
		SSHMachines:       server.machines,
		ProjectMachines:   server.projectMachines,
		ProjectEnv:        server.projectEnv,
		ProjectModels:     server.projectModels,
		Sidebar:           &server.sidebar,
	})
}

func (server *headlessServer) resolveModelLocked(cfg agent.Config) agent.Config {
	if connection, ok := server.connectionLocked(cfg.ConnectionID); ok {
		return agent.ResolveDefault(cfg, connection, server.choices)
	}
	return cfg
}

// usageNames names the chats and connections the usage ledger keeps by id.
func (server *headlessServer) usageNames(group, key string) string {
	server.mu.Lock()
	defer server.mu.Unlock()
	if group == "connection" {
		if connection, ok := server.connectionLocked(key); ok {
			return connection.Name
		}
		return ""
	}
	if chat := server.chatLocked(key); chat != nil {
		return chat.Title
	}
	return ""
}

// accountDisabled says whether a connection is kept but turned off: its
// limits are not shown on the Usage page.
func (server *headlessServer) accountDisabled(id string) bool {
	server.mu.Lock()
	defer server.mu.Unlock()
	connection, ok := server.connectionLocked(id)
	return ok && !connection.Enabled
}

// noteLimits reads a subscription's usage windows into the usage ledger
// (agent.App.NoteLimits) and keeps them as the account's current limits.
func (server *headlessServer) noteLimits(connection agent.Connection, key string, every time.Duration) {
	ctx, cancel := context.WithTimeout(server.ctx, 15*time.Second)
	defer cancel()
	limits, ok := server.backend.NoteLimits(ctx, connection, key, server.usage, every)
	if !ok {
		return
	}
	server.mu.Lock()
	if server.limitsCache == nil {
		server.limitsCache = map[string]agent.AccountLimits{}
	}
	server.limitsCache[connection.ID] = limits
	server.mu.Unlock()
}

// resumeLimits reads what is left of an account, for a run that chooses one
// (Config.ResumeLimits), and keeps it as the account's current limits.
func (server *headlessServer) resumeLimits(ctx context.Context, id string) (agent.AccountLimits, error) {
	server.mu.Lock()
	connection, ok := server.connectionLocked(id)
	key, cached := server.keys[id], server.limitsCache[id]
	server.mu.Unlock()
	if !ok || !connection.Enabled {
		return agent.AccountLimits{}, fmt.Errorf("this account is not available any more")
	}
	if len(cached.Windows) > 0 && time.Since(cached.Checked) < agent.ResumeLimitsFor {
		return cached, nil
	}
	limits, err := server.backend.ConnectionLimits(ctx, connection, key)
	if err != nil {
		return limits, err
	}
	if limits.Checked.IsZero() {
		limits.Checked = time.Now()
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.limitsCache == nil {
		server.limitsCache = map[string]agent.AccountLimits{}
	}
	server.limitsCache[id] = limits
	return limits, nil
}

// noteAllLimits reads every subscription's windows that were not read in
// the last minutes, before the Usage page shows their pace.
func (server *headlessServer) noteAllLimits() {
	server.mu.Lock()
	connections := append([]agent.Connection(nil), server.connections...)
	keys := make(map[string]string, len(server.keys))
	for id, key := range server.keys {
		keys[id] = key
	}
	server.mu.Unlock()
	var wait sync.WaitGroup
	for _, connection := range connections {
		wait.Add(1)
		go func() {
			defer wait.Done()
			server.noteLimits(connection, keys[connection.ID], 2*time.Minute)
		}()
	}
	wait.Wait()
}
