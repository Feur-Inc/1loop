// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"

	"fyne.io/fyne/v2"
	fyneapp "fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	fynedriver "fyne.io/fyne/v2/driver"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/scrollbar"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"1loop/internal/agent"
	"1loop/internal/browser"
	"1loop/internal/computeruse"
	"1loop/internal/core"
	"1loop/internal/crash"
	"1loop/internal/discord"
	"1loop/internal/extensions"
	"1loop/internal/ipc"
	"1loop/internal/keyring"
	"1loop/internal/loopy"
	"1loop/internal/platform"
	"1loop/internal/projectsync"
	"1loop/internal/remoteapi"
	registry "1loop/internal/settings"
	"1loop/internal/sshmachine"
	"1loop/internal/usage"
)

type conversation struct {
	ID      string              `json:"id,omitempty"` // stable, for the phone remote
	Title   string              `json:"title"`
	Config  agent.Config        `json:"config"`
	History []agent.Message     `json:"history"`
	Items   []agent.ChatItem    `json:"items"`
	Cache   *agent.ContextCache `json:"contextCache,omitempty"`
	// Compaction is the one interrupted, and the last ones made (#128).
	Compaction *agent.CompactionState `json:"compaction,omitempty"`
	// ContextUsage is Claude Code's last count of the window by category.
	ContextUsage *agent.ContextUsage     `json:"contextUsage,omitempty"`
	grants       *agent.PermissionGrants // what request_permissions granted, until 1loop closes
	review       *agent.ReviewSession    // the Auto mode reviewer's conversation, until 1loop closes
	tasks        *agent.BackgroundTasks  // shell commands run in the background, until 1loop closes
	Todo         *agent.TodoState        `json:"todo,omitempty"`
	Goal         *agent.GoalState        `json:"goal,omitempty"`  // its /goal (goal.go)
	Panel        *savedPanel             `json:"panel,omitempty"` // its side panel, to open it again as it was
	Version      string                  `json:"version,omitempty"`
	Versions     []chatVersion           `json:"versions,omitempty"`
	// Subchat links a subchat to the chat that started it (subchats.go).
	Subchat *agent.SubchatLink `json:"subchat,omitempty"`
	// ReportTo: the chats whose message caused the running turn, told when
	// it ends (chats.go). Saved, so a turn cut off by a restart shows so.
	ReportTo []string `json:"reportTo,omitempty"`
	hops     int      // messages between chats since the user last wrote (agent.TurnHops)
	// Away: it was transferred, or is being: it starts nothing here
	// (transfer_host.go).
	Away     *projectsync.Away `json:"away,omitempty"`
	Twin     *projectsync.Away `json:"twin,omitempty"` // where its copy is, which went on from it (projectsync.Stay)
	lastLeft *chatRun          // the run that ended since it was asked to pause

	panel     *panelState // its side panel while 1loop runs (live tabs, terminals included)
	failed    bool        // its last run failed and the user has not looked at it since: the tray says so
	todoCount int         // tasks last seen in its list: the first ones open the panel
	goalShown string      // the goal last shown: a new one opens the panel on it
	taskCount int         // background tasks last seen: a new one opens the panel on them

	run     *chatRun        // the agent loop working on this chat, if any
	asking  *questionCard   // the model's questions while they wait, this computer's or a server's (questions.go)
	handoff *pendingHandoff // how the next turn's new model receives the chat
	queue   []agent.Message // Enter while it runs: the next turns
	steer   []agent.Message // Ctrl+Enter while it runs: joins at the next step

	// A server's chat (remote_desktop.go): its server, its ID there, its tool
	// calls' states, and the user pictures being fetched.
	server   *remoteDesktop
	serverID string
	states   map[int]string
	versions map[string]remoteapi.Versions // by anchor
	fetching map[string]bool
}

// chatRun is an agent loop at work. Each chat has its own, so the user can
// open other chats, settings or projects while it runs in the background.
type chatRun struct {
	cancel   context.CancelFunc
	stopped  bool // explicit cancellation; the worker also cancels its context on success
	turn     *turn
	approval *sheet
	// The pending approval, so the phone remote can show and answer it.
	approvalID, approvalTitle, approvalPreview string
	approvalReview                             bool
	answer                                     func(agent.ApprovalAnswer)
	closeReview                                func() // its tab in the side panel (review.go)
	// The pending questions (request_user_input), for the phone as well.
	questions       *questionCard
	questionID      string
	questionList    []agent.Question
	answerQuestions func(map[string]string)
	started         time.Time
	pause           *agent.PauseSignal
	ended           chan struct{} // closed once the run is over
	paused          bool          // it ended between two steps, to be transferred
	cut             bool          // it was stopped in a step, for the same reason
	leaving         bool          // it was asked to: what it had left to do is looked at once it ended
}

// desktopUI is one 1loop window: its widgets, the chat it shows, its
// composer and side panel. What every window shares is desktopApp
// (windows.go), embedded so that ui.chats and the like read the same data
// from any window.
type desktopUI struct {
	*desktopApp
	draftSuffix string // another window's start screen keeps a draft of its own (windows.go)
	newIn       string // the chat folder the start screen's chat goes in (startFolder)
	hiddenAlone bool   // the main window was closed while another stayed open

	// The Loopy space (loopy_view.go): built once opened, on screen while
	// inLoopy, with 1loop's own sidebar and page kept aside meanwhile.
	loopy                    *loopyMode
	brand                    *brandMark // 1loop's logo in its sidebar
	inLoopy                  bool
	loopySettingsShown       func() // draws Settings → Loopy again
	loopyTab                 string // the tab it shows
	loopyLink                string // the AutoLink it shows
	loopyVaultFind           string
	oneloopSide, oneloopMain fyne.CanvasObject

	// Split views (panes.go). A pane other than its window's first has an
	// owner; the first holds the window's tree and focus.
	owner     *desktopUI
	paneTitle *fitLabel         // the pane's chat, over it while the window is split
	paneMark  *canvas.Rectangle // amber under the title of the pane with the focus
	paneHead  *fyne.Container
	paneBox   *fyne.Container // the pane's header over its chat area
	tree      *splitNode      // the window's panes, nil while it has one
	focus     *desktopUI      // the window's pane with the focus
	chatArea  *fyne.Container // where the window's panes go
	// The pane's conversation and composer, under its header (paneBox).
	conversation fyne.CanvasObject

	usageRow         *tapRow // the sidebar's Usage row, with today's spend
	window           fyne.Window
	cfg              agent.Config
	preferencesEntry *widget.Entry // the settings' editor of userInstructions, once shown
	current          *conversation
	localWorkspace   string // this computer's project while an SSH machine is the target
	modelLoad        int
	extPage          *extensionsPage // Settings → Extensions, while it was last built
	server           *remoteDesktop  // the server the window works on, nil for this computer (remote_desktop.go)
	localCfg         agent.Config    // this computer's settings while a server is the target
	machine          *tapRow         // the target: this computer, an SSH machine or a server
	serverStatus     *fitLabel       // the server's state beside it
	serverBusy       *activityLine   // under the title bar while the server is slow to answer (remote_activity.go)
	lendBar          *fyne.Container // "the server's agent is using this computer's browser", with Stop (browser_lend.go)
	lendText         *flowText       // what the bar says
	lendStatus       *flowText       // the lending's state, on its server's Installs page in Settings
	lendAddress      string          // the server lendStatus is about
	modelsLoading    bool
	pendingGoal      *agent.GoalState // a /goal on the start screen, for the chat it makes

	updateRow *tapRow // the sidebar's "Update available" row

	// Composer
	editor          *promptEditor // the message box as a tall editor (prompt_editor.go)
	prompt          *chatEntry
	attach          *tapRow
	attachRow       *fyne.Container
	attachTray      fyne.CanvasObject // attachRow with its margins, hidden when empty
	attachments     []core.ImagePart
	fileAttachments []fileAttachment
	parked          map[string]parkedAttachments // other drafts' attachments, by draft key (#409)
	filesAttaching  int
	editing         *queueEdit // a queued message being edited in the prompt
	editBar         *fyne.Container
	awayBar         *fyne.Container // the open chat is on another device (transfer_view.go)
	awayText        *flowText
	awayActions     *fyne.Container
	transferStrip   *fyne.Container // the transfers that go on, over Settings
	transferRow     *tapRow
	workRow         *tapRow // sends every agent at work elsewhere
	transferLine    *transferBar
	transferDrawn   func([]projectsync.Progress) // draws their open dialog
	transferCompare func()                       // compares again for the open dialog that offers one
	queueTray       *fyne.Container
	questionSlot    *fyne.Container // the open chat's questions, above the composer (questions.go)
	shownQuestions  *questionCard   // what questionSlot shows, nil when nothing
	queueList       *fyne.Container
	pendingBox      *fyne.Container // messages sent while the agent works, greyed at the conversation's end
	nextStep        *fyne.Container // the turn's next-step card, while it waits on the user (next_step.go)
	nextStepKey     string          // the call it shows
	// The slash command menu over the composer (slash_commands.go).
	commandTray, commandList        *fyne.Container
	commandMatches                  []commandOption
	commandPick                     int
	commandFilter, commandDismissed string
	commandsLoading                 bool
	commandsErr                     error
	mentioning, mentionsLoading     bool // the same menu offering "@" mentions (mentions.go)
	mentionAt                       int  // the "@"'s place in the composer's text
	mentionOptions                  []commandOption
	queueTitle                      *fitLabel
	model                           *picker
	approvalControl                 *tapRow
	contextUsed, contextWindow      int // the open conversation's use of its model's window
	send                            *tapRow
	steer                           *tapRow
	stop                            *tapRow
	controls                        *fyne.Container
	folder                          *tapRow

	// Conversation
	transcript    *fyne.Container
	footerSpace   *canvas.Rectangle // room left at the end for the floating composer
	footerGlass   *footerGlass
	column        *fyne.Container
	scroll        *kineticScroll
	chatBar       *chatScrollBar // the conversation's scrollbar, over it (chat_scrollbar.go)
	followTail    bool
	jumpEnd       *fyne.Container // the arrow back to the conversation's end (jump_end.go)
	items         *transcriptLayout
	frames        *frameHook
	prefs         *settingsView     // the settings page
	curtain       *pageCurtain      // fades the main area's new page in
	sideApp       fyne.CanvasObject // the sidebar's usual content, hidden while settings are open
	selected      textSelection     // what holds the selected text, if anything does
	chatSel       chatSelection     // the selection across the conversation's messages
	building      bool              // openChat is adding a whole chat's items (see place)
	welcome       fyne.CanvasObject
	thinking      *fyne.Container
	thinkLabel    *fitLabel
	transcriptBox *fyne.Container   // the transcript with its arrivals' veils over it
	inlineRow     fyne.CanvasObject // the activity line's place under the last message
	inlineSlot    *fyne.Container
	dockRow       *fyne.Container // its place beside the composer (see dockActivity)
	composer      fyne.CanvasObject
	docked        bool
	dockFits      bool // the margin beside the composer has room for the line (dockLayout)
	lineShown     bool
	mark          *loopMark
	workMark      *loopMark
	views         map[int]any             // live widgets of the chat on screen, by item index
	copyRows      map[int]*fyne.Container // Copy buttons under its answers, by item index
	thumbnails    transcriptThumbnailCache
	loadingChat   *conversationLoad
	cachedChat    *conversationViewCache
	chatWait      *loopMark
	chatWaitView  *fyne.Container
	chatViewport  *fyne.Container
	settled       *time.Timer
	panel         *toolPanel
	split         *fyne.Container
	panelToggle   *tapRow
	tips          *tipLayer
	refHover      string // the issue or pull request link under the pointer

	// Window and sidebar
	header        *fitLabel
	headerBar     *fyne.Container
	parentLink    *tapRow // a subchat's way back to its parent, beside the title
	expand        *tapRow
	newChat       *tapRow
	connections   *tapRow
	projectList   *fyne.Container
	sideGlide     *glideLayout        // projectList's layout: its rows glide between renderings
	sideRows      map[string]*sideRow // the rows of the last rendering, by key, reused by the next (sidebar_groups.go)
	sideRowsNext  map[string]*sideRow
	sideLists     *fyne.Container
	sideChats     []sideChat               // the chats listed, for search
	sideOrder     []sideChat               // the same in the sidebar's order, for the previous and next chat
	sideZones     map[string][]*folderZone // where each chat's row can be dropped in its project's folders, by key (sidebar_folders.go)
	sideFolders   map[string]projectTarget // the folders listed, by row key, and the target of each
	sideDrag      *sideDrag                // the sidebar row being dragged, nil when none (sidebar_drag.go)
	sideMarker    *canvas.Rectangle        // the line where a dragged sidebar row would land
	sideColumn    fyne.CanvasObject        // the sidebar, where a chat row dragged reorders rather than splits (split_drag.go)
	drops         *dropView                // a split drag's preview over the window (split_drag.go)
	mainFill      *canvas.Rectangle        // the window colour behind the conversation, clear over a shader (#503)
	titleBar      fyne.CanvasObject        // the bar over the conversation: its title, and the window buttons with chrome
	pictureLayer  *fyne.Container          // where pictures open, under titleBar (picture_viewer.go); nil without chrome
	windowGlasses []*elementGlass          // blurred backgrounds owned by this window, removed when it closes
	searchRow     *tapRow
	find          *chatFind
	subchatsShown map[string]bool           // chats whose many subchats the user unfolded (true) or folded (false), by ID
	registered    []*desktop.CustomShortcut // the shortcuts' keys the window has
	pane          *paneLayout
	sideHandle    *sidebarHandle
	paneAnim      *fyne.Animation
	root          *fyne.Container
}

