// SPDX-License-Identifier: MPL-2.0

// Package settings is the one list of 1loop's settings: their sections,
// titles, explanations and the words people search them by. The desktop's
// Settings page and the phone's are laid out from it (a row's title and
// explanation are written here once), its search finds in
// it, and the model's settings tool reads it to know what it may touch.
//
// The phone gets a copy of the list when it is built (phone.json, kept in
// step by a test), since its screen is built for its own version's list.
package settings

import "strings"

// Section is one page of the settings, in the order they are shown.
type Section struct {
	ID    string `json:"id"`
	Head  string `json:"head"` // the heading it is listed under
	Title string `json:"title"`
	Intro string `json:"intro"` // what is in it, on the phone's list of sections
}

// Kind is what a setting's control is.
type Kind string

const (
	Toggle Kind = "toggle" // on or off
	Choice Kind = "choice" // one of Values
	Number Kind = "number" // a whole number from Min to Max
	Text   Kind = "text"   // free text
	Action Kind = "action" // a button, a list or a page: no value of its own
	// A keyboard shortcut: a key with its modifiers, as ShortcutValue gives
	// it ("Ctrl+Shift+F"), or "off".
	Shortcut Kind = "shortcut"
)

// Value is one of a choice's values, with how it is shown.
type Value struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Where says which settings page shows a setting.
type Where string

const (
	OnBoth    Where = "both"
	OnDesktop Where = "desktop"
	OnPhone   Where = "phone"
)