// desktopApp is what the windows share: the backend, the chats and
// projects, the settings, the tray and the phone remote.
type desktopApp struct {
	carry            *paneDrag     // the chat or pane being dragged towards the panes, nil when none (split_drag.go)
	usage            *usage.Ledger // every model call this computer made (internal/usage)
	prices           *usage.Prices
	usageQuery       usage.Query // what the Usage page shows, kept while 1loop runs
	usageHere        bool        // in a server window, the Usage page shows this computer's ledger
	usageAccount     string      // the account whose limits the Usage page shows
	computer         *computeruse.ComputerSession
	browser          *browser.Engine
	backend          *agent.App
	keys             map[string]string
	keyed            map[string]bool // connections that had a key (connection_keys.go)
	keysLoading      bool            // the saved keys are still being read
	vault            *keyVault
	connectionsList  []agent.Connection
	choices          map[string]agent.ModelChoice
	modelUnavailable map[string]string // model catalog problems, displayed inside the selector
	accountLimits    map[string]agent.AccountLimits
	userInstructions string
	approvalMode     string
	inForeground     bool // the window has the focus
	chats            []*conversation
	projects         []string
	sshMachines      []sshmachine.Settings          // Settings → Remote
	machineProjects  map[string][]string            // each SSH machine's projects (paths there), by machine ID
	machines         map[string]*sshmachine.Machine // the machines in use, by ID (ssh_machines.go)
	worktrees        map[string]string              // this computer's worktrees: folder → project (worktrees.go)
	worktreeSort     string                         // how the sidebar and Repository order worktrees
	theme            themeChoice                    // dark, light or the system's, and the accent
	projectThemes    map[string]string              // project → its own theme setting (#464)
	chatFolders      remoteapi.ChatFolders          // the chat folders of the projects kept here (sidebar_folders.go)
	sideRank         map[string]int64               // when each project and chat was last used or moved (sidebar_order.go)
	pinned           []string                       // the pinned projects and chats, in order (sidebar_order.go)
	backdrop         *backdrop                      // a theme's shader behind the window (#464)
	repos            map[string]*repoState          // repositories read, by target and project
	repoWindow       *repoWindow                    // the open Repository window
	statePath        string
	saveTimer        *time.Timer
	saveLock         sync.Mutex // one write at a time, the newest state last
	saveCount        int        // states handed to persist
	saveDone         int        // the newest one written (under saveLock)
	saveFailed       error      // what the last write said (under saveLock)
	saveError        string
	transfers        *projectsync.Transfers // chats and projects from and to other devices (transfer_host.go)
	leader           projectsync.Leader     // those led from this computer (transfer_view.go)
	transfersOnce    sync.Once
	transfersTaken   bool                    // those the last stop interrupted go on
	transfersShown   bool                    // their progress is being drawn
	transferAll      bool                    // they are every agent at work here
	transferOpen     map[string]func(string) // shows what each brought, where it went
	transferPlaces   map[string]func(string) // lists what each brought as it was (keepPlaces)
	copiesMuted      map[string]bool         // the projects whose copy on another device is not said
	identity         string                  // this computer's, for the devices it is paired with
	stateProblem     string                  // why the saved state could not be read, said once the window is up
	stateBlocked     bool                    // the unreadable state could not be put aside: never write over it
	ctx              context.Context
	shutdown         context.CancelFunc
	plan             agent.PlanUsage          // Claude Code connection: the subscription windows in use
	claudeOffered    bool                     // the Claude Code connection was proposed once
	remote           *remoteServer            // the phone remote and IPC event hub
	ipcServer        *ipc.Server              // local IPC socket + token (ipc.go)
	links            []*serverLink            // the paired servers, each followed for the sidebar (target_link.go)
	home             string                   // the browser client's own server, the page's origin; "" on the desktop
	serverProjects   map[string][]string      // their projects as last listed, by address: listed while it does not answer
	reaches          map[string]targetReach   // whether each target answered, by its key (targets.go)
	remoteEnabled    bool                     // see phone_server.go
	devices          []remoteapi.PairedDevice // phones paired with the remote (setDevices)
	tokens           remoteapi.Tokens         // their tokens, read by the remote's requests
	chrome           bool
	updates          updateState // the release page's latest version (updates.go)
	panelWidth       float32     // last width chosen by dragging, independent of window size
	inForegroundAtom atomic.Bool // thread-safe mirror of inForeground for animateBackdrop
	trayHiddenAtom   atomic.Bool // thread-safe mirror of tray.hidden for animateBackdrop
	// Projects' environment variables, by projectEnvKey (project_env.go).
	projectEnv map[string]map[string]string
	// Projects' default models for their new chats, by projectEnvKey (project_model.go).
	projectModels     map[string]remoteapi.ProjectModel
	chosenModel       *chosenModel       // the user's own model while a project's default is selected (project_model.go)
	classicCompaction bool               // settings: dynamic context compaction turned off
	memoryOff         bool               // settings: the agent's memory tool turned off
	wrapUpOff         bool               // settings: the next-step card (wrap_up tool) turned off
	autoResume        *agent.AutoResume  // settings: what a rate limit does to a run
	namingModel       *agent.NamingModel // settings: the model that names new chats, nil for none
	closeQuits        bool               // settings: closing the window quits rather than hiding it in the tray
	crashReportsOff   bool               // settings: Don't ask again, after a crash
	loopyAt           string             // where the app's Loopy lives: a server's address, "" for here
	loopyShown        bool               // the Loopy space was on screen when 1loop closed
	loopyHome         loopyHome          // this computer's Loopy (loopy_host.go)
	loopyUnlink       context.CancelFunc
	loopyDoing        loopy.Change               // what the app's Loopy does now, for the Discord status
	loopySince        time.Time                  // when it started working
	loopyModel        string                     // the model it works with, read again each time it starts
	notificationsOff  bool                       // settings: no system notification (notify.go)
	lastCrash         *crash.Crash               // the last run's, offered once the window is up
	trayNoticeShown   bool                       // the first close said that 1loop stays in the tray
	tray              *trayIcon                  // the system tray icon (tray.go), nil without one
	discordPresence   bool                       // settings: show on Discord what the agent is doing
	discordDetails    bool                       // settings: with the chat, project and tool
	presence          *discord.Presence          // while discordPresence is on
	presenceStarted   map[string]time.Time       // first-seen start time for running remote server chats
	refCache          map[string]*referenceCache // what was read of each, by owner/name#N
	shortcutKeys      map[string]string          // shortcut → key, where the user chose another than its default
	allChatsShown     map[string]bool            // projects whose every chat is listed
	worktreesShown    map[string]bool            // projects whose worktrees are unfolded
	foldedProjects    map[string]bool
	sidebarWidth      float32 // dragged to, independent of window size; 0: the default

	windows      []*desktopUI  // every window, the main one first (windows.go)
	active       *desktopUI    // the window the user last worked in
	windowSerial int           // windows opened since 1loop started, to name their drafts
	drafts       *promptDrafts // what is typed in each chat's composer, in any window
}

// Fyne snapshots its built-in dialog language when loading translations.
// Restore LANGUAGE immediately so shell tools keep the user's environment.
func useEnglishUI() {
	previous, present := os.LookupEnv("LANGUAGE")
	os.Setenv("LANGUAGE", "en")
	_ = lang.AddTranslationsForLocale([]byte("{}"), fyne.Locale("en"))
	if present {
		os.Setenv("LANGUAGE", previous)
	} else {
		os.Unsetenv("LANGUAGE")
	}
}

func runDesktop(backend *agent.App, root, asked string) {
	softwareRendererStart() // Windows without an OpenGL driver: 1loop's Mesa (software_gl_windows.go)
	useEnglishUI()
	switchBackend()
	// Once this is the process that stays (the build for the display, past
	// its probe), and before any state is read.
	benchMark("runDesktop")
	instance := claimInstance(asked)
	benchMark("instance claimed")
	lastCrash := watchCrashes(statePath(root)) // crash_report.go
	if platform.DevWanted {
		platform.StartDevLog()
	}
	// The saved state is read and decoded while the window is created: the
	// window (the display, OpenGL) does not need it and takes longer.
	type stateRead struct {
		state savedState
		err   error
	}
	saved := make(chan stateRead, 1)
	go func() {
		state, err := readSavedState(statePath(root))
		saved <- stateRead{state, err}
	}()
	// The index of the system's fonts, which the first text measured waits
	// for (~100 ms on a desktop with many fonts), is read meanwhile too (#475).
	if fynedriver.PreloadFonts != nil {
		go fynedriver.PreloadFonts()
	}
	// Follow the desktop's own scale (Xft.dpi) instead of Fyne's guess from
	// the panel's physical DPI, which made everything ~40 % larger than other
	// apps. An explicit FYNE_SCALE from the user still wins.
	if os.Getenv("FYNE_SCALE") == "" {
		if scale := systemScale(); scale > 0 {
			os.Setenv("FYNE_SCALE", fmt.Sprintf("%.2f", scale))
			os.Setenv("FYNE_DISABLE_DPI_DETECTION", "1")
		}
	}
	a := fyneapp.NewWithID("io.1loop.desktop")
	benchMark("fyne app")
	a.Settings().SetTheme(loopTheme{theme.DefaultTheme()})
	ctx, cancel := context.WithCancel(context.Background())
	appState := newDesktopAppMaps()
	appState.backend = backend
	appState.ctx = ctx
	appState.shutdown = cancel
	appState.vault = newKeyVault(keyring.System())
	appState.statePath = statePath(root)
	appState.lastCrash = lastCrash
	ui := &desktopUI{desktopApp: appState, cfg: agent.Config{Provider: "compatible", Workspace: root}}
	ui.windows = []*desktopUI{ui}
	// Our own title bar on X11, native Wayland and Windows; the system bar
	// elsewhere. Nothing is drawn in the window before its content is set
	// below, once the state is loaded.
	ui.chrome = customChromeSupported() && os.Getenv("ONELOOP_SYSTEM_TITLEBAR") == ""
	nameWindows() // window_class_linux.go
	if drv, ok := a.Driver().(desktop.Driver); ok && ui.chrome {
		ui.window = drv.CreateSplashWindow()
		ui.window.SetTitle("1loop")
		ui.window.SetMaster()
	} else {
		ui.chrome = false
		ui.window = a.NewWindow("1loop")
	}
	benchMark("window created")
	ui.usage, ui.prices = openUsage(ui.statePath)
	benchMark("usage opened")
	read := <-saved
	benchMark("state read")
	ui.loadFrom(read.state, read.err)
	benchMark("state loaded")
	ui.followTheme()
	ui.initializeConnections()
	ui.window.SetPadded(false)
	ui.window.Resize(fyne.NewSize(1180, 760))
	ui.window.CenterOnScreen()
	ui.window.SetIcon(brandResource("1loop-ring-on-black.png"))
	ui.backdrop = newBackdrop()
	ui.watchPointer()
	ui.catchDragEscape()
	// The first frame shows the launch screen alone, opaque over the whole
	// window: the content under it is laid out and drawn from the next one
	// (reveal, #475), so the window shows without waiting for it.
	content := ui.build()
	content.Hide()
	ui.window.SetContent(container.NewStack(ui.backdrop.shader, ui.backdrop.picture, content))
	benchMark("content built")
	ui.syncBackdrop()
	ui.followUsage()
	if ui.loopyShown && ui.owner == nil && len(ui.windows) <= 1 {
		ui.openLoopy() // Loopy was on screen when 1loop closed
	}
	ui.window.SetOnDropped(func(at fyne.Position, uris []fyne.URI) {
		var files []string
		for _, uri := range uris {
			if uri.Scheme() == "file" {
				files = append(files, uri.Path())
			}
		}
		if ui.inLoopy && ui.loopy != nil { // dropped on Loopy: for Loopy
			ui.loopy.give(files)
			return
		}
		ui.paneAt(at).attachFiles(files)
	})
	ui.prompt.switchDraft(ui.draftKey())
	ui.window.SetCloseIntercept(ui.closeWindow)
	ui.registerShortcuts()
	ui.window.Canvas().AddShortcut(&fyne.ShortcutCopy{}, func(fyne.Shortcut) { ui.focused().copySelection() })
	ui.updateHeader()
	ui.loadKeys()
	ui.refreshModels()
	ui.refreshContextUsage()
	// What the first frame does not show comes right after it (#475), still
	// under the launch screen: the content, its sidebar and the main
	// window's panes of the last run; one frame later the tray (its own
	// hidden window and GL context), the phone remote (its certificate),
	// the linked servers, the update check and the other windows of the
	// last run.
	started := time.Now()
	var launch *launchScreen
	afterContent := func() {
		ui.startTray(a)
		benchMark("tray started")
		ui.startRemote()
		ui.startIPC()
		ui.wakeLoopy() // its routines go on
		ui.linkLoopy()
		ui.linkServers()
		ui.watchUpdates()
		benchMark("services started")
		ui.restoreWindows(read.state.Windows) // the other windows of the last run, on their chats
		benchMark("windows restored")
	}
	reveal := func() {
		content.Show()
		ui.renderChats()
		benchMark("sidebar rendered")
		ui.restoreLayout(read.state.Split) // the main window's panes of the last run
		ui.window.Canvas().Focus(ui.focused().prompt)
		benchMark("content shown")
		benchContentDrawn()
		// The sequence starts once the content is drawn under it, at least
		// 180 ms after the window came: before, it would play unseen.
		time.AfterFunc(max(16*time.Millisecond, 180*time.Millisecond-time.Since(started)), func() { fyne.Do(launch.play) })
		time.AfterFunc(50*time.Millisecond, func() { fyne.Do(afterContent) })
	}
	// The launch sequence covers the first frames and only starts once the
	// window is really on screen, otherwise it would play unseen.
	launch = newLaunchScreen(ui.window.Canvas(), func() {
		ui.window.Canvas().Focus(ui.focused().prompt) // a restored split's pane with the focus keeps it (panes.go)
		ui.warnFlatpakPermissions()
		if ui.stateProblem != "" {
			ui.notice("Saved state unreadable", ui.stateProblem)
		}
		ui.offerCrashReport()
	})
	launch.show()
	// Notifications are for chats the user is not looking at (notify.go).
	ui.inForeground = true
	ui.inForegroundAtom.Store(true)
	a.Lifecycle().SetOnEnteredForeground(func() { ui.inForeground = true; ui.inForegroundAtom.Store(true) })
	a.Lifecycle().SetOnExitedForeground(func() { ui.inForeground = false; ui.inForegroundAtom.Store(false) })
	a.Lifecycle().SetOnStarted(func() {
		if ui.chrome {
			chromeReady()
		}
		clipboardReady()
		windowIdentity(ui.window) // again, should the window not have existed yet below
		ui.startFrames()
		// Queued now, it would run before the first frame: the queue is
		// emptied before each one.
		started = time.Now()
		time.AfterFunc(20*time.Millisecond, func() { fyne.Do(reveal) })
		size := ui.window.Canvas().Size()
		platform.Devf("app", "window %.0f x %.0f at scale %.2f, own title bar %v", size.Width, size.Height, ui.window.Canvas().Scale(), ui.chrome)
	})
	serveInstance(instance, func() { fyne.Do(ui.showWindow) }, func(folder string) {
		fyne.Do(func() {
			ui.mainView().openProjectOn(localTarget, folder)
			ui.showWindow()
		})
	})
	// Shown, named, then run: the desktop learns which application this is
	// before the window's first frame, when it picks its name and icon.
	// Show makes the window. When OpenGL cannot draw it, 1loop tries its
	// other ways of drawing, by itself (render_fallback.go): what the next
	// process needs (the one-instance claim) is let go first, and the end
	// is a clean one.
	benchMark("show window")
	if failure := showFirstWindow(ui.window); failure != nil {
		renderFailed(failure, func() {
			if instance != nil {
				instance.Close()
			}
			crash.Clean()
		})
	}
	rendererReady()
	benchMark("window shown")
	if kind := os.Getenv("ONELOOP_BENCH"); kind != "" && platform.Dev != nil {
		go ui.bench(kind)
	}
	windowIdentity(ui.window)
	benchMark("main loop")
	a.Run()
}

// benchContentDrawn notes, when benchmarking, the first frame drawn after
// the content was revealed under the launch screen: the window as it is
// once the launch screen goes. The bench's own frame hook (bench.go) is set
// by then and goes on.
func benchContentDrawn() {
	if !benchOn {
		return
	}
	next, noted := fynedriver.FrameTimes, false
	fynedriver.FrameTimes = func(sizes, paint, present time.Duration) {
		if !noted {
			noted = true
			benchMark("content drawn")
		}
		if next != nil {
			next(sizes, paint, present)
		}
	}
}

// statePath keeps conversations and settings in the user's config folder
// (~/.config/1loop), never inside the project. A state file left by earlier
// versions in <workspace>/.1loop is moved there once.
func statePath(root string) string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return filepath.Join(root, ".1loop", "state.json")
	}
	path := filepath.Join(dir, "1loop", "state.json")
	legacy := filepath.Join(root, ".1loop", "state.json")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if data, err := os.ReadFile(legacy); err == nil && os.MkdirAll(filepath.Dir(path), 0700) == nil {
			if os.WriteFile(path, data, 0600) == nil {
				os.Remove(legacy)
				os.Remove(filepath.Dir(legacy))
			}
		}
	}
	return path
}

func (ui *desktopUI) quit() {
	ui = ui.mainView() // its window is the master: closing it ends 1loop and every window
	ui.release()
	ui.window.SetCloseIntercept(nil)
	ui.window.Close()
}

// restart (Ctrl+Shift+R) reloads everything: state is saved, the running
// request is stopped, then the process replaces itself with a fresh copy,
// so the interface, the engine and the launch animation all start again.
func (ui *desktopUI) restart() {
	exe, err := os.Executable()
	if err != nil {
		ui.notice("Restart", err.Error())
		return
	}
	ui.restartInto(exe)
}

// restartInto replaces this process with exe, with the same arguments.
func (ui *desktopUI) restartInto(exe string) {
	platform.Devf("ui", "restart (Ctrl+Shift+R)")
	ui.release()
	// The binary may be in the middle of being rebuilt: wait for it rather
	// than fail, since after release this process cannot go on.
	var failure error
	for attempt := 0; attempt < 50; attempt++ {
		failure = platform.RestartProcess(exe)
		time.Sleep(100 * time.Millisecond)
	}
	fmt.Fprintln(os.Stderr, "1loop: could not restart:", failure)
	os.Exit(1)
}

func (ui *desktopUI) shortcut(s fyne.Shortcut) bool {
	if _, copies := s.(*fyne.ShortcutCopy); copies {
		// Ctrl+C with the prompt focused but nothing selected in it: the
		// text selected in the conversation is what is meant.
		return (ui.prompt == nil || ui.prompt.SelectedText() == "") && ui.copySelection()
	}
	if _, custom := s.(*desktop.CustomShortcut); !custom {
		return false
	}
	return ui.runShortcut(s) // keybindings.go
}

// release stops background work and saves, before closing or restarting.
func (ui *desktopUI) release() {
	ui = ui.mainView() // whichever window asked: every window goes
	ui.cancelChatLoad()
	if ui.frames != nil {
		// No more frame-hook redraws: once seen right before a window that
		// was closing hung in GLFW's event poll.
		ui.frames.stop()
	}
	ui.shutdown() // every run's context derives from it
	ui.closeLoopy()
	for _, chat := range ui.chats {
		chat.tasks.StopAll() // a background server must not outlive 1loop
	}
	agent.StopEveryClaude()
	browser.StopLent() // nor the browser lent to a server
	for _, view := range ui.allPanes() {
		if view != ui {
			view.releaseWindow() // its chat's panel goes back to the chat, disposed with it below
		}
	}
	ui.panel.dispose()
	ui.ipcServer.Close()
	ui.remote.close()
	extensions.Servers.CloseAll() // the MCP servers 1loop started
	ui.mark.stop()
	ui.workMark.stop()
	ui.presence.Close()
	ui.persist(true)
	ui.browser.WaitClosed() // Chrome writes its profile as it closes
	crash.Clean()           // a clean quit or restart: nothing to report next time
}

// fitLabel is a single line of text that ellipsises to the space it gets.
type fitLabel struct {
	widget.BaseWidget
	text  string
	size  float32
	color color.Color
	label *canvas.Text
	// roll: a new text rises in as the last one rises out (the run's
	// status line), instead of replacing it in place.
	roll     bool
	leaving  *canvas.Text
	progress float32 // of the roll, 1 when still
	anim     *fyne.Animation
}

func newFitLabel(text string, size float32, c color.Color) *fitLabel {
	label := &fitLabel{text: text, size: size, color: c, label: textLine(text, size, c), progress: 1}
	label.ExtendBaseWidget(label)
	return label
}

func (label *fitLabel) SetText(text string) {
	if text == label.text {
		return
	}
	if label.roll && label.text != "" && text != "" && label.Visible() && motionOn() {
		if label.leaving == nil {
			label.leaving = textLine("", label.size, label.color)
		}
		label.leaving.Text = label.label.Text
		stopMotion(&label.anim)
		label.anim = motion(180*time.Millisecond, fyne.AnimationEaseOut, func(p float32) {
			label.progress = p
			label.Refresh()
		})
	}
	label.text = text
	label.Refresh()
}

func (label *fitLabel) CreateRenderer() fyne.WidgetRenderer { return &fitLabelRenderer{label} }

type fitLabelRenderer struct{ fitLabel *fitLabel }

const fitLabelRoll = 7 // how far a rolled text travels, in points

func (renderer *fitLabelRenderer) Layout(size fyne.Size) {
	label := renderer.fitLabel
	label.label.Text = fitText(label.text, label.size, fyne.TextStyle{}, size.Width)
	y := (size.Height - label.label.MinSize().Height) / 2
	label.label.Move(fyne.NewPos(0, y+(1-label.progress)*fitLabelRoll))
	if label.leaving != nil {
		label.leaving.Move(fyne.NewPos(0, y-label.progress*fitLabelRoll))
	}
}

func (renderer *fitLabelRenderer) MinSize() fyne.Size {
	return fyne.NewSize(24, textSize("Ag", renderer.fitLabel.size, fyne.TextStyle{}).Height)
}

// Refresh fades the rolling texts in a few steps of opacity: each colour
// of a text is a texture of its own.
func (renderer *fitLabelRenderer) Refresh() {
	label := renderer.fitLabel
	ink := color.NRGBAModel.Convert(label.color).(color.NRGBA)
	label.label.Color = withAlpha(ink, quantize(label.progress, 4))
	if label.leaving != nil {
		label.leaving.Color = withAlpha(ink, quantize(1-label.progress, 4))
		if label.progress >= 1 {
			label.leaving.Text = ""
		}
		label.leaving.Refresh()
	}
	renderer.Layout(label.Size())
	label.label.Refresh()
}

func (renderer *fitLabelRenderer) Objects() []fyne.CanvasObject {
	if renderer.fitLabel.leaving == nil {
		return []fyne.CanvasObject{renderer.fitLabel.label}
	}
	return []fyne.CanvasObject{renderer.fitLabel.leaving, renderer.fitLabel.label}
}

func (renderer *fitLabelRenderer) Destroy() {}

// flatScrollTheme drops the scroll edge shadows: the conversation fades
// under the composer instead of ending on a hard line.
type flatScrollTheme struct{ fyne.Theme }

func (themeSpec flatScrollTheme) Color(name fyne.ThemeColorName, v fyne.ThemeVariant) color.Color {
	if name == theme.ColorNameShadow {
		return color.Transparent
	}
	return themeSpec.Theme.Color(name, v)
}

// stripScroll is container.NewHScroll for a strip of controls (tabs, chips,
// buttons) that may run past its width. It draws no bar: on a strip one row
// high, the bar would take the pointer over the lower half of the controls
// (#633). The wheel still scrolls it, and its edge shadows show that more
// lies beyond.
func stripScroll(content fyne.CanvasObject) (*container.Scroll, fyne.CanvasObject) {
	scroll := container.NewHScroll(content)
	return scroll, container.NewThemeOverride(scroll, barlessTheme{loopTheme{theme.DefaultTheme()}})
}

// barRoom is what content keeps free along a scroll's right edge, where its
// bar is drawn, wide under the pointer (#633): for rows whose last element
// sits at that edge (a size, a count, a check mark).
const barRoom = scrollbar.Edge + scrollbar.Wide + 4

// clearOfBar pads content so the scroll's bar never covers its right end.
func clearOfBar(content fyne.CanvasObject) fyne.CanvasObject {
	return padded(0, 0, 0, barRoom, content)
}

// strip is stripScroll where only the strip itself is wanted.
func strip(content fyne.CanvasObject) fyne.CanvasObject {
	_, object := stripScroll(content)
	return object
}

// barlessTheme gives a scroll no bar: no width, so nothing takes the pointer.
type barlessTheme struct{ fyne.Theme }

func (themeSpec barlessTheme) Size(name fyne.ThemeSizeName) float32 {
	switch name {
	case theme.SizeNameScrollBar, theme.SizeNameScrollBarSmall:
		return 0
	}
	return themeSpec.Theme.Size(name)
}

func (ui *desktopUI) build() fyne.CanvasObject {
	if ui == ui.mainView() { // once, not for each window
		watchReducedMotion()
	}
	ui.tips = newTipLayer()
	ui.buildSettings()
	sidebar := ui.buildSidebar()
	ui.buildChat()
	ui.buildPaneBox()
	ui.chatArea = container.NewStack(ui.paneBox)
	ui.buildPanel() // one side panel for every pane of the window (panes.go)
	// Links in any window act on the window the user works in (windows.go).
	openCitation = func(link string) { ui.activeView().openCitation(link) }
	openReference = func(link string) { ui.activeView().openReference(link) }
	openFileLink = func(link string) { ui.activeView().openFileLink(link) }
	hoverReference = func(link string, at fyne.Position) { ui.activeView().hoverReference(link, at) }
	refRepository = func() string { return ui.activeView().chatRepository() }
	ui.buildTitleBar(sidebar)
	ui.sideColumn = sidebar
	ui.drops = newDropView()
	layers := []fyne.CanvasObject{ui.root}
	if ui.chrome {
		ui.pictureLayer = container.New(underTitleBar{ui})
		ui.pictureLayer.Hide()
		layers = append(layers, ui.pictureLayer, resizeEdges(ui.window))
	}
	return container.NewStack(append(layers, ui.drops.layer, ui.tips.layer)...)
}

// buildChat builds a pane's chat area (ui.split): the conversation, the
// composer and the side panel.
func (ui *desktopUI) buildChat() {
	ui.chatSel.ui = ui

	// Conversation column. While the model works, the animated ring sits
	// under the last message.
	afterTypeset = func() { // every window's formulas (windows.go)
		if ui.ctx.Err() == nil {
			for _, view := range ui.allPanes() {
				if load := view.loadingChat; load != nil {
					view.items.reset()
					load.measured = 0
					continue
				}
				view.relayoutColumn()
			}
		}
	}
	ui.items = &transcriptLayout{ui: ui}
	ui.items.reset()
	ui.transcript = container.New(ui.items)
	ui.items.veils = container.NewWithoutLayout()
	ui.items.cards = container.NewWithoutLayout()
	ui.transcriptBox = container.NewStack(ui.items.cards, ui.transcript, ui.items.veils)
	ui.views, ui.copyRows = map[int]any{}, map[int]*fyne.Container{}
	ui.workMark = newLoopMark(inlineMarkSize)
	ui.thinkLabel = newFitLabel("", 14, colMuted)
	ui.thinkLabel.roll = true
	// A tap on the line brings back questions closed without an answer.
	ui.thinking = container.NewStack(
		container.NewBorder(nil, nil, container.NewCenter(ui.workMark.image), nil, padded(0, 0, 12, 0, ui.thinkLabel)),
		newTapArea(ui.reopenQuestions))
	ui.inlineSlot = container.NewStack(ui.thinking)
	ui.inlineRow = padded(6, 0, 4, 0, ui.inlineSlot)
	ui.inlineRow.Hide()
	ui.dockRow = container.NewStack()
	ui.dockRow.Hide()
	ui.pendingBox = container.NewVBox()
	ui.footerSpace = canvas.NewRectangle(color.Transparent) // the composer floats over the end (glassFooterLayout)
	ui.nextStep = container.NewVBox()
	ui.column = container.NewVBox(ui.transcriptBox, ui.nextStep, ui.inlineRow, ui.pendingBox, ui.footerSpace)
	// Behind the column, over the whole width: a press in the margins starts
	// a selection too (selectCatcher).
	ui.scroll = newKineticVScroll(container.NewStack(newSelectCatcher(ui), container.New(columnLayout{width: 760, inset: 24, endInset: ui.panelToggleInset}, ui.column)))
	ui.followTail = true
	ui.scroll.OnScrolled = func(position fyne.Position) {
		// A small tolerance absorbs fractional pixel rounding at the bottom.
		// Content.Size, not MinSize: MinSize walks the whole chat on every event.
		bottom := fyne.Max(0, ui.scroll.Content.Size().Height-ui.scroll.Size().Height)
		ui.followTail = bottom-position.Y <= 2
		ui.syncFooterFade()
		ui.chatBar.sync()
		relayout(ui.transcript) // items entering the view come back, those leaving it rest
	}
	ui.mark = newLoopMark(60)
	ui.welcome = container.NewCenter(container.NewVBox(
		container.NewCenter(ui.mark.image), spacer(0, 18),
		container.NewCenter(textLine("What shall we build today?", 24, colText)), spacer(0, 4),
		container.NewCenter(textLine("Your project. Your model. One loop.", 14, colMuted)), spacer(0, 40)))
	// No scroll edge shadow between the conversation and the composer: the
	// conversation fades under the composer while more of it lies below
	// (footerGlass).
	scroll := container.NewThemeOverride(ui.scroll, chatScrollTheme{flatScrollTheme{loopTheme{theme.DefaultTheme()}}})
	ui.chatWait = newLoopMark(56)
	ui.chatWaitView = container.NewStack(canvas.NewRectangle(colBackground), container.NewCenter(container.NewVBox(
		container.NewCenter(ui.chatWait.image), spacer(0, 12),
		container.NewCenter(textLine("Loading conversation…", 14, colMuted)))))
	ui.chatWaitView.Hide()
	ui.chatViewport = container.NewStack(ui.welcome, scroll, ui.chatWaitView, ui.buildFind())
	ui.scroll.Hide()

	ui.footerGlass = newFooterGlass()
	footer := ui.buildFooter()
	conversation := container.New(&glassFooterLayout{ui: ui, glass: ui.footerGlass},
		ui.chatViewport, ui.footerGlass.fade, ui.footerGlass.floor, footer)
	// The activity line may sit beside the composer (dockActivity): the
	// dock layer floats over the conversation's bottom left corner.
	conversation = container.New(dockLayout{ui}, conversation, ui.dockRow)
	// The scrollbar is drawn over all of it, above the composer's fade
	// (#609), clear of the side panel's handle (#610).
	ui.chatBar = newChatScrollBar(ui)
	ui.jumpEnd = ui.newJumpEnd()
	conversation = container.New(chatBarLayout{ui: ui, footer: footer}, conversation, ui.chatBar, ui.jumpEnd)
	ui.conversation = conversation
}

// buildPanel builds the window's side panel beside its chat area (ui.split).
// A split window has one panel for all its panes: it shows the chat of the
// pane with the focus, and the tabs of every pane's chat (panes.go).
func (ui *desktopUI) buildPanel() {
	// One button opens and folds the side panel: in the panel's header when
	// it is open, at the same place over the conversation when it is folded
	// (splitLayout). The title bar has none.
	ui.panelToggle = newRow("", iconPanel, styleWindow, func() {
		if ui.panel.target > 0 {
			ui.panel.fold()
		} else {
			ui.panel.unfold()
		}
	})
	ui.panelToggle.surface = true
	ui.panelToggle.onHover = func(in bool) {
		if in {
			ui.tips.show(ui.panelToggle, "Toggle side panel")
		} else {
			ui.tips.hide()
		}
	}
	ui.panel = newToolPanel(ui)
	ui.split = container.New(splitLayout{ui.panel}, ui.chatArea, ui.panel.view, newPanelResizeHandle(ui.panel), ui.panelToggle)
}

// panelToggleInset is the right-hand clearance reserved in the chat column so
// the folded panel toggle never overlaps transcript text, tables or buttons.
func (ui *desktopUI) panelToggleInset() float32 {
	if ui.panel == nil || ui.panel.target > 0 || ui.panelToggle == nil || !ui.panelToggle.Visible() {
		return 0
	}
	if !ui.isTopRightPane() {
		return 0
	}
	return 12 + ui.panelToggle.MinSize().Width + 8
}