// Setting is one entry of the list.
type Setting struct {
	Key     string `json:"key"`
	Section string `json:"section"`
	// Page is the desktop page that holds it, when it is not the section's
	// own (Extensions, GitHub).
	Page string `json:"page,omitempty"`
	// Group is the part of its section's page it is in, under a heading of
	// that name; "" is the first card, which needs none.
	Group       string   `json:"group,omitempty"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Keywords    []string `json:"keywords,omitempty"`
	Kind        Kind     `json:"kind"`
	Values      []Value  `json:"values,omitempty"`
	Default     string   `json:"default,omitempty"` // a shortcut's own key
	Min         int      `json:"min,omitempty"`
	Max         int      `json:"max,omitempty"`
	Where       Where    `json:"where"`
	// Protected settings are the user's alone: permissions, accounts and
	// keys, sharing and pairing. The model can neither read nor change them.
	Protected bool `json:"protected,omitempty"`
}

// On says whether the page of a platform ("desktop" or "phone") shows it.
func (setting Setting) On(platform Where) bool {
	return setting.Where == OnBoth || setting.Where == platform
}

// Label is how a value of a choice is shown, the value itself otherwise.
func (setting Setting) Label(value string) string {
	for _, option := range setting.Values {
		if option.ID == value {
			return option.Label
		}
	}
	return value
}

// The sections, the same on the desktop and the phone. Each says what is in
// it: no "General" or "Advanced" that has to be opened to know.
const (
	Appearance = "appearance"
	Window     = "window"
	Keyboard   = "keyboard"
	Updates    = "updates"
	Models     = "models"
	Agent      = "agent"
	Projects   = "projects"
	Chats      = "chats"
	Tools      = "tools"
	Remote     = "remote"
	Loopy      = "loopy"
	LoopyLinks = "autolinks"
	LoopyVault = "vault"
)

// The headings the sections are listed under.
const (
	HeadApp   = "App"
	HeadAgent = "Agent"
	HeadLoopy = "Loopy"
)

var sections = []Section{
	{Appearance, HeadApp, "Appearance", "Theme, colours, animations"},
	{Window, HeadApp, "Notifications & window", "What 1loop shows while it works"},
	{Keyboard, HeadApp, ShortcutsPage, "The keys of each action"},
	{Updates, HeadApp, "About & updates", "Version, updates, crash reports"},
	{Models, HeadAgent, "Models & accounts", "Accounts, keys, usage limits"},
	{Agent, HeadAgent, "Permissions & instructions", "What the agent may do and must follow"},
	{Projects, HeadAgent, "Projects", "Where new projects go"},
	{Chats, HeadAgent, "Chats", "Next step, long chats, names"},
	{Tools, HeadAgent, "Tools", "Extensions, GitHub, browser"},
	{Remote, HeadAgent, "Devices & servers", "Phones, servers, other computers"},
	{Loopy, HeadLoopy, "Model, day & memory", "Its model, morning summary, memory, accounts"},
	{LoopyLinks, HeadLoopy, "AutoLinks", "Scripts Loopy runs for you"},
	{LoopyVault, HeadLoopy, "Password vault", "Sign-ins and keys typed for you"},
}

// Sections lists the sections in order.
func Sections() []Section { return append([]Section(nil), sections...) }

// SectionTitle is a section's title, "" for an unknown one.
func SectionTitle(id string) string {
	for _, section := range sections {
		if section.ID == id {
			return section.Title
		}
	}
	return ""
}

// SectionHead is the heading a section is listed under.
func SectionHead(id string) string {
	for _, section := range sections {
		if section.ID == id {
			return section.Head
		}
	}
	return ""
}

// The parts of a section, each a card under this heading on every platform.
// A setting without a part is in the section's first card.
const (
	GroupThemes       = "Custom themes"
	GroupSidebar      = "Sidebar"
	GroupDiscord      = "Discord"
	GroupInstructions = "Instructions"
	GroupAutomation   = "Automation"
	GroupBrowser      = "Browser and screen"
	GroupTargets      = "Computers and servers"
	GroupDevices      = "Paired devices"
	GroupPhone        = "This phone"
	GroupDay          = "Every day"
	GroupMemory       = "Memory"
	GroupAccounts     = "Accounts"
)

// Keys of the settings 1loop itself reads and writes by key.
const (
	KeyApprovalMode      = "agent.approval_mode"
	KeyDynamicCompaction = "agent.dynamic_compaction"
	KeyMemory            = "agent.memory"
	KeyWrapUp            = "agent.wrap_up"
	KeyAutoResume        = "models.auto_resume"
	KeyNamingModel       = "models.naming_model"
	KeyNewProjects       = "projects.new_folder"
	KeyWorktreeSort      = "general.worktree_sort"
	KeyDiscordPresence   = "general.discord_presence"
	KeyDiscordDetails    = "general.discord_details"
	KeyTheme             = "general.theme"
	KeyAccent            = "general.accent"
	KeyAnimations        = "general.animations"
	KeyNotifications     = "general.notifications"
	KeyShaderFPS         = "general.shader_fps"
	KeyCrashReports      = "advanced.crash_reports"
)

var list = []Setting{
	// Appearance.
	{Key: KeyTheme, Section: Appearance, Title: "Theme", Where: OnBoth, Kind: Choice,
		Keywords: []string{"theme", "dark", "light", "mode", "appearance", "colors", "colours", "night", "system", "theme file", "custom theme", "matugen", "roundness", "corners"},
		Values:   []Value{{"dark", "Dark"}, {"light", "Light"}, {"system", "System"}}},
	{Key: KeyAccent, Section: Appearance, Title: "Accent colour", Where: OnBoth, Kind: Choice,
		Keywords: []string{"accent", "color", "colour", "highlight", "amber", "theme", "appearance", "custom"},
		Values: []Value{{"amber", "Amber"}, {"orange", "Orange"}, {"pink", "Pink"}, {"purple", "Purple"}, {"blue", "Blue"},
			{"teal", "Teal"}, {"green", "Green"}, {"custom", "Custom colour"}}},
	{Key: KeyAnimations, Section: Appearance, Title: "Animations", Where: OnBoth, Kind: Toggle,
		Keywords: []string{"animation", "motion", "reduce motion", "reduced motion", "transitions", "effects", "accessibility", "fade"}},
	{Key: "general.theme_files", Section: Appearance, Group: GroupThemes, Title: "Make your own", Where: OnBoth, Kind: Action,
		Description: "A theme is a file. Once added, it is in Theme above.",
		Keywords:    []string{"theme file", "custom theme", "matugen", "import", "add a theme"}},
	{Key: KeyShaderFPS, Section: Appearance, Group: GroupThemes, Title: "Animated background", Where: OnDesktop, Kind: Choice,
		Description: "For themes that draw one. Fewer images a second save battery.",
		Keywords:    []string{"shader", "background", "glsl", "animation", "fps", "frame rate", "theme", "wallpaper", "battery"},
		Values:      []Value{{"off", "Off"}, {"15", "15 fps"}, {"30", "30 fps"}, {"60", "60 fps"}}},
	{Key: KeyWorktreeSort, Section: Appearance, Group: GroupSidebar, Title: "Sort worktrees by", Where: OnBoth, Kind: Choice,
		Description: "The Git worktrees listed under each project in the sidebar.",
		Keywords:    []string{"worktree order", "worktree", "sort", "order", "branch", "git", "sidebar"},
		Values:      []Value{{"recent", "Latest commit"}, {"name", "Name"}, {"pull", "Pull requests first"}}},

	// Notifications & window.
	{Key: KeyNotifications, Section: Window, Title: "Notifications", Where: OnBoth, Kind: Toggle,
		Description: "When a chat finishes or needs you, and 1loop is in the background.",
		Keywords:    []string{"notification", "notify", "alert", "popup", "toast", "mute", "silence", "do not disturb", "done", "background"}},
	{Key: "phone.status", Section: Window, Title: "While the agent works", Where: OnPhone, Kind: Choice,
		Description: "What shows over other apps while the agent works.",
		Keywords:    []string{"badge", "status", "overlay", "notification", "live update", "bubble", "floating"},
		Values:      []Value{{"badge", "Badge"}, {"live", "Live Update"}, {"off", "Off"}}},
	{Key: "general.close_to_tray", Section: Window, Title: "Keep running when closed", Where: OnDesktop, Kind: Action,
		Description: "Closing the window leaves 1loop in the system tray. Ctrl+Q quits.",
		Keywords:    []string{"close to tray", "tray", "close", "quit", "background", "minimize", "window"}},
	{Key: KeyDiscordPresence, Section: Window, Group: GroupDiscord, Title: "Show activity on Discord", Where: OnDesktop, Kind: Toggle, Protected: true,
		Description: "Your profile says what the agent is doing.",
		Keywords:    []string{"discord", "rich presence", "status", "activity", "profile", "playing", "rpc"}},
	{Key: KeyDiscordDetails, Section: Window, Group: GroupDiscord, Title: "Include the chat on Discord", Where: OnDesktop, Kind: Toggle, Protected: true,
		Description: "Adds the chat's title and project, seen by everyone who sees your profile.",
		Keywords:    []string{"discord", "rich presence", "privacy", "project", "chat", "details", "share"}},

	// About & updates.
	{Key: "updates.check", Section: Updates, Title: "Version and updates", Where: OnBoth, Kind: Action,
		Description: "Checked every six hours.",
		Keywords:    []string{"update", "upgrade", "version", "release", "new", "download"}},
	{Key: KeyCrashReports, Section: Updates, Title: "Offer to report crashes", Where: OnBoth, Kind: Toggle,
		Description: "You read the report before you send it to GitHub.",
		Keywords:    []string{"crash", "report", "bug", "issue", "github", "closed unexpectedly", "don't ask again", "feedback", "anonymous", "privacy"}},

	// Models & accounts.
	{Key: "models.connections", Section: Models, Title: "Connections", Where: OnBoth, Kind: Action, Protected: true,
		Description: "Turn one off to hide its models from the model menu.",
		Keywords:    []string{"keys", "services", "accounts", "api key", "provider", "openai", "chatgpt", "claude", "openrouter", "vllm", "login", "sign in", "models"}},
	{Key: "models.default_preset", Section: Models, Title: "Default model preset", Where: OnPhone, Kind: Action,
		Description: "The model used at each level when you choose Default.",
		Keywords:    []string{"default", "preset", "model", "level"}},
	{Key: KeyAutoResume, Section: Models, Title: "Continue after a usage limit", Where: OnBoth, Kind: Toggle,
		Description: "Waits until the limit resets, or switches to a model you choose.",
		Keywords:    []string{"automatic resumption", "limit", "rate limit", "quota", "resume", "fallback", "wait", "retry", "switch model", "usage"}},

	// Permissions & instructions.
	{Key: KeyApprovalMode, Section: Agent, Title: "Tool permissions", Where: OnBoth, Kind: Choice, Protected: true,
		Description: "Whether the agent asks you before it runs a command or edits a file.",
		Keywords:    []string{"approval", "approve", "yolo", "auto", "sudo", "permissions", "confirm", "ask", "security", "safe"},
		Values:      []Value{{"approval", "Approval required"}, {"auto", "Auto mode"}, {"yolo", "YOLO mode"}}},
	{Key: "agent.preferences", Section: Agent, Group: GroupInstructions, Title: "Your instructions", Where: OnBoth, Kind: Text,
		Description: "Sent to the agent with every message: language, tone, coding rules.",
		Keywords:    []string{"your preferences", "preferences", "instructions", "system prompt", "personalization", "custom", "tone", "language", "rules", "claude.md", "conventions"}},
	{Key: KeyMemory, Section: Agent, Group: GroupInstructions, Title: "Memory", Where: OnBoth, Kind: Toggle,
		Description: "The agent suggests what to add to your instructions. You approve each change.",
		Keywords:    []string{"memory", "remember", "learn", "preferences"}},
	{Key: "agent.project_memory", Section: Agent, Group: GroupInstructions, Title: "This project's instructions", Where: OnDesktop, Kind: Action,
		Description: "The AGENTS.md file, read by every agent that works in the project.",
		Keywords:    []string{"project memory", "agents.md", "project", "instructions", "memory", "claude.md"}},
	{Key: "server.max_subchats", Section: Agent, Group: GroupAutomation, Title: "Subchats at once", Where: OnPhone, Kind: Action,
		Description: "The others wait their turn.",
		Keywords:    []string{"subchat", "subchats", "parallel", "concurrent", "memory", "queue", "limit"}},
	{Key: "advanced.hooks", Section: Agent, Group: GroupAutomation, Title: "Hooks", Where: OnBoth, Kind: Action,
		Description: "Your own commands, run before or after the agent's actions.",
		Keywords:    []string{"hooks", "pretooluse", "posttooluse", "scripts", "commands", "automation"}},

	// Projects.
	{Key: KeyNewProjects, Section: Projects, Title: "Folder for new projects", Where: OnDesktop, Kind: Action, Protected: true,
		Description: "Where 1loop creates the folder of a new project.",
		Keywords:    []string{"project folder", "projects folder", "new project", "default", "location", "directory", "path", "workspace", "where", "disk", "drive"}},

	// Chats.
	{Key: KeyWrapUp, Section: Chats, Title: "Suggest the next step", Where: OnBoth, Kind: Toggle,
		Description: "Ends a finished task with a recap and buttons to answer.",
		Keywords:    []string{"next-step card", "wrap up", "next step", "recap", "card", "buttons", "end of turn"}},
	{Key: KeyDynamicCompaction, Section: Chats, Title: "Summarise long chats early", Where: OnBoth, Kind: Toggle,
		Description: "At a pause in the work, instead of when the model's memory is full.",
		Keywords:    []string{"dynamic compaction", "compaction", "long chats", "context", "compact", "summary", "summarize", "tokens", "window"}},
	{Key: "models.context", Section: Chats, Title: "Conversation size", Where: OnPhone, Kind: Action,
		Description: "How long a chat may get before it is summarised, for each model.",
		Keywords:    []string{"model context", "context", "tokens", "compact", "window", "limit"}},
	{Key: KeyNamingModel, Section: Chats, Title: "Name new chats with", Where: OnBoth, Kind: Action,
		Description: "None uses the first words of your message.",
		Keywords:    []string{"chat naming model", "naming model", "name", "naming", "title", "rename", "auto name", "auto title", "summarize", "summary", "chat name", "files", "privacy"}},
	{Key: "general.import", Section: Chats, Title: "Import chats", Where: OnDesktop, Kind: Action,
		Description: "From Claude Code and Codex on this computer.",
		Keywords:    []string{"import", "history", "migrate", "conversations", "codex", "claude"}},

	// Tools.
	{Key: "tools.extensions", Section: Tools, Page: "Extensions", Title: "Extensions", Where: OnBoth, Kind: Action,
		Description: "Skills, plugins and MCP servers that give the agent new abilities.",
		Keywords:    []string{"extensions", "skills", "plugins", "mcp", "servers", "tools"}},
	{Key: "tools.github", Section: Tools, Page: "GitHub", Title: "GitHub", Where: OnBoth, Kind: Action, Protected: true,
		Description: "Lets the agent work on your repositories, issues and pull requests.",
		Keywords:    []string{"github connector", "github", "git", "connector", "token", "oauth", "pull request", "issues", "repositories"}},
	{Key: "tools.git_servers", Section: Tools, Page: "Git servers", Title: "Git servers", Where: OnBoth, Kind: Action, Protected: true,
		Description: "The same as GitHub, for GitLab, Gitea, Forgejo or your own server.",
		Keywords:    []string{"git", "gitea", "forgejo", "gitlab", "forge", "self-hosted", "local", "token", "repositories"}},
	{Key: "server.installs", Section: Tools, Title: "Install on the server", Where: OnPhone, Kind: Action,
		Description: "Chromium, for the agent's browser, and Claude Code.",
		Keywords:    []string{"install", "chromium", "browser", "claude code", "download", "lend"}},
	{Key: "tools.browser_data", Section: Tools, Group: GroupBrowser, Title: "Browsing data", Where: OnBoth, Kind: Action,
		Description: "Cookies, sign-ins and history of the agent's browser.",
		Keywords:    []string{"browser", "cookies", "cache", "history", "clear", "logins", "web"}},
	{Key: "tools.import_cookies", Section: Tools, Group: GroupBrowser, Title: "Import cookies", Where: OnDesktop, Kind: Action, Protected: true,
		Description: "Signs the agent in to the sites where you already are.",
		Keywords:    []string{"cookies", "browser", "login", "import", "session", "export", "profile"}},
	{Key: "tools.computer_screen", Section: Tools, Group: GroupBrowser, Title: "Screen the agent sees", Where: OnDesktop, Kind: Action, Protected: true,
		Description: "For tasks where it uses the mouse and keyboard.",
		Keywords:    []string{"shared screen", "computer use", "screen", "display", "monitor", "screenshot", "share"}},
	{Key: "tools.linux", Section: Tools, Group: GroupPhone, Title: "Linux", Where: OnPhone, Kind: Action,
		Description: "Debian for the local agent: packages, terminal and reset.",
		Keywords:    []string{"linux", "debian", "terminal", "packages", "proot", "storage"}},

	// Devices & servers.
	{Key: "general.target", Section: Remote, Group: GroupTargets, Title: "Linked computers and servers", Where: OnPhone, Kind: Action, Protected: true,
		Description: "Where the agent works. Each project stays on its own.",
		Keywords:    []string{"execution target", "target", "server", "computer", "desktop", "switch", "machine", "local", "connect", "this computer", "phone", "ssh", "link", "unlink", "forget"}},
	{Key: "general.remote_server", Section: Remote, Group: GroupTargets, Title: "Connect a server", Where: OnDesktop, Kind: Action, Protected: true,
		Description: "1loop on another machine, which keeps working when this computer is off.",
		Keywords:    []string{"remote", "server", "headless", "connect", "pair", "pairing", "https", "fingerprint", "certificate", "docker", "forget"}},
	{Key: "general.ssh", Section: Remote, Group: GroupTargets, Title: "Add an SSH machine", Where: OnDesktop, Kind: Action, Protected: true,
		Description: "Commands run there. Models, browser and screen stay on this computer.",
		Keywords:    []string{"ssh", "remote", "machine", "host", "server", "computer", "vm"}},
	{Key: "phone.remote", Section: Remote, Group: GroupDevices, Title: "Let phones connect", Where: OnDesktop, Kind: Toggle, Protected: true,
		Description: "The 1loop Android app, on the same network as this computer.",
		Keywords:    []string{"phone app", "pair a phone", "phone", "mobile", "android", "remote", "network", "lan", "pair", "qr", "code"}},
	{Key: "phone.pairing", Section: Remote, Group: GroupDevices, Title: "Paired devices", Where: OnBoth, Kind: Action, Protected: true,
		Description: "Phones and browsers that can control it. Forget one to stop its access.",
		Keywords:    []string{"pair", "paired", "devices", "phone", "browser", "forget", "remove", "unpair", "revoke", "phones"}},
	{Key: "phone.sharing", Section: Remote, Group: GroupPhone, Title: "Share this phone", Where: OnPhone, Kind: Action, Protected: true,
		Description: "Lets the desktop or another phone use this phone's agent.",
		Keywords:    []string{"share", "pair", "remote", "network", "devices", "fingerprint", "remove", "unpair"}},
	{Key: "phone.adb", Section: Remote, Group: GroupPhone, Title: "Phone access", Where: OnPhone, Kind: Action, Protected: true,
		Description: "Lets the local agent use this phone, via Shizuku or ADB.",
		Keywords:    []string{"shizuku", "adb", "phone use", "permissions", "control"}},
	{Key: "phone.work_profile", Section: Remote, Group: GroupPhone, Title: "Work profile for the agent", Where: OnPhone, Kind: Action, Protected: true,
		Description: "A separate Android profile for the agent's apps.",
		Keywords:    []string{"work profile", "profile", "apps", "isolation", "sandbox"}},
	{Key: "phone.background", Section: Remote, Group: GroupPhone, Title: "Background execution", Where: OnPhone, Kind: Action,
		Description: "Android may stop 1loop in the background unless you allow this.",
		Keywords:    []string{"battery", "background", "optimization", "doze", "sleep", "unrestricted"}},

	// Loopy, the personal agent.
	{Key: "loopy.home", Section: Loopy, Title: "Where Loopy lives", Where: OnBoth, Kind: Action, Protected: true,
		Description: "On a server, Loopy's routines go on when this computer is off.",
		Keywords:    []string{"loopy", "assistant", "personal agent", "server", "host", "always on"}},
	{Key: "loopy.model", Section: Loopy, Title: "Loopy's model", Where: OnBoth, Kind: Action,
		Description: "The same as your projects, or one of its own.",
		Keywords:    []string{"loopy", "assistant", "personal agent", "model"}},
	{Key: "loopy.summary", Section: Loopy, Group: GroupDay, Title: "Morning summary", Where: OnBoth, Kind: Action,
		Description: "Once a day: what needs you and what is in progress.",
		Keywords:    []string{"loopy", "morning", "summary", "brief", "night", "quiet"}},
	{Key: "loopy.memory", Section: Loopy, Group: GroupMemory, Title: "Loopy's memory", Where: OnBoth, Kind: Action,
		Description: "The rules, habits and facts it remembers. Edit or forget any of them.",
		Keywords:    []string{"loopy", "memory", "remember", "journal", "forget", "habits", "style", "learn"}},
	{Key: "loopy.accounts", Section: Loopy, Group: GroupAccounts, Title: "Loopy's accounts", Where: OnBoth, Kind: Action, Protected: true,
		Description: "Mail and calendars it reads. It sends or adds nothing until you approve it.",
		Keywords:    []string{"loopy", "mail", "email", "imap", "calendar", "caldav", "account"}},
	{Key: "loopy.autolinks", Section: LoopyLinks, Title: "Loopy's AutoLinks", Where: OnBoth, Kind: Action, Protected: true,
		Description: "Small scripts Loopy wrote: what each may do, when it runs, its code.",
		Keywords:    []string{"loopy", "autolink", "connector", "script", "python", "automation", "automate", "watch", "trigger"}},
	{Key: "loopy.vault", Section: LoopyVault, Title: "Loopy's password vault", Where: OnBoth, Kind: Action, Protected: true,
		Description: "Sign-ins and keys typed for you. Loopy never sees them.",
		Keywords:    []string{"loopy", "vault", "password", "manager", "master", "sign in", "login", "secret", "totp", "two-step", "api key"}},
}

// All lists every setting, in the order they are shown.
func All() []Setting { return append(append([]Setting(nil), list...), shortcuts...) }

// On lists the settings a platform's page shows.
func On(platform Where) []Setting {
	var shown []Setting
	for _, setting := range All() {
		if setting.On(platform) {
			shown = append(shown, setting)
		}
	}
	return shown
}

// Lookup finds a setting by its key.
func Lookup(key string) (Setting, bool) {
	key = strings.TrimSpace(key)
	for _, setting := range All() {
		if setting.Key == key {
			return setting, true
		}
	}
	return Setting{}, false
}