// buildTitleBar builds the window around its panes: the title bar, the
// settings page over the chat area and the sidebar beside it (ui.root).
func (ui *desktopUI) buildTitleBar(sidebar fyne.CanvasObject) {
	// Title bar: conversation title, drag region and window controls.
	ui.header = newFitLabel("New chat", 14, colMuted)
	ui.expand = newRow("", iconSidebar, styleWindow, ui.toggleSidebar)
	ui.expand.Hide()
	right := container.New(layout.NewCustomPaddedHBoxLayout(2))
	if ui.chrome {
		right.Add(windowControls(ui.window, ui.closeWindow, func() bool { return !ui.inLoopy }))
	}
	ui.parentLink = newRow("", iconSubchat, styleChip, ui.openParent)
	ui.parentLink.Hide()
	ui.headerBar = container.NewBorder(nil, nil, padded(0, 0, 0, 8, container.NewCenter(ui.expand)), right,
		container.NewBorder(nil, nil, nil, container.NewCenter(ui.parentLink), ui.header))
	var header fyne.CanvasObject = padded(14, 8, 24, 24, ui.headerBar)
	if ui.chrome {
		header = container.NewStack(newDragArea(ui.window), padded(8, 4, 20, 8, ui.headerBar))
	}
	ui.serverBusy = newActivityLine()
	header = container.NewStack(header, container.NewBorder(nil, ui.serverBusy, nil, nil))
	ui.titleBar = header
	// The settings page takes the conversation's place while it is open.
	ui.curtain = newPageCurtain()
	ui.mainFill = canvas.NewRectangle(colBackground)
	main := container.NewStack(ui.mainFill, container.NewBorder(header, nil, nil, nil, container.NewStack(ui.split, ui.prefs.view, ui.curtain.cover)))
	// No rule between the panes: the sidebar only casts a faint shadow.
	shade := canvas.NewHorizontalGradient(color.NRGBA{B: 1, A: 0x2a}, color.NRGBA{B: 1}) // shadowInk: kept by a change of theme
	ui.pane = &paneLayout{shown: 1, shade: 14, chosen: &ui.sidebarWidth}
	ui.sideHandle = newSidebarHandle(ui)
	ui.root = container.New(ui.pane, sidebar, main, shade, ui.sideHandle)
}

// buildFooter assembles the context line, the queue tray and the composer
// card: the card's own outline is the only edge of the input area.
func (ui *desktopUI) buildFooter() fyne.CanvasObject {
	ui.prompt = newChatEntry()
	ui.prompt.placeholders = promptPlaceholders
	ui.prompt.SetPlaceHolder(ui.prompt.placeholders[0])
	ui.prompt.send = ui.submit
	ui.prompt.steer = ui.steerNow
	// The message being typed will go to the model: open the connection now.
	ui.prompt.typing = func() {
		if ui.server == nil {
			ui.backend.Prewarm(ui.cfg)
		}
		ui.updateCommandMenu()
	}
	ui.prompt.escape = func() {
		if ui.editor.open {
			ui.editor.close()
			return
		}
		ui.finishEdit(false)
		ui.clearSelection()
	}
	ui.window.Canvas().SetOnTypedKey(ui.windowTypedKey)
	ui.prompt.shortcut = ui.shortcut
	ui.prompt.paste = ui.pasteFromClipboard
	ui.prompt.oversize = ui.attachText
	ui.prompt.switched = ui.switchAttachments
	if ui.drafts == nil { // one set for every window (windows.go)
		ui.drafts = loadPromptDrafts(filepath.Join(filepath.Dir(ui.statePath), "drafts.json"))
	}
	ui.prompt.bindDrafts(ui.drafts)
	ui.prompt.resized = func() {
		if ui.split != nil {
			relayout(ui.split)
		}
	}

	ui.model = newPicker(ui.window, "Loading models…", styleChip, func(label string) {
		if choice, ok := ui.choices[label]; ok {
			ui.selectModel(choice)
		}
	})
	ui.model.row.onTap = func() {
		if ui.server != nil {
			ui.server.modelMenu()
			return
		}
		ui.modelMenu()
	}
	ui.send = newIconButton(iconSend, colAmber, colInk, ui.submit)
	ui.send.iconPx = 20
	ui.send.onHover = func(in bool) {
		if in {
			tip := "Send message · Enter"
			if ui.current != nil && ui.current.run != nil {
				tip = "Queue for the next turn · Enter"
			}
			ui.tips.show(ui.send, tip)
		} else {
			ui.tips.hide()
		}
	}
	ui.steer = newRow("Steer", iconArrowTurn, styleChip, ui.steerNow)
	ui.steer.onHover = func(in bool) {
		if in {
			ui.tips.show(ui.steer, "Join the current task at the next step · Ctrl+Enter")
		} else {
			ui.tips.hide()
		}
	}
	ui.steer.Hide()
	ui.stop = newIconButton(iconStop, colText, colBackground, func() {
		if ui.current != nil {
			platform.Devf("ui", "stop pressed for %q", ui.current.Title)
		}
		ui.stopRun()
	})
	ui.stop.iconPx = 20
	ui.stop.onHover = func(in bool) {
		if in {
			ui.tips.show(ui.stop, "Stop the current task and pause the queue")
		} else {
			ui.tips.hide()
		}
	}
	ui.stop.Hide()
	ui.approvalControl = newRow("", iconShield, styleChip, func() {
		if ui.server != nil {
			ui.server.approvalMenu()
			return
		}
		ui.approvalMenu()
	})
	ui.updateApprovalControl()
	ui.attach = newIconButton(iconPlus, overlay(0x0d), color.NRGBA{}, nil)
	ui.attach.iconPx, ui.attach.padPx = 18, 6
	ui.attach.onTap = func() {
		showMenu(ui.window, ui.attach, []menuAction{
			{label: "Paste image", detail: "From the clipboard", icon: iconCopy, run: func() {
				if ui.pasteBrowserImage() {
					return
				}
				if err := ui.pasteImage(); err != nil {
					message := err.Error()
					if !errors.Is(err, errNoClipboardImage) {
						message = "Could not read the clipboard: " + message
					}
					ui.notice("Paste", message+".")
				}
			}},
			{label: "Attach files…", detail: "Copy to the workspace tmp folder", icon: iconFolder, run: ui.pickFiles},
			{label: "Attach images…", detail: "Choose files on this computer", icon: iconFolder, run: ui.pickImages},
		})
	}

	// The settings sit on the left and the run controls on the right, send
	// last: Steer and Stop come and go in the free space between the two,
	// so nothing else moves when a task starts or ends.
	ui.model.row.truncate = true // a long model name is cut short rather than pushed out of the card
	settings := container.New(composerSettingsLayout{model: ui.model.row}, container.NewCenter(ui.approvalControl), ui.model.row)
	actions := container.New(composerActionsLayout{}, ui.steer, ui.stop, ui.send)
	ui.controls = container.New(&composerControlsLayout{}, settings, actions)
	ui.model.relayout = ui.controls.Refresh

	// The card: no line of light along its top edge, which showed as a
	// brighter pixel row above the prompt.
	card := canvas.NewRectangle(colSurface)
	card.CornerRadius = rounded(18)
	card.StrokeColor = colBorder
	card.StrokeWidth = 1
	// The card floats on a soft shadow; focused, an amber halo lights up around it.
	drop, glow := newShadow(2.2), newGlow(colAmber, 0.28)
	onRepaint = append(onRepaint, func() { drop.setOpacity(1) })                 // lighter on a light theme
	onRepaint = append(onRepaint, func() { drop.setOpacity(1); drop.refresh() }) // its strength is the theme's
	var glowAnim *fyne.Animation
	glowLevel := float32(0)
	ui.prompt.onFocus = func(focused bool) {
		if focused {
			ui.activate() // typing in a pane gives it the focus (panes.go)
		}
		from, to := colBorder, colBorderHot
		if !focused {
			from, to = to, from
		}
		canvas.NewColorRGBAAnimation(from, to, 160*time.Millisecond, func(c color.Color) {
			card.StrokeColor = c
			card.Refresh()
		}).Start()
		if glowAnim != nil {
			glowAnim.Stop()
		}
		start, target := glowLevel, float32(0)
		if focused {
			target = 1
		}
		glowAnim = motion(200*time.Millisecond, fyne.AnimationEaseOut, func(p float32) {
			glowLevel = start + (target-start)*p
			glow.setOpacity(glowLevel)
			glow.refresh()
		})
	}
	ui.attachRow = container.New(layout.NewCustomPaddedHBoxLayout(8))
	// The optional rows are hidden with their margins: a hidden child inside
	// a visible padded box would still take its padding and the gap after it.
	_, tray := stripScroll(ui.attachRow)
	ui.attachTray = padded(2, 4, 2, 0, tray)
	ui.attachTray.Hide()
	input := container.NewThemeOverride(ui.prompt, bareInputTheme{loopTheme{theme.DefaultTheme()}})
	ui.editor = newPromptEditor(ui)
	line := container.New(editorGrowLayout{ui.editor}, container.New(promptLineLayout{}, input, ui.attach, ui.editor.gutter, ui.editor.button))
	pencil := canvas.NewImageFromResource(tinted(iconPencil, colAmber))
	pencil.SetMinSize(fyne.NewSquareSize(14))
	cancelEdit := newRow("Cancel", nil, styleChip, func() { ui.finishEdit(false) })
	cancelEdit.size = 12.5
	ui.editBar = padded(0, 0, 4, 0, container.NewBorder(nil, nil,
		container.NewHBox(container.NewCenter(pencil), textLine("Editing a queued message", 12.5, colAmber)),
		container.NewHBox(container.NewCenter(textLine("Enter to save · Esc to cancel", 12, colFaint)), cancelEdit)))
	ui.editBar.Hide()
	body := container.NewStack(blurBehind("composer", card, &colSurface), padded(8, 8, 10, 10, container.NewVBox(ui.editBar, ui.attachTray, line, ui.controls)))
	// The halo over the shadow: its amber reaches the card evenly all around.
	composer := container.New(&haloLayout{drop: drop, glow: glow, radius: 18}, append(append(drop.objects(), glow.objects()...), body)...)
	ui.composer = composer

	// Messages waiting for the running task sit in a tray on top of the card.
	ui.queueTitle = newFitLabel("", 12.5, colMuted)
	clear := newRow("Clear", nil, styleChip, ui.clearQueue)
	clear.size = 12.5
	ui.queueList = container.New(layout.NewCustomPaddedVBoxLayout(0))
	trayBg := canvas.NewRectangle(colPopover)
	trayBg.TopLeftCornerRadius, trayBg.TopRightCornerRadius = rounded(12), rounded(12)
	trayBg.StrokeColor = colBorderSoft
	trayBg.StrokeWidth = 1
	trayBody := container.NewVBox(container.NewBorder(nil, nil, nil, clear, padded(0, 0, 8, 0, ui.queueTitle)), ui.queueList)
	ui.queueTray = padded(0, 0, 16, 16, container.NewStack(trayBg, padded(4, 6, 4, 4, trayBody)))
	ui.queueTray.Hide()

	ui.folder = newRow(ui.folderLabel(), theme.FolderIcon(), styleChip, nil)
	ui.folder.onTap = func() { ui.projectMenu(ui.folder) }
	ui.machine = newRow(ui.targetLabel(), theme.ComputerIcon(), styleChip, ui.targetMenu)
	ui.serverStatus = newFitLabel("", 12, colFaint)
	ui.serverStatus.Hide()
	contextRow := container.NewBorder(nil, nil, container.NewHBox(ui.folder, ui.machine), nil, ui.serverStatus)
	// The model's questions sit just above the card, with a gap: they belong
	// to the chat, not to the message being written (#434).
	ui.questionSlot = container.New(&questionSlotLayout{gap: 8})
	ui.questionSlot.Hide()
	stack := container.New(layout.NewCustomPaddedVBoxLayout(0), ui.buildLendBar(), ui.buildAwayBar(), padded(0, 6, 4, 4, contextRow), ui.buildCommandMenu(), ui.questionSlot, ui.queueTray, composer)
	return padded(0, 0, 24, 24, container.New(columnLayout{width: 760, inset: 0}, padded(0, 18, 0, 0, stack)))
}

func (ui *desktopUI) updateHeader() {
	ui.folder.SetText(ui.folderLabel())
	title := "New chat"
	if ui.current != nil {
		title = ui.current.Title
	}
	if ui.paneTitle != nil {
		ui.paneTitle.SetText(title)
	}
	if ui.desktopApp != nil && ui.focused() != ui {
		return // the title bar shows the pane with the focus (panes.go)
	}
	if ui.prefs != nil && ui.prefs.open {
		title = ui.prefs.headerText()
	}
	ui.header.SetText(title)
	ui.showParentLink()
}

// draftKey names the draft the prompt shows: the open chat's, or the start
// screen's for the current project.
func (ui *desktopUI) draftKey() string {
	if ui.current != nil {
		return ui.current.ID
	}
	if ui.server != nil {
		return ui.server.draftKey("") + ui.cfg.Workspace
	}
	return newChatDraft + ui.cfg.MachineID + ui.cfg.Workspace + ui.draftSuffix
}

func (ui *desktopUI) startNew() { ui.startNewIn("") }

// startNewIn shows the start screen, for a chat of the project that goes in
// folder, one of its chat folders ("" for none).
func (ui *desktopUI) startNewIn(folder string) {
	ui.newIn = folder
	ui.cancelChatLoad()
	platform.Devf("ui", "new chat screen (workspace %s)", ui.cfg.Workspace)
	ui.syncProjectTheme()
	if ui.server != nil {
		ui.server.selectChat("")
	}
	ui.prefs.close()
	ui.clearSelection()
	ui.finishEdit(false)
	ui.current = nil
	ui.cfg.ClearSessions()
	ui.cfg.RanWith = nil
	ui.leaveScratch()
	ui.useProjectModel() // the project's default model, if it has one (project_model.go)
	ui.prompt.switchDraft(ui.draftKey())
	ui.scroll.rest() // what the wheel still owed the last chat
	ui.followTail = true
	ui.transcript.RemoveAll()
	ui.items.reset()
	ui.views, ui.copyRows = map[int]any{}, map[int]*fyne.Container{}
	ui.showPanel(nil)
	ui.find.reset()
	ui.showTranscript(false)
	ui.curtain.reveal()
	ui.syncRun()
	ui.mark.intro()
	ui.updateHeader()
	ui.renderChats()
	ui.refreshContextUsage()
	ui.window.Canvas().Focus(ui.prompt)
}

// showTranscript swaps the welcome screen and the conversation.
func (ui *desktopUI) showTranscript(show bool) {
	if show {
		ui.welcome.Hide()
		ui.scroll.Show()
	} else {
		ui.scroll.Hide()
		ui.welcome.Show()
	}
	ui.syncFooterFade()
}

// syncFooterFade shows the fade above the composer only while more of the
// conversation lies below it, with the tolerance followTail is told with.
// Called wherever the view or the conversation's height changes.
func (ui *desktopUI) syncFooterFade() {
	bottom := fyne.Max(0, ui.scroll.Content.Size().Height-ui.scroll.Size().Height)
	ui.footerGlass.veil(ui.scroll.Visible() && bottom-ui.scroll.Offset.Y > 2)
	ui.chatBar.sync() // the same moments move the scrollbar's thumb
	ui.syncJumpEnd()
}

func codeText(text string) fyne.CanvasObject {
	if strings.HasPrefix(text, "--- ") || strings.HasPrefix(text, "diff --git ") {
		var segments []widget.RichTextSegment
		for _, line := range strings.SplitAfter(text, "\n") {
			name := theme.ColorNameForeground
			if strings.HasPrefix(line, "+") {
				name = theme.ColorNameSuccess
			} else if strings.HasPrefix(line, "-") {
				name = theme.ColorNameError
			} else if strings.HasPrefix(line, "@@") {
				name = theme.ColorNamePlaceHolder
			}
			segments = append(segments, &widget.TextSegment{Text: line, Style: widget.RichTextStyle{
				Inline:    true,
				ColorName: name,
				TextStyle: fyne.TextStyle{Monospace: true},
			}})
		}
		rich := widget.NewRichText(segments...)
		rich.Wrapping = fyne.TextWrapBreak
		return rich
	}
	l := widget.NewLabelWithStyle(text, fyne.TextAlignLeading, fyne.TextStyle{Monospace: true})
	l.Selectable = true
	l.Wrapping = fyne.TextWrapBreak
	return l
}

// codeBlock frames code in a dark well that scrolls past a sensible height.
func codeBlock(text string, maxHeight float32) fyne.CanvasObject {
	code := codeText(text)
	scroll := container.NewScroll(code)
	lines := float32(strings.Count(text, "\n") + 1)
	line := textSize("Ag", theme.TextSize(), fyne.TextStyle{Monospace: true}).Height + theme.LineSpacing()
	scroll.SetMinSize(fyne.NewSize(0, fyne.Min(maxHeight, fyne.Max(48, lines*line+16))))
	return surface(scroll, colCode, colBorderSoft, 10, 4)
}

// modal opens a themed sheet with a title, a body and right-aligned actions.
// With no actions it shows a single "Close" button.
func (ui *desktopUI) modal(title string, body fyne.CanvasObject, width float32, onDismiss func(), actions ...*tapRow) *sheet {
	return showModal(ui.window.Canvas(), title, body, width, onDismiss, actions...)
}

// showModal is a titled sheet over a window's content, with its buttons.
func showModal(canvas fyne.Canvas, title string, body fyne.CanvasObject, width float32, onDismiss func(), actions ...*tapRow) *sheet {
	var dialog *sheet
	closeButton := newRow("", iconClose, styleWindow, func() { dialog.dismiss() })
	heading := textLine(title, 16, colText)
	heading.TextStyle = fyne.TextStyle{Bold: true}
	if len(actions) == 0 {
		actions = []*tapRow{newRow("Close", nil, styleOutline, func() { dialog.dismiss() })}
	}
	buttons := container.New(layout.NewCustomPaddedHBoxLayout(8), layout.NewSpacer())
	for _, action := range actions {
		buttons.Add(action)
	}
	content := container.NewBorder(
		padded(0, 12, 0, 0, container.NewBorder(nil, nil, nil, closeButton, container.NewHBox(heading))),
		padded(16, 0, 0, 0, buttons), nil, nil, body)
	dialog = newSheet(canvas, content, width)
	dialog.onDismiss = onDismiss
	dialog.Show()
	canvas.Focus(dialog)
	return dialog
}

func (ui *desktopUI) notice(title, text string) {
	label := widget.NewLabel(text)
	label.Wrapping = fyne.TextWrapWord
	ui.modal(title, label, 420, nil)
}

// warnFlatpakPermissions says, once the window is up, which of the
// Flatpak's permissions the user revoked and what that stops.
func (ui *desktopUI) warnFlatpakPermissions() {
	problems := platform.FlatpakPermissionProblems()
	if len(problems) == 0 {
		return
	}
	text := strings.Join(problems, "\n\n") + "\n\nRestart 1loop after changing its permissions. See docs/INSTALL.md (Flatpak) for what each one is for."
	label := widget.NewLabel(text)
	label.Wrapping = fyne.TextWrapWord
	label.Selectable = true
	ui.modal("Missing Flatpak permissions", label, 520, nil)
}

// runningBackgroundTasks counts the chat's commands still running in the
// background: its ring turns, and its row in the list shows it busy, until
// the last one ends.
func (chat *conversation) runningBackgroundTasks() int {
	if chat == nil || chat.tasks == nil {
		return 0
	}
	n := 0
	for _, task := range chat.tasks.Snapshot() {
		if task.Running {
			n++
		}
	}
	return n
}

// syncRun shows the open chat's run state: the stop button, the activity
// line under the conversation and the waiting messages.
func (ui *desktopUI) syncRun() {
	ui.tips.hide()
	if ui.settled != nil {
		ui.settled.Stop()
		ui.settled = nil
	}
	if ui.server != nil {
		ui.server.syncRun()
		ui.controls.Refresh()
		ui.renderQueue()
		ui.syncCopies()
		ui.relayoutColumn()
		return
	}
	var currentTurn *turn
	if ui.current != nil && ui.current.run != nil {
		currentTurn = ui.current.run.turn
	}
	if currentTurn != nil {
		ui.mark.stop()
		ui.steer.Show()
		ui.stop.Show()
		ui.showActivityLine(true)
		ui.applyActivity(currentTurn)
	} else if bg := ui.current.runningBackgroundTasks(); bg > 0 {
		ui.send.Show()
		ui.steer.Hide()
		ui.stop.Hide()
		ui.showActivityLine(true)
		ui.workMark.setState("bash")
		if bg == 1 {
			ui.thinkLabel.SetText("Running background task…")
		} else {
			ui.thinkLabel.SetText(fmt.Sprintf("Running %d background tasks…", bg))
		}
	} else {
		ui.send.Show()
		ui.steer.Hide()
		ui.stop.Hide()
		ui.showActivityLine(false)
		ui.workMark.setState("brand")
	}
	ui.controls.Refresh()
	ui.renderQueue()
	ui.syncCopies()
	ui.relayoutColumn()
}

// runStarted marks a chat as working.
func (ui *desktopUI) runStarted(chat *conversation, run *chatRun) {
	ui = ui.viewOf(chat) // the window showing it (windows.go)
	ui.dropChatView(chat)
	platform.Devf("run", "start %q [%s]: %s %s, effort %q, approval %q, session %q, on screen %v",
		chat.Title, chat.ID, chat.Config.Provider, chat.Config.Model, chat.Config.Effort, agent.ApprovalFor(ui.approvalMode, chat.Config), chat.Config.Session, chat == ui.current)
	run.started = time.Now()
	if run.ended == nil {
		run.ended = make(chan struct{})
	}
	cancel := run.cancel
	run.cancel = func() { run.stopped = true; cancel() }
	chat.run = run
	chat.failed = false
	ui.remote.metaChanged(chat)
	if ui.remote != nil {
		ui.remote.broadcast("turn_start", ipc.TurnStartEvent{
			Chat:      chat.ID,
			Title:     chat.Title,
			Workspace: chat.Config.Workspace,
			Model:     chat.Config.Model,
			Effort:    chat.Config.Effort,
		})
	}
	if parent := ui.parentOf(chat); parent != nil { // its state in the parent's Tasks
		ui.panel.todoChanged(parent)
	}
	ui.syncPresence()
	if chat == ui.current {
		ui.syncRun()
	}
	ui.renderChats()
}

// runEnded closes a chat's run. ended is the ring shown briefly under the
// answer when the chat is on screen: "done" or "stopped".
func (ui *desktopUI) runEnded(chat *conversation, ended string) {
	ui = ui.viewOf(chat) // the window showing it (windows.go)
	run := chat.run
	if run != nil && run.stopped && !run.paused {
		ended = "stopped"
	}
	if run != nil && run.leaving {
		chat.lastLeft = run
	}
	if run != nil {
		platform.Devf("run", "end %q [%s]: %s after %s, on screen %v", chat.Title, chat.ID, ended, time.Since(run.started).Round(time.Millisecond), chat == ui.current)
	}
	chat.run = nil
	if run != nil {
		defer close(run.ended)
	}
	ui.remote.metaChanged(chat)
	if ui.remote != nil {
		status := ended
		if run != nil && !run.stopped && ended == "stopped" {
			status = "failed"
		}
		ui.remote.broadcast("turn_end", ipc.TurnEndEvent{
			Chat:        chat.ID,
			Title:       chat.Title,
			Workspace:   chat.Config.Workspace,
			Ended:       status,
			Paused:      run != nil && run.paused,
			LastMessage: lastChatMessage(chat),
		})
	}
	ui.syncPresence()
	ui.staleAccountLimits(chat.Config.ConnectionID)
	ui.loopyEnded(chat, ended) // a coding task Loopy handed over
	ui.noteLimits(chat.Config.ConnectionID, agent.TurnLimitsInterval(chat.Config.Provider), nil)
	if run != nil && run.approval != nil {
		run.approval.dismiss()
	}
	if run != nil && run.closeReview != nil {
		run.closeReview()
	}
	if run != nil && run.questions != nil {
		run.questions.dismiss()
	}
	// A prompt can arrive after the provider's final inbox check but before
	// this UI callback. Close that gap before announcing that the chat is done.
	// So does another chat's message or 1loop's note a failed turn never
	// read: a subchat's report, left there, was never heard (#584).
	failed := run != nil && !run.stopped && ended == "stopped"
	if (ended == "done" || failed && slices.ContainsFunc(chat.steer, func(m agent.Message) bool { return m.Internal || m.From != nil })) && !chat.Away.Holds() {
		if next, ok := ui.takeNext(chat); ok {
			ui.startIn(chat, next, "")
			ui.save()
			return
		}
		// The goal's next turn, while it is to be worked on (goal.go).
		if next, ok := chat.Goal.Next(chat.Config.Provider); ok {
			ui.startIn(chat, next, "")
			ui.goalUpdated(chat)
			return
		}
	}
	if chat.Goal.Snapshot() != nil {
		ui.panel.todoChanged(chat) // the clock stops, the state changed
	}
	if run != nil && ended == "done" && !run.paused {
		ui.notifyUser(chat, "Done.")
	}
	if run != nil && !run.paused {
		state := agent.SubchatDone
		if ended == "stopped" {
			state = agent.SubchatFailed
			if run.stopped {
				state = agent.SubchatStopped
			}
		}
		ui.turnEnded(chat, state)
	}
	ui.renderChats()
	ui.save()
	if chat != ui.current {
		return
	}
	ui.syncRun()
	ui.refreshContextUsage()
	// The closed ring stays briefly under the answer, then goes away.
	ui.showActivityLine(true)
	ui.workMark.setState(ended)
	ui.thinkLabel.SetText(map[string]string{"done": "Done", "stopped": "Stopped"}[ended])
	ui.relayoutColumn()
	ui.settled = time.AfterFunc(1600*time.Millisecond, func() {
		fyne.Do(func() {
			if chat == ui.current && chat.run == nil {
				ui.syncRun()
			}
		})
	})
	if ui.window.Canvas().Overlays().Top() == nil { // never pull focus out of an open dialog
		ui.window.Canvas().Focus(ui.prompt)
	}
}

// runFailed marks a chat whose run ended on an error, for the tray, unless
// the user saw it fail.
func (ui *desktopUI) runFailed(chat *conversation) {
	ui = ui.viewOf(chat) // the window showing it (windows.go)
	chat.failed = !(chat == ui.current && ui.inForeground)
}

// promptMessage takes what the composer holds as a message.
func (ui *desktopUI) promptMessage() (agent.Message, bool) {
	if problem := ui.attachmentProblem(); problem != "" {
		ui.notice("Attachments", problem)
		return agent.Message{}, false
	}
	text := ui.prompt.Text
	if strings.TrimSpace(text) == "" && len(ui.attachments) == 0 && len(ui.fileAttachments) == 0 {
		return agent.Message{}, false
	}
	messageValue := agent.PromptMessage(text, ui.takeAttachments(), ui.fileAttachments)
	ui.fileAttachments = nil
	ui.renderAttachments()
	ui.prompt.clearSent()
	return messageValue, true
}

// submit is Enter: send, or queue the message behind the running task.
func (ui *desktopUI) submit() {
	if ui.editing != nil {
		ui.finishEdit(true)
		return
	}
	// While the model's questions wait, a message answers them in the user's
	// own words, as "Something else" does (#434).
	if card := ui.shownQuestions; card != nil && card.shown() && len(ui.attachments)+len(ui.fileAttachments) == 0 {
		if text := strings.TrimSpace(ui.prompt.Text); text != "" {
			ui.prompt.clearSent()
			card.reply(text)
			return
		}
	}
	if ui.server != nil {
		ui.server.submit("send")
		return
	}
	text := strings.TrimSpace(ui.prompt.Text)
	chat := ui.current
	// /goal works with every model (#444): 1loop runs it, never the model.
	if command, ok := agent.ParseGoalCommand(text); ok && len(ui.attachments)+len(ui.fileAttachments) == 0 {
		ui.hideCommandMenu()
		if problem := ui.goalCommand(chat, command, true); problem != "" {
			ui.notice("/goal", problem)
		}
		return
	}
	if ui.commandsHere() && len(ui.attachments)+len(ui.fileAttachments) == 0 {
		if name, args, ok := agent.SlashCommand(text); ok && ui.slashCommand(name, args) {
			ui.hideCommandMenu()
			return
		}
	}
	if chat != nil && chat.Away != nil && chat.run == nil {
		ui.ready() // says where it is
		return
	}
	if chat != nil && chat.handoff == nil && agent.HandoffNeeded(ui.runConfig(chat), chat.History) && (text != "" || len(ui.attachments)+len(ui.fileAttachments)+len(chat.queue) > 0) {
		ui.askHandoff(chat, ui.submit)
		return
	}
	if chat != nil && chat.run != nil {
		// Enter while the agent works queues the message: it waits in the
		// tray above the composer and becomes the next turn once the task
		// is over (#433). Ctrl+Enter or Steer (steerNow) joins the task now.
		if message, ok := ui.promptMessage(); ok {
			chat.queue = append(chat.queue, message)
			ui.renderQueue()
		}
		return
	}
	if text == "" && len(ui.attachments) == 0 && len(ui.fileAttachments) == 0 {
		// An empty Enter resumes a queue left behind by a stopped task.
		if chat != nil {
			if next, ok := ui.takeNext(chat); ok {
				ui.start(next)
			}
		}
		return
	}
	if text == "/subchat" || strings.HasPrefix(text, "/subchat ") {
		ui.subchatCommand(strings.TrimPrefix(text, "/subchat"))
		return
	}
	// Claude Code and Antigravity compact their own session: there /compact
	// is sent as it is.
	if !agent.CLIHarness(ui.cfg.Provider) && (text == "/compact" || strings.HasPrefix(text, "/compact ")) {
		ui.prompt.clearSent()
		ui.compactChat(strings.TrimSpace(strings.TrimPrefix(text, "/compact")))
		return
	}
	if !ui.ready() {
		return
	}
	if messageValue, ok := ui.promptMessage(); ok {
		ui.start(messageValue)
	}
}

// steerNow is Ctrl+Enter: the message joins the running task at its next
// step, without waiting for the answer to end.
func (ui *desktopUI) steerNow() {
	if ui.server != nil {
		ui.server.submit("steer")
		return
	}
	chat := ui.current
	if ui.editing != nil || chat == nil || chat.run == nil {
		ui.submit()
		return
	}
	if message, ok := ui.promptMessage(); ok {
		chat.steer = append(chat.steer, message)
		ui.renderQueue()
	}
}

// ready checks that a message can be sent now, and says why not.
func (ui *desktopUI) ready() bool {
	if problem := ui.notReady(); problem != "" {
		ui.notice("Not ready", problem)
		return false
	}
	return true
}

// notReady is why a message cannot be sent now ("" when it can).
func (ui *desktopUI) notReady() string {
	if ui.current != nil && ui.current.Away != nil {
		return projectsync.AwayText(ui.current.Away)
	}
	if ui.modelsLoading {
		return "The models are still loading."
	}
	if ui.cfg.Model == "" {
		return "Choose a connection and a model."
	}
	if ui.cfg.MachineID != "" { // the project is on the machine: it is checked there
		if ui.machineFor(ui.cfg.MachineID) == nil {
			return "This SSH machine is no longer in Settings → Remote."
		}
		if ui.cfg.Workspace == "" {
			return "Create a project on " + ui.targetLabel() + " first (Projects, +)."
		}
		return ""
	}
	root, err := agent.ResolveWorkspace(ui.cfg.Workspace)
	if err != nil {
		return err.Error()
	}
	ui.cfg.Workspace = root
	return ""
}

// start sends a message in the open chat (a new one if none is open) and
// runs the agent loop for it in the background.
func (ui *desktopUI) start(messageValue agent.Message) { ui.startWithID(messageValue, "") }

func (ui *desktopUI) startWithID(messageValue agent.Message, id string) {
	if !ui.ready() {
		if ui.current != nil { // keep it rather than lose it
			ui.current.queue = append([]agent.Message{messageValue}, ui.current.queue...)
			ui.renderQueue()
		}
		return
	}
	ui.startIn(ui.current, messageValue, id)
}

// wake tells a chat's agent that one of its background tasks ended: the
// message joins the running turn, or starts one, without opening the chat.
func (ui *desktopUI) wake(chat *conversation, message agent.Message) {
	if ui.chatByID(chat.ID) != chat || ui.ctx.Err() != nil {
		return // deleted meanwhile, or 1loop is closing
	}
	parent := ""
	if chat.Subchat != nil {
		parent = chat.Subchat.Parent
	}
	chat.ReportTo = agent.ReportTo(chat.ReportTo, message, parent) // they hear how the turn ends
	if chat.run != nil {
		chat.steer = append(chat.steer, message)
		ui.remote.metaChanged(chat)
		return
	}
	if ui.modelsLoading {
		chat.queue = append(chat.queue, message)
		return
	}
	ui.startIn(chat, message, "")
}

// chatTasks are the chat's background tasks, made on first use: their end
// wakes the agent, any change redraws the panel's task tab.
func (ui *desktopUI) chatTasks(chat *conversation) *agent.BackgroundTasks {
	if chat.tasks == nil {
		chat.tasks = &agent.BackgroundTasks{
			OnFinish: func(_ agent.BackgroundTaskInfo, message agent.Message) { fyne.Do(func() { ui.wake(chat, message) }) },
			OnChange: func() {
				fyne.Do(func() {
					// A new task shows in the panel's task tab, as the first planned tasks do.
					if count := len(chat.tasks.Snapshot()); count > chat.taskCount {
						chat.taskCount = count
						ui.panel.showTodo(chat)
					}
					ui.panel.todoChanged(chat)
					ui.panel.backgroundChanged(chat)
					// A task started or ended: the ring and the list's row follow.
					if view := ui.viewOf(chat); chat == view.current && chat.run == nil {
						view.syncRun()
					}
					ui.renderChats()
				})
			},
		}
	}
	return chat.tasks
}

// startIn runs the agent loop for a message in chat (a new chat when nil).
func (ui *desktopUI) startIn(chat *conversation, messageValue agent.Message, id string) {
	ui = ui.viewOf(chat)                  // the window showing it (windows.go); nil: a new chat in this one
	if chat != nil && chat.Away.Holds() { // it waits with the chat, for when it goes on here
		chat.queue = append(chat.queue, messageValue)
		ui.renderQueue()
		return
	}
	if chat == nil {
		title := []rune(strings.Join(strings.Fields(messageValue.Typed()), " "))
		if len(title) > 36 {
			title = title[:36]
		}
		if len(title) == 0 && len(messageValue.Files) > 0 {
			title = []rune(messageValue.Files[0].Name)
		}
		if len(title) == 0 {
			title = []rune("[image]")
		}
		ui.cfg.ClearSessions()
		ui.cfg.RanWith = nil // a new chat starts its own Claude Code session
		chat = ui.remote.takePanelHome(ui.cfg.Workspace)
		if chat == nil {
			chat = &conversation{}
		}
		chat.ID, chat.Title, chat.Config = core.Identifier()[:16], string(title), ui.cfg
		if ui.pendingGoal != nil { // started by /goal (goal.go): named after its objective
			chat.Goal, ui.pendingGoal = ui.pendingGoal, nil
			if goal := chat.Goal.Snapshot(); goal != nil {
				chat.Title = goalTitle(goal.Objective)
			}
		}
		if !ui.scratchChat(chat) {
			return
		}
		folder := ui.startFolder()
		ui.chatFolders.FileNew(remoteapi.ChatKey(chat.ID), folder.Project, folder.ID)
		ui.chats = append([]*conversation{chat}, ui.chats...)
		ui.current = chat
		ui.prompt.renameDraft(chat.ID)
		ui.nameNewChat(chat, messageValue)
		if chat.panel != nil {
			ui.showPanel(chat)
		} else if ui.panelFollows() {
			ui.panel.adopt(chat) // what was open on the start screen is now this chat's
		}
	}
	ui.panel.todoChanged(chat)
	ui.touchChatOrder(chat) // the sidebar lists it first (sidebar_order.go)
	chat.History = append(chat.History, messageValue)
	if chat == ui.current {
		ui.showTranscript(true)
		ui.followTail = true // Sending a message explicitly returns to the live answer.
	}
	chat.hops = agent.TurnHops(chat.hops, false, messageValue)
	// The user's words, another chat's under its name, or a note for
	// 1loop's own (a task's end, a report).
	ui.addItem(chat, agent.MessageItem(id, messageValue))
	ui.updateHeader()
	// No deadline: a long task (long shell runs, many tool rounds) must not
	// die on a timer. Only the Stop button or a dead network ends it.
	ctx, cancel := context.WithCancel(ui.ctx)
	cfg := ui.runConfig(chat)
	history := append([]agent.Message(nil), chat.History...)
	// A handoff to apply first: the one chosen, or the recommended one for a
	// turn that did not come from the prompt (a queued message, a wake-up).
	handoff := chat.handoff
	chat.handoff = nil
	if handoff == nil && agent.HandoffNeeded(cfg, history[:len(history)-1]) {
		previous := ui.previousConfig(chat)
		plan := agent.PlanHandoff(previous, cfg, history[:len(history)-1], chat.Items, ui.previousName(chat), ui.modelName(cfg))
		handoff = &pendingHandoff{choice: plan.Recommended, plan: plan, previous: previous}
	}
	turn := ui.newTurn(chat, cfg)
	turn.show(agent.Activity{State: "wait"})
	pause := agent.NewPauseSignal()
	cfg.Pause = pause
	run := &chatRun{cancel: cancel, turn: turn, pause: pause}
	ui.runStarted(chat, run)
	pump := &eventPump{handle: turn.handle}
	inboxValue := agent.Inbox{
		Steer: func() (out []agent.Message) {
			ui.onUI(ctx, func() { out = ui.takeSteer(chat) })
			return out
		},
		Next: func() (m agent.Message, ok bool) {
			ui.onUI(ctx, func() { m, ok = ui.takeNext(chat) })
			return m, ok
		},
	}
	go func() {
		defer cancel()
		var err error
		if handoff != nil {
			prompt := history[len(history)-1]
			var result agent.HandoffResult
			result, err = ui.backend.ApplyHandoff(ctx, handoff.previous, cfg, history[:len(history)-1], handoff.choice, handoff.plan, pump.emit)
			if err == nil {
				history = append(result.History, prompt)
				cfg.HandoffSummary = result.Summary
				cfg.HandoffApplied = true
				kept := append([]agent.Message(nil), history...)
				ui.onUI(ctx, func() { chat.History = kept })
				pump.emit("context_note", result.Note)
			}
		}
		if err == nil {
			identity := agent.IdentityOf(cfg)
			ui.onUI(ctx, func() {
				chat.Config.RanWith = &identity
				if view := ui.viewOf(chat); chat == view.current { // the model picker starts from ui.cfg: a later switch back is a handoff too
					view.cfg.RanWith = &identity
				}
			})
			err = ui.backend.Run(ctx, cfg, history, inboxValue, pump.emit)
		}
		canceled := ctx.Err() == context.Canceled
		fyne.Do(func() {
			pump.flush() // whatever the stream sent last comes first
			if ui.ctx.Err() != nil {
				return
			}
			turn.finish()
			defer ui.finishMove(chat, cfg.Move) // after runEnded: its note starts the next turn
			ended := "done"
			if errors.Is(err, agent.ErrPaused) || run.cut && err != nil {
				run.paused = true
			} else if err != nil {
				ended = "stopped"
				text := err.Error()
				if canceled {
					text = agent.StoppedText
				} else {
					ui.runFailed(chat)
				}
				ui.addItem(chat, agent.ChatItem{Kind: "error", Text: text})
			}
			ui.runEnded(chat, ended)
		})
	}()
}

// runConfig is the chat's configuration with this session's secrets and
// preferences, for one run.
func (ui *desktopUI) runConfig(chat *conversation) agent.Config {
	ui = ui.viewOf(chat) // the window showing it (windows.go)
	chat.identifyMessages()
	if chat.Todo == nil {
		chat.Todo = &agent.TodoState{}
	}
	// A Claude Code chat imported before 1loop had a Claude Code connection
	// goes on with the first one it runs with: its session is the same.
	if ran := chat.Config.RanWith; ran != nil && ran.Provider == "claudecode" && ran.ConnectionID == "" && chat.Config.Provider == "claudecode" {
		identity := agent.IdentityOf(chat.Config)
		chat.Config.RanWith = &identity
	}
	cfg := ui.resolveModel(chat.Config)
	for _, conn := range ui.connectionsList {
		if conn.ID == cfg.ConnectionID {
			cfg.CompactAt = conn.ModelOptions[cfg.Model].CompactAt
			cfg.ConnectionName = conn.Name
			break
		}
	}
	cfg.Todo = chat.Todo
	if chat.Goal == nil {
		chat.Goal = &agent.GoalState{}
	}
	cfg.Goal = chat.Goal
	cfg.Tasks = ui.chatTasks(chat)
	cfg.Browser = ui.browserTools(chat)
	cfg.Terminal = ui.terminalTools(chat)
	cfg.Computer = ui.computerTools(chat)
	if cfg.MachineID != "" {
		if machine := ui.machineFor(cfg.MachineID); machine != nil { // nil: the run says the machine is gone
			cfg.Machine = machine
		}
	}
	cfg.Env = ui.runEnv(cfg)
	if chat.Cache == nil {
		chat.Cache = &agent.ContextCache{}
	}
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
	cfg.ContextKey = chat.ID + ":" + chat.Version
	cfg.Usage = &agent.UsageTag{Ledger: ui.usage, Chat: chat.ID}
	if chat.Subchat != nil {
		cfg.Usage.Parent = chat.Subchat.Parent
	}
	cfg.Recall = func(ctx context.Context) ([]agent.ChatItem, error) {
		var items []agent.ChatItem
		ui.onUI(ctx, func() { items = append([]agent.ChatItem{}, chat.Items...) })
		return items, ctx.Err()
	}
	cfg.APIKey = ui.keys[cfg.ConnectionID]
	cfg.UserInstructions = ui.userInstructions
	cfg.WrapUpOff = ui.wrapUpOff
	if !ui.memoryOff { // the memory tool changes the preferences
		cfg.Preferences = func(ctx context.Context, update func(string) (string, error)) (err error) {
			ui.onUI(ctx, func() {
				var next string
				if next, err = update(ui.userInstructions); err != nil || next == ui.userInstructions {
					return
				}
				ui.userInstructions = next
				ui.save()
				ui.remote.settingsChanged()
				if ui.preferencesEntry != nil { // an open page would save its old text over it
					ui.preferencesEntry.SetText(next)
				}
			})
			if err == nil {
				err = ctx.Err()
			}
			return err
		}
	}
	cfg.Settings = ui.settingsAccess()
	cfg.Subchats = ui.subchatAccess(chat)
	cfg.Chats = ui.chatAccess(chat)
	cfg.ApprovalMode = agent.ApprovalFor(ui.approvalMode, cfg)
	ui.scratchMove(&cfg)
	cfg.ClassicCompaction = ui.classicCompaction
	cfg.AutoResume = ui.autoResume
	cfg.ResumeModel = func(ctx context.Context, step agent.ResumeStep) (next agent.Config, err error) {
		ui.onUI(ctx, func() {
			err = fmt.Errorf("the selected model is no longer available")
			for _, choice := range ui.choices {
				if choice.Connection.ID == step.ConnectionID && choice.ID == step.Model && choice.Connection.Enabled {
					next = agent.ResumeConfig(ui.runConfig(chat), choice, ui.keys[choice.Connection.ID], step.Effort)
					err = nil
					return
				}
			}
		})
		if ctx.Err() != nil {
			return next, ctx.Err()
		}
		return next, err
	}
	cfg.ResumeSwitched = func(ctx context.Context, next agent.Config) error {
		ui.onUI(ctx, func() {
			identity := agent.IdentityOf(next)
			chat.Config = agent.ResumeStoredConfig(next)
			chat.Config.RanWith = &identity
			if chat == ui.current {
				ui.cfg = chat.Config
				ui.showChatModel()
			}
			ui.save()
			ui.remote.metaChanged(chat)
		})
		return ctx.Err()
	}
	return cfg
}

// onUI runs f on the UI thread and waits, unless the run is over.
func (ui *desktopUI) onUI(ctx context.Context, f func()) {
	if ctx.Err() == nil { // closing: never block the loop on the window
		fyne.DoAndWait(f)
	}
}

// compactChat runs the manual /compact command, optionally steered by a
// focus ("/compact keep the API design").
func (ui *desktopUI) compactChat(focus string) {
	chat := ui.current
	if chat == nil || len(chat.History) == 0 {
		ui.notice("Compact", "Nothing to compact yet.")
		return
	}
	if !ui.ready() {
		return
	}
	ctx, cancel := context.WithCancel(ui.ctx)
	cfg := ui.runConfig(chat)
	history := append([]agent.Message(nil), chat.History...)
	turn := ui.newTurn(chat, cfg)
	turn.show(agent.Activity{State: "compact"})
	run := &chatRun{cancel: cancel, turn: turn}
	ui.runStarted(chat, run)
	pump := &eventPump{handle: turn.handle}
	go func() {
		defer cancel()
		kept, err := ui.backend.CompactNow(ctx, cfg, history, focus, pump.emit)
		fyne.Do(func() {
			pump.flush()
			if ui.ctx.Err() != nil {
				return
			}
			ended := "done"
			if err != nil && run.cut { // it leaves for another device: nothing is lost
				run.stopped = false
			} else if err != nil {
				ended = "stopped"
				if ctx.Err() != context.Canceled {
					ui.runFailed(chat)
				}
				ui.addItem(chat, agent.ChatItem{Kind: "error", Text: err.Error()})
			} else {
				chat.History = kept
				text := "Context compacted: the earlier rounds were condensed"
				if records := chat.Compaction.List(); len(records) > 0 {
					text = "Context compacted · asked by you · " + records[len(records)-1].Label() + ". Earlier details remain available through recall."
				}
				ui.addItem(chat, agent.ChatItem{Kind: "note", Text: text})
			}
			ui.runEnded(chat, ended)
		})
	}()
}

// showApproval asks before a command or an edit, whichever chat it comes
// from: the run waits for the answer. An edit of the chat on screen is
// reviewed in the side panel (review.go); elsewhere a dialog asks, and
// offers that review.
func (ui *desktopUI) showApproval(chat *conversation, p map[string]any) *sheet {
	app := ui
	ui = ui.viewOf(chat).sheetView(chat) // the window showing it, else the one in use (windows.go)
	id, _ := p["id"].(string)
	title, _ := p["title"].(string)
	preview, _ := p["preview"].(string)
	review, _ := p["review"].(bool)
	resolved := false
	var dialog *sheet
	forget := func() {
		if chat.run != nil && chat.run.approvalID == id {
			chat.run.approval, chat.run.closeReview = nil, nil
			chat.run.approvalID, chat.run.answer, chat.run.approvalReview = "", nil, false
			ui.remote.metaChanged(chat)
			ui.syncTray()
		}
	}
	closeReview := func() {}
	resolve := func(answer agent.ApprovalAnswer) {
		if resolved {
			return
		}
		resolved = true
		ui.approve(chat, id, answer)
		forget()
		if dialog != nil {
			dialog.Hide()
		}
		closeReview()
	}
	ui.notifyUser(chat, "Waiting for your approval: "+title)
	if chat.run != nil {
		chat.run.approvalID, chat.run.approvalTitle, chat.run.approvalPreview, chat.run.approvalReview = id, title, preview, review
		chat.run.answer = resolve
	}
	openTab := func(view *desktopUI, files []agent.ReviewFile) {
		closeReview = view.panel.openReview(chat, title, files, resolve)
		if chat.run != nil && chat.run.approvalID == id {
			chat.run.closeReview = func() { resolved = true; closeReview() }
		}
	}
	waiting := func() {
		if chat.run != nil {
			chat.run.approval = dialog
			ui.remote.metaChanged(chat)
			if ui.remote != nil {
				ui.remote.broadcast("approval", ipc.PendingApproval{
					ID:        id,
					Chat:      chat.ID,
					ChatTitle: chat.Title,
					Title:     title,
					Preview:   preview,
					Review:    review,
				})
			}
			ui.syncTray()
		}
	}
	if review && chat.server == nil && ui.panel != nil && ui.panel.owner == chat && chat == ui.current {
		if files := ui.backend.Review(id); len(files) > 0 {
			openTab(ui, files)
			waiting()
			return nil
		}
	}
	shown := title
	if chat != ui.current {
		shown += " · " + chat.Title
	}
	actions := []*tapRow{newRow("Deny", nil, styleOutline, func() { resolve(agent.ApprovalAnswer{}) })}
	if review {
		actions = append(actions, newRow("Review…", nil, styleOutline, func() {
			if chat.server == nil { // in its chat's panel
				files := ui.backend.Review(id)
				if len(files) == 0 || resolved {
					return
				}
				dialog.Hide()
				dialog = nil
				if chat.run != nil {
					chat.run.approval = nil
				}
				app.openChat(chat)
				openTab(app.viewOf(chat), files)
				return
			}
			go func() {
				files, err := ui.reviewFiles(ui.ctx, chat, id)
				fyne.Do(func() {
					if resolved {
						return
					}
					if err != nil || len(files) == 0 {
						ui.notice("Review", "This edit cannot be reviewed any more: it may have been answered elsewhere.")
						return
					}
					view := newReviewView(ui, ui.window, title, files, resolve)
					size := ui.window.Canvas().Size()
					body := container.NewGridWrap(fyne.NewSize(fyne.Min(940, size.Width-90), fyne.Max(280, size.Height-190)), view.view)
					old := dialog
					dialog = newSheet(ui.window.Canvas(), body, fyne.Min(980, size.Width-50))
					dialog.onDismiss = func() { resolve(agent.ApprovalAnswer{}) }
					old.onDismiss = nil
					old.Hide()
					dialog.Show()
					if chat.server != nil {
						chat.server.approvalSheet = dialog
					}
					view.focus()
				})
			}()
		}))
	}
	actions = append(actions, newRow("Allow", nil, stylePrimary, func() { resolve(agent.ApprovalAnswer{Allow: true}) }))
	intro := textLine("1loop needs your approval to perform this action.", 14, colMuted)
	body := container.NewBorder(padded(0, 10, 0, 0, intro), nil, nil, nil, codeBlock(preview, 360))
	dialog = ui.modal(shown, body, 680, func() { resolve(agent.ApprovalAnswer{}) }, actions...)
	waiting()
	return dialog
}

// approve answers an approval: this computer's agent, or the server's.
func (ui *desktopUI) approve(chat *conversation, id string, answer agent.ApprovalAnswer) {
	if chat.server != nil {
		chat.server.approve(id, answer)
		return
	}
	ui.backend.AnswerApproval(id, answer)
}

func (ui *desktopUI) refreshModels() {
	ui.modelLoad++
	generation := ui.modelLoad
	previous := ui.cfg
	ui.modelsLoading = true
	connections := append([]agent.Connection(nil), ui.connectionsList...)
	keys := make(map[string]string, len(ui.keys))
	for id, key := range ui.keys {
		keys[id] = key
	}
	keyProblems := map[string]string{}
	for _, conn := range connections {
		if problem := ui.keyProblem(conn); problem != "" {
			keyProblems[conn.ID] = problem
		}
	}
	ui.model.Disable()
	ui.model.placeholder = "Loading models…"
	ui.model.ClearSelected()
	ui.model.row.SetTrailing("")
	ui.send.Disable()
	go func() {
		type result struct {
			choices []agent.ModelChoice
			err     error
		}
		results := make([]result, len(connections))
		var wg sync.WaitGroup
		for i, conn := range connections {
			if !conn.Enabled || keyProblems[conn.ID] != "" { // no request bound to fail with a 401
				continue
			}
			wg.Add(1)
			go func(i int, connectionValue agent.Connection) {
				defer wg.Done()
				results[i].choices, results[i].err = ui.backend.ConnectionModels(ui.ctx, connectionValue, keys[connectionValue.ID])
				var timeout net.Error
				if connectionValue.Provider == "openai" && errors.As(results[i].err, &timeout) && timeout.Timeout() && ui.ctx.Err() == nil {
					results[i].choices, results[i].err = ui.backend.ConnectionModels(ui.ctx, connectionValue, keys[connectionValue.ID])
				}
				ui.prices.Learn(agent.ListedPrices(results[i].choices)) // what the catalog says its models cost
			}(i, conn)
		}
		wg.Wait()
		fyne.Do(func() {
			if ui.ctx.Err() != nil || generation != ui.modelLoad {
				return
			}
			defer func() { // the other windows' pickers list the same models (windows.go)
				for _, view := range ui.allPanes() {
					if view != ui {
						view.adoptModels(ui)
					}
				}
			}()
			ui.modelsLoading = false
			defer ui.resumeTransfers()
			ui.choices = map[string]agent.ModelChoice{}
			ui.model.Details = map[string]string{}
			ui.modelUnavailable = map[string]string{}
			var options []string
			selected := ""
			for i, result := range results {
				if problem := keyProblems[connections[i].ID]; problem != "" && connections[i].Enabled {
					ui.modelUnavailable[connections[i].ID] = problem
					continue
				}
				if result.err != nil {
					problem := "Models unavailable"
					if agent.CLIHarness(connections[i].Provider) {
						problem = agent.FirstLine(result.err.Error())
					} else if connections[i].Provider == "vllm" {
						problem = "Unavailable"
					} else {
						var timeout net.Error
						if errors.As(result.err, &timeout) && timeout.Timeout() {
							problem = "Network timeout"
						}
					}
					ui.modelUnavailable[connections[i].ID] = problem
					continue
				}
				agent.SortModels(result.choices)
				for _, choice := range result.choices {
					if !choice.Connection.Includes(choice.ID) {
						continue
					}
					name := choice.Name
					if runes := []rune(name); len(runes) > 38 {
						name = string(runes[:38]) + "…"
					}
					label := name + " · " + choice.Connection.Name
					if _, exists := ui.choices[label]; exists {
						label += fmt.Sprintf(" · %d", len(options)+1)
					}
					options = append(options, label)
					ui.choices[label] = choice
					ui.model.Details[label] = choice.Connection.Name + " · " + choice.ID
					if choice.Connection.Provider == "claudecode" {
						ui.model.Details[label] = "Runs in Claude Code's own harness · " + choice.ID
						if choice.Account != "" {
							ui.model.Details[label] = "Claude Code · " + choice.Account + " · " + choice.ID
						}
					}
					if choice.Connection.Provider == "antigravity" {
						ui.model.Details[label] = "Runs in Antigravity's own harness · " + choice.ID
					}
					if choice.Connection.ID == previous.ConnectionID && choice.ID == previous.Model {
						selected = label
					}
				}
			}
			ui.model.Options = options
			ui.remote.settingsChanged()
			ui.model.Enable()
			if len(options) == 0 {
				ui.cfg.Model = ""
				ui.model.placeholder = "No model available"
				if conn, ok := ui.keyNeededConnection(); ok {
					ui.model.placeholder = conn.Name + " needs its API key again"
				}
				ui.model.refresh()
				return
			}
			if selected == "" {
				if ui.current != nil && previous.Model != "" {
					// Keep the open chat's saved model instead of overwriting it
					// with options[0] when its provider catalog missed or failed.
					ui.displayMissingChatModel(previous.Model)
					ui.send.Enable()
					ui.refreshContextUsage()
					return
				}
				selected = options[0]
			}
			ui.model.SetSelected(selected)
			ui.send.Enable()
			ui.refreshContextUsage()
		})
	}()
}

type savedState struct {
	ClaudeOffered    bool                     `json:"claudeOffered,omitempty"`
	RemoteEnabled    *bool                    `json:"remoteEnabled,omitempty"`
	Devices          []remoteapi.PairedDevice `json:"devices,omitempty"`
	Config           agent.Config             `json:"config"`
	Chats            []*conversation          `json:"chats"`
	Projects         []string                 `json:"projects"`
	Connections      []agent.Connection       `json:"connections"`
	UserInstructions string                   `json:"userInstructions"`
	ApprovalMode     string                   `json:"approvalMode"`
	PanelWidth       float32                  `json:"panelWidth,omitempty"`
	SidebarWidth     float32                  `json:"sidebarWidth,omitempty"`
	// Saved as its opposite so that a state file without it means dynamic.
	ClassicCompaction bool                  `json:"classicCompaction,omitempty"`
	MemoryOff         bool                  `json:"memoryOff,omitempty"`
	WrapUpOff         bool                  `json:"wrapUpOff,omitempty"`
	AutoResume        *agent.AutoResume     `json:"autoResume,omitempty"`
	NamingModel       *agent.NamingModel    `json:"namingModel,omitempty"`
	SSHMachines       []sshmachine.Settings `json:"sshMachines,omitempty"`
	MachineProjects   map[string][]string   `json:"machineProjects,omitempty"`
	LocalWorkspace    string                `json:"localWorkspace,omitempty"` // while an SSH machine is the target
	Worktrees         map[string]string     `json:"worktrees,omitempty"`      // folder → project
	WorktreeSort      string                `json:"worktreeSort,omitempty"`
	FoldedProjects    []string              `json:"foldedProjects,omitempty"` // sidebar groups folded
	CloseQuits        bool                  `json:"closeQuits,omitempty"`
	CrashReportsOff   bool                  `json:"crashReportsOff,omitempty"`
	NotificationsOff  bool                  `json:"notificationsOff,omitempty"`
	LoopyAt           string                `json:"loopyAt,omitempty"`
	LoopyShown        bool                  `json:"loopyShown,omitempty"`
	AnimationsOff     bool                  `json:"animationsOff,omitempty"`
	TrayNoticeShown   bool                  `json:"trayNoticeShown,omitempty"`
	DiscordPresence   bool                  `json:"discordPresence,omitempty"`
	DiscordDetails    bool                  `json:"discordDetails,omitempty"`
	Shortcuts         map[string]string     `json:"shortcuts,omitempty"` // the keys chosen in Settings
	Theme             string                `json:"theme,omitempty"`     // dark when unset
	Accent            string                `json:"accent,omitempty"`    // a preset or #rrggbb; amber when unset
	// Each paired server's projects, as it last listed them (#359, #383).
	ServerProjects map[string][]string `json:"serverProjects,omitempty"`
	// Projects' environment variables (#408), by target and folder
	// (projectEnvKey); a server's projects keep theirs on the server.
	ProjectEnv map[string]map[string]string `json:"projectEnv,omitempty"`
	// The windows open beside the main one, to open again (windows.go).
	Windows []savedWindow `json:"windows,omitempty"`
	// The main window's split views, when it is split (panes.go).
	Split *savedSplit `json:"split,omitempty"`
	// Projects with a theme of their own (#464).
	ProjectThemes map[string]string `json:"projectThemes,omitempty"`
	// The Shader background setting; 30 fps when unset.
	ShaderFPS string `json:"shaderFPS,omitempty"`
	// The sidebar's order: when each project and chat was last used or moved, and the pinned ones (sidebar_order.go).
	SidebarRank map[string]int64 `json:"sidebarRank,omitempty"`
	Pinned      []string         `json:"pinned,omitempty"`
	// The connections that had an API key, kept in the secret store
	// (connection_keys.go): never the keys themselves.
	KeyedConnections []string `json:"keyedConnections,omitempty"`
	// Projects' default models for their new chats (#771), by target and
	// folder (projectEnvKey); a server's projects keep theirs on the server.
	ProjectModels map[string]remoteapi.ProjectModel `json:"projectModels,omitempty"`
	// The projects whose copy on another device is not said any more
	// (transfer_view.go).
	CopiesMuted map[string]bool `json:"copiesMuted,omitempty"`
	// The chat folders of this computer's and the SSH machines' projects
	// (sidebar_folders.go); a server keeps its own.
	ChatFolders remoteapi.ChatFolders `json:"chatFolders,omitzero"`
}

// save writes the state shortly after the last change, so bursts of
// changes (a streamed turn, a slider drag) cost one write.
func (ui *desktopUI) save() {
	if ui.saveTimer != nil {
		ui.saveTimer.Stop()
	}
	ui.saveTimer = time.AfterFunc(400*time.Millisecond, func() { fyne.Do(ui.saveNow) })
}

func (ui *desktopUI) saveNow() { ui.persist(false) }

// writeChats writes the state: head before the chats, the chats as a JSON
// list, message by message (agent.WriteChatJSON), and the rest of the head.
// written counts the bytes. It is what json.Marshal makes of the whole,
// which a chat of 200 MB took a gigabyte to encode, at every save.
func writeChats(w io.Writer, written *int64, before []byte, chats []*conversation, after []byte, blobs *core.BlobPass) error {
	writer := core.NewJSONWriter(w)
	writer.SetBlobs(blobs)
	writer.Raw(before)
	writer.Raw([]byte(`"chats":[`))
	for i, chat := range chats {
		if i > 0 {
			writer.Raw([]byte{','})
		}
		copied := *chat
		copied.Versions = agent.CompactVersions(chat.Versions, chat.History, chat.Items)
		agent.WriteChatJSON(writer, &copied, &copied.History, &copied.Items, &copied.Versions)
	}
	writer.Raw([]byte{']'})
	writer.Raw(after)
	*written += writer.Written
	return writer.Err()
}

// persist writes the state file. The conversations are nearly all of it
// (megabytes once they hold tool outputs and images), so they are encoded
// and written beside the interface, from copies taken here: a save used to
// freeze the window for as long as it took. wait is for closing, when the
// file must be on disk before the process ends.
func (ui *desktopUI) persist(wait bool) {
	ui = ui.mainView()
	write := ui.stateWrite()
	if write == nil {
		return
	}
	report := func(err error) {
		if err != nil && err.Error() != ui.saveError && ui.ctx.Err() == nil {
			ui.notice("Unable to save", err.Error()) // once per distinct problem
		}
		ui.saveError = ""
		if err != nil {
			ui.saveError = err.Error()
		}
	}
	if wait {
		report(write())
		return
	}
	go func() {
		err := write()
		fyne.Do(func() { report(err) })
	}()
}

// stateWrite takes the state as it is now and gives what writes it, for any
// goroutine; nil when nothing is saved.
func (ui *desktopUI) stateWrite() func() error {
	ui = ui.mainView() // its settings are the ones kept; the other windows are listed
	started := time.Now()
	if ui.saveTimer != nil {
		ui.saveTimer.Stop()
		ui.saveTimer = nil
	}
	if ui.statePath == "" { // the browser client: its chats are the server's (web_js.go)
		return nil
	}
	if ui.stateBlocked {
		return nil
	}
	remote := ui.remoteEnabled
	// Everything but the chats is small, and holds maps the settings edit:
	// it is encoded here, on the interface's thread.
	cfg := ui.cfg
	if ui.server != nil { // a server's chat is on screen: this computer's settings are put aside
		cfg = ui.localCfg
	}
	head, err := json.Marshal(savedState{
		ui.claudeOffered,
		&remote,
		ui.devices,
		cfg,
		nil,
		ui.projects,
		ui.connectionsList,
		ui.userInstructions,
		ui.approvalMode,
		ui.panelWidth,
		ui.sidebarWidth,
		ui.classicCompaction,
		ui.memoryOff,
		ui.wrapUpOff,
		ui.autoResume,
		ui.namingModel,
		ui.sshMachines,
		ui.machineProjects,
		ui.localWorkspace,
		ui.worktrees,
		ui.worktreeSort,
		slices.Sorted(maps.Keys(ui.foldedProjects)),
		ui.closeQuits,
		ui.crashReportsOff,
		ui.notificationsOff,
		ui.loopyAt,
		ui.loopyShown,
		animationsOff,
		ui.trayNoticeShown,
		ui.discordPresence,
		ui.discordDetails,
		ui.shortcutKeys,
		ui.theme.theme,
		ui.theme.accent,
		ui.serverProjects,
		ui.projectEnv,
		ui.savedWindows(),
		ui.savedLayout(),
		ui.projectThemes,
		shaderFPSSaved(),
		ui.sideRank,
		ui.pinned,
		ui.keyedList(),
		ui.projectModels,
		ui.copiesMuted,
		ui.chatFolders,
	})
	for _, view := range ui.allPanes() {
		if view.panel != nil {
			view.panel.stash() // the open chat's panel, as it is now
		}
	}
	chats := make([]*conversation, len(ui.chats))
	for i, chat := range ui.chats { // messages are never edited in place: copying the lists is enough
		chats[i] = &conversation{ID: chat.ID, Title: chat.Title, Config: chat.Config, Panel: chat.Panel,
			History: append([]agent.Message{}, chat.History...), Items: append([]agent.ChatItem{}, chat.Items...), Todo: chat.Todo.Copy(), Goal: chat.Goal.Copy(), Cache: chat.Cache.Copy(), Compaction: chat.Compaction.Copy(),
			Version: chat.Version, Versions: copyVersions(chat.Versions), ContextUsage: chat.ContextUsage,
			Away: chat.Away.Copy(), Twin: chat.Twin.Copy(), Subchat: chat.Subchat.Copy(), ReportTo: append([]string(nil), chat.ReportTo...)} // its parent: forgetting it detached every subchat on restart (#356)
	}
	ui.saveCount++
	count, path := ui.saveCount, ui.statePath
	snapshot := time.Since(started) // what the interface's thread spent on this save
	return func() error {
		ui.saveLock.Lock()
		defer ui.saveLock.Unlock()
		if count < ui.saveDone {
			return ui.saveFailed // a newer state is already on disk
		}
		ui.saveDone = count
		// The chats go into the place the head keeps for them, encoded and
		// written message by message: the whole list encoded at once, or one
		// long chat, was a buffer the size of the file (200 MB with many
		// pictures), grown by doubling, at every save (#476).
		var written int64
		before, after, found := bytes.Cut(head, []byte(`"chats":null`))
		if err == nil && !found {
			err = errors.New("the state has no place for the chats")
		}
		if err == nil {
			blobs := core.NewBlobStore(filepath.Join(filepath.Dir(path), "blobs")).BeginPass()
			err = core.WriteFileStreamed(path, 0600, true, func(w io.Writer) error {
				return writeChats(w, &written, before, chats, after, blobs)
			})
			if err == nil {
				blobs.Prune()
			}
		}
		platform.Devf("app", "state saved: %d chats, %d KiB, %s in all, %s of it on the interface's thread (error: %v)",
			len(chats), written>>10, time.Since(started).Round(time.Millisecond), snapshot.Round(10*time.Microsecond), err)
		ui.saveFailed = err
		return err
	}
}

func (ui *desktopUI) load() {
	state, err := readSavedState(ui.statePath)
	ui.loadFrom(state, err)
}

// readSavedState reads and decodes the saved state, the long part of loading
// it (a large state takes a few hundred milliseconds): it touches nothing
// else, so it can run while the window is being created.
func readSavedState(path string) (state savedState, err error) {
	if state, err = streamSavedState(path); err == nil || os.IsNotExist(err) {
		return state, err
	}
	// What is wrong with it is encoding/json's to say, from the whole file.
	data, err := os.ReadFile(path)
	state = savedState{}
	if err == nil {
		err = json.Unmarshal(data, &state)
		if err == nil {
			blobs := core.NewBlobStore(filepath.Join(filepath.Dir(path), "blobs"))
			for _, chat := range state.Chats {
				if chat != nil {
					agent.HydrateChatBlobs(blobs, chat.History, chat.Items, chat.Versions)
				}
			}
		}
	}
	return state, err
}

// streamSavedState reads the state message by message: read whole and then
// decoded, it was twice in memory, and stayed there for minutes. A picture
// or a text found several times is kept once.
func streamSavedState(path string) (state savedState, err error) {
	file, err := os.Open(path)
	if err != nil {
		return state, err
	}
	defer file.Close()
	reader := core.NewJSONReader(file)
	reader.SetBlobs(core.NewBlobStore(filepath.Join(filepath.Dir(path), "blobs")))
	rest, err := reader.Object(map[string]func() error{"chats": func() (err error) {
		state.Chats, err = core.ReadJSONList(reader, func(read **conversation) error {
			chat := &conversation{}
			null, err := agent.ReadChatJSON(reader, chat, &chat.History, &chat.Items, &chat.Versions)
			if !null {
				*read = chat
			}
			return err
		})
		return err
	}})
	if err == nil && rest != nil {
		err = json.Unmarshal(rest, &state)
	}
	if err == nil {
		err = reader.End()
	}
	return state, err
}

// loadFrom sets 1loop up from the saved state readSavedState read.
func (ui *desktopUI) loadFrom(state savedState, err error) {
	ui.remoteEnabled = true // the remote is on until the user turns it off
	defer ui.remoteDefaults()
	if os.IsNotExist(err) {
		return // a first launch, or the user removed it to start afresh
	}
	if err != nil {
		aside := ui.setStateAside(err)
		if ui.stateBlocked {
			return
		}
		// The save before the last one, kept beside it (core.WriteFileSafely),
		// written back at once: until the next save, nothing else holds it.
		backup, readErr := os.ReadFile(ui.statePath + ".bak")
		state = savedState{}
		if readErr != nil || json.Unmarshal(backup, &state) != nil || core.WriteFileSafely(ui.statePath, 0600, false, backup) != nil {
			state = savedState{}
			ui.stateProblem = fmt.Sprintf("1loop could not read its saved chats and settings (%v). The file was kept as %s and 1loop starts empty.", err, aside)
			return
		}
		ui.stateProblem = fmt.Sprintf("1loop could not read its saved chats and settings (%v). The file was kept as %s, and the save before it was restored: the latest changes may be missing.", err, aside)
	}
	if state.RemoteEnabled != nil {
		ui.remoteEnabled = *state.RemoteEnabled
	}
	ui.setDevices(state.Devices)
	ui.panelWidth = state.PanelWidth
	ui.sidebarWidth = state.SidebarWidth
	ui.claudeOffered = state.ClaudeOffered
	if state.Config.Provider == "codex" {
		state.Config.Provider = "openai"
		state.Config.Model = ""
		state.Config.BaseURL = ""
	}
	switch state.Config.Provider {
	case "vllm", "openrouter", "openai", "compatible", "claudecode", "antigravity":
		state.Config.APIKey = ""
		ui.cfg = state.Config
	default:
		// A provider this version does not know (a newer version saved it):
		// the default settings, but the chats and connections all stay.
	}
	ui.projects = state.Projects
	ui.sshMachines, ui.machineProjects, ui.localWorkspace = state.SSHMachines, state.MachineProjects, state.LocalWorkspace
	ui.worktrees, ui.worktreeSort = state.Worktrees, state.WorktreeSort
	ui.serverProjects = state.ServerProjects
	ui.projectEnv = state.ProjectEnv
	ui.projectModels = state.ProjectModels
	ui.theme = themeChoice{theme: state.Theme, accent: state.Accent}
	ui.projectThemes = state.ProjectThemes
	ui.sideRank, ui.pinned = state.SidebarRank, state.Pinned
	ui.copiesMuted = state.CopiesMuted
	ui.chatFolders = state.ChatFolders
	if state.ShaderFPS != "" {
		shaderFPS = state.ShaderFPS
	}
	for _, project := range state.FoldedProjects {
		ui.foldedProjects[project] = true
	}
	for key, value := range state.Shortcuts {
		if setting, ok := registry.Lookup(key); ok && setting.Kind == registry.Shortcut {
			if value, err := registry.ShortcutValue(value); err == nil {
				ui.shortcutKeys[key] = value
			}
		}
	}
	if _, ok := ui.machineSettings(ui.cfg.MachineID); ui.cfg.MachineID != "" && !ok { // the machine was removed
		ui.cfg.MachineID, ui.cfg.Workspace = "", ui.lastLocalWorkspace()
	}
	ui.connectionsList = state.Connections
	for _, id := range state.KeyedConnections {
		ui.keyed[id] = true
	}
	ui.userInstructions = state.UserInstructions
	ui.approvalMode = state.ApprovalMode
	ui.classicCompaction = state.ClassicCompaction
	ui.memoryOff = state.MemoryOff
	ui.wrapUpOff = state.WrapUpOff
	ui.closeQuits, ui.trayNoticeShown = state.CloseQuits, state.TrayNoticeShown
	ui.crashReportsOff = state.CrashReportsOff
	ui.notificationsOff = state.NotificationsOff
	ui.loopyAt, ui.loopyShown = state.LoopyAt, state.LoopyShown
	animationsOff = state.AnimationsOff
	ui.autoResume = state.AutoResume
	ui.namingModel = state.NamingModel
	ui.discordPresence, ui.discordDetails = state.DiscordPresence, state.DiscordDetails
	ui.syncPresence()
	for _, chat := range state.Chats {
		if chat == nil {
			continue
		}
		if chat.Config.Provider == "codex" {
			chat.Config.Provider = "openai"
		}
		chat.Config.APIKey = ""
		chat.Items = upgradeItems(chat.Items)
		chat.Versions = agent.ExpandVersions(chat.Versions, chat.History, chat.Items)
		chat.todoCount = len(chat.Todo.Snapshot())
		if chat.Away != nil { // the end of its transfer says what becomes of it
			chat.Away.Cut = chat.Away.Cut || chat.Away.Working && chat.Away.State == projectsync.Leaving
		} else if len(chat.ReportTo) > 0 { // its turn was to report when 1loop closed: cut off (#584)
			item := agent.CutOffTurn(chat.Config, "1loop closed", false, false).Item
			item.ID = core.Identifier()[:16]
			chat.Items = append(chat.Items, item)
			chat.Subchat.Restored(true)
		}
		chat.ReportTo = nil
		ui.chats = append(ui.chats, chat)
		if chat.Config.MachineID != "" {
			ui.ensureMachineProject(chat.Config.MachineID, chat.Config.Workspace)
		} else if !chat.Config.InScratch() {
			ui.ensureProject(chat.Config.Workspace)
		}
	}
}

// setStateAside keeps a state file that could not be read under another
// name, so the first save does not replace every chat with an empty list,
// and returns that name. If it cannot be moved, nothing is saved this
// session.
func (ui *desktopUI) setStateAside(cause error) string {
	aside := ui.statePath + ".unreadable-" + time.Now().Format("20060102-150405")
	if err := os.Rename(ui.statePath, aside); err != nil {
		ui.stateBlocked = true
		ui.stateProblem = fmt.Sprintf("1loop could not read %s (%v) nor put it aside (%v). It starts empty and saves nothing until it is restarted, so the file stays as it is.", ui.statePath, cause, err)
	}
	return aside
}

// ---------------------------------------------------------------------------
// Activity line placement.
//
// dockActivity puts the activity line (the work ring and what the agent is
// doing) in the empty space left of the composer, with a bigger ring, when
// the window leaves room for it there; otherwise it stays under the last
// message. Set it to false to always keep it under the last message, as
// before.
const dockActivity = true

const (
	inlineMarkSize = 40  // the ring under the last message
	dockMarkSize   = 64  // the ring beside the composer
	dockMinWidth   = 200 // narrower than this, the line stays under the message
)

// dockLayout lays the conversation out and floats the dock beside the
// composer, in the margin left of the conversation column.
type dockLayout struct{ ui *desktopUI }

func (layoutSpec dockLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	return objects[0].MinSize()
}

func (layoutSpec dockLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	objects[0].Move(fyne.Position{})
	objects[0].Resize(size)
	// The footer centres a 760 wide column between 24 px margins (buildFooter).
	column := fyne.Min(760, size.Width-48)
	left := 24 + (size.Width-48-column)/2
	width := left - 24 - 24 // a margin on each side of the dock
	card := layoutSpec.ui.composer.Size().Height
	objects[1].Move(fyne.NewPos(24, size.Height-18-card))
	objects[1].Resize(fyne.NewSize(fyne.Max(0, width), card))
	ui := layoutSpec.ui
	ui.dockFits = dockActivity && width >= dockMinWidth
	if !ui.dockFits {
		// The line moves under the message on the next frame (setDocked); until
		// then the margin is too narrow for it, and it would be drawn over the
		// composer: the ring keeps its size and a label with no width its text.
		objects[1].Hide()
	}
	if ui.dockFits != ui.docked {
		// Not while laying out. The move reads the latest layout's answer:
		// a wide margin, then a narrow one before the move ran, left the line
		// docked in a margin that no longer had room for it.
		fyne.Do(func() { ui.setDocked(ui.dockFits) })
	}
}

// setDocked moves the activity line between its two places.
func (ui *desktopUI) setDocked(docked bool) {
	if docked == ui.docked {
		return
	}
	ui.docked = docked
	from, to, size := ui.inlineSlot, ui.dockRow, float32(dockMarkSize)
	if !docked {
		from, to, size = ui.dockRow, ui.inlineSlot, inlineMarkSize
	}
	from.Remove(ui.thinking)
	to.Add(ui.thinking)
	ui.workMark.resize(size)
	ui.thinking.Refresh() // lays the line out again: the new ring size alone does not
	ui.showActivityLine(ui.lineShown)
}

// showActivityLine shows or hides the activity line wherever it is.
func (ui *desktopUI) showActivityLine(show bool) {
	ui.lineShown = show
	if show && ui.docked {
		ui.dockRow.Show()
	} else {
		ui.dockRow.Hide()
	}
	if show && !ui.docked {
		ui.inlineRow.Show()
	} else {
		ui.inlineRow.Hide()
	}
	ui.relayoutColumn()
}
