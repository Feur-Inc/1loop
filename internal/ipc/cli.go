// SPDX-License-Identifier: MPL-2.0

package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
)

type cliOptions struct {
	jsonOut bool
	ipcPath string
	timeout time.Duration
	stdin   io.Reader
	stdout  io.Writer
	stderr  io.Writer
}

// RunCLI executes "1loop ctl <args...>" and returns the process exit code.
func RunCLI(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	opts := cliOptions{
		timeout: 15 * time.Second,
		stdin:   stdin,
		stdout:  stdout,
		stderr:  stderr,
	}
	// Parse global flags that appear before the subcommand.
	cmd, rest, ok := splitGlobalFlags(args, &opts)
	if !ok {
		return 2
	}
	if cmd == "" || cmd == "help" || cmd == "-h" || cmd == "--help" {
		printUsage(stdout)
		return 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if cmd == "endpoint" {
		return runEndpoint(rest, opts)
	}

	client, err := Connect(opts.ipcPath)
	if err != nil {
		fmt.Fprintf(stderr, "1loop ctl: %v\n", err)
		return 1
	}
	client.SetTimeout(opts.timeout)

	var code int
	switch cmd {
	case "status":
		code = runStatus(ctx, client, rest, opts)
	case "show":
		code = runShow(ctx, client, rest, opts)
	case "open":
		code = runOpen(ctx, client, rest, opts)
	case "projects":
		code = runProjects(ctx, client, rest, opts)
	case "chats":
		code = runChats(ctx, client, rest, opts)
	case "chat", "read":
		code = runChat(ctx, client, rest, opts)
	case "send":
		code = runSend(ctx, client, rest, opts)
	case "stop":
		code = runStop(ctx, client, rest, opts)
	case "rename":
		code = runRename(ctx, client, rest, opts)
	case "delete":
		code = runDelete(ctx, client, rest, opts)
	case "model":
		code = runModel(ctx, client, rest, opts)
	case "mode":
		code = runMode(ctx, client, rest, opts)
	case "approve":
		code = runApprove(ctx, client, rest, opts)
	case "answer":
		code = runAnswer(ctx, client, rest, opts)
	case "loopy":
		code = runLoopy(ctx, client, rest, opts)
	case "wait":
		code = runWait(ctx, client, rest, opts)
	case "events":
		code = runEvents(ctx, client, rest, opts)
	case "api":
		code = runAPI(ctx, client, rest, opts)
	default:
		fmt.Fprintf(stderr, "1loop ctl: unknown command %q (run '1loop ctl help')\n", cmd)
		return 2
	}
	return code
}

func splitGlobalFlags(args []string, opts *cliOptions) (string, []string, bool) {
	i := 0
	for i < len(args) {
		a := args[i]
		switch {
		case a == "--json" || a == "-j":
			opts.jsonOut = true
			i++
		case a == "--ipc":
			if i+1 >= len(args) {
				fmt.Fprintln(opts.stderr, "1loop ctl: --ipc requires a path")
				return "", nil, false
			}
			opts.ipcPath = args[i+1]
			i += 2
		case strings.HasPrefix(a, "--ipc="):
			opts.ipcPath = strings.TrimPrefix(a, "--ipc=")
			i++
		case a == "--timeout":
			if i+1 >= len(args) {
				fmt.Fprintln(opts.stderr, "1loop ctl: --timeout requires a duration")
				return "", nil, false
			}
			d, err := time.ParseDuration(args[i+1])
			if err != nil {
				fmt.Fprintf(opts.stderr, "1loop ctl: invalid --timeout %q: %v\n", args[i+1], err)
				return "", nil, false
			}
			opts.timeout = d
			i += 2
		case strings.HasPrefix(a, "--timeout="):
			raw := strings.TrimPrefix(a, "--timeout=")
			d, err := time.ParseDuration(raw)
			if err != nil {
				fmt.Fprintf(opts.stderr, "1loop ctl: invalid --timeout %q: %v\n", raw, err)
				return "", nil, false
			}
			opts.timeout = d
			i++
		case a == "--":
			if i+1 >= len(args) {
				return "", nil, true
			}
			return args[i+1], args[i+2:], true
		default:
			return a, args[i+1:], true
		}
	}
	return "", nil, true
}

func newFlagSet(name string, opts *cliOptions) *flag.FlagSet {
	fs := flag.NewFlagSet("1loop ctl "+name, flag.ContinueOnError)
	fs.SetOutput(opts.stderr)
	fs.BoolVar(&opts.jsonOut, "json", opts.jsonOut, "Output JSON")
	fs.BoolVar(&opts.jsonOut, "j", opts.jsonOut, "Output JSON (shorthand)")
	fs.StringVar(&opts.ipcPath, "ipc", opts.ipcPath, "Path to ipc.json")
	return fs
}

// parseFlags parses args into fs even when flags appear after positional
// arguments (e.g. "1loop ctl chat c1 --text"), stopping flag scanning at "--".
func parseFlags(fs *flag.FlagSet, args []string) error {
	var flags, pos []string
	boolFlags := map[string]bool{}
	fs.VisitAll(func(f *flag.Flag) {
		type isBool interface{ IsBoolFlag() bool }
		if bf, ok := f.Value.(isBool); ok && bf.IsBoolFlag() {
			boolFlags[f.Name] = true
		}
	})
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if !strings.Contains(name, "=") && !boolFlags[name] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}
	reordered := append(flags, pos...)
	return fs.Parse(reordered)
}

func writeJSON(w io.Writer, v any) int {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return 1
	}
	return 0
}

func failCLI(opts cliOptions, err error) int {
	fmt.Fprintf(opts.stderr, "1loop ctl: %v\n", err)
	return 1
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: 1loop ctl [global flags] <command> [flags] [args]

Global flags:
  -j, --json            Machine-readable JSON output
  --ipc <path>          Path to ipc.json (default: $ONELOOP_IPC or ~/.config/1loop/ipc.json)
  --timeout <dur>       Per-request timeout (default: 15s)

Commands:
  status                Show running 1loop status, active chat, running turns, pending approvals
  show [--chat <id>]    Bring 1loop's window to the front
  open [path]           Open a project folder, --chat <id>, --new chat, or --loopy
  projects [add <dir>]  List projects or add a folder
  chats                 List chats (--project <dir>, --running, --limit <n>)
  chat <id>             Read a chat's state and messages (--last <n>, --all, --text)
  send [msg...]         Send, queue or steer a message (reads stdin with '-' or when piped)
  stop [chat-id]        Stop a running chat (defaults to active chat)
  rename <id> <title>   Rename a chat
  delete <id>           Delete a chat
  model [label]         Show or set model (--chat <id>, --effort <level>)
  mode [mode]           Show or set approval mode (approval, auto, yolo)
  approve <id>          Approve or --deny a pending approval (--note <text>)
  answer <id>           Answer pending questions (--set k=v or --answers '{...}')
  loopy <subcmd>        Drive Loopy: status, open, send <msg>, stop, messages
  wait [chat-id]        Wait until a chat's turn ends (--timeout <dur>, --text)
  events                Stream live events as NDJSON (--chat <id>, --types <csv>)
  api <METHOD> <path>   Call any authenticated IPC HTTP endpoint directly
  endpoint              Show IPC socket/address info (--token to include bearer token)
`)
}

func runEndpoint(args []string, opts cliOptions) int {
	fs := newFlagSet("endpoint", &opts)
	showToken := fs.Bool("token", false, "Include the bearer token in output")
	if parseFlags(fs, args) != nil {
		return 2
	}
	path := opts.ipcPath
	if path == "" {
		var err error
		path, err = DefaultEndpointPath()
		if err != nil {
			return failCLI(opts, err)
		}
	}
	ep, err := ReadEndpoint(path)
	if err != nil {
		return failCLI(opts, err)
	}
	out := map[string]any{
		"file":    path,
		"version": ep.Version,
		"pid":     ep.PID,
		"network": ep.Network,
		"address": ep.Address,
	}
	if *showToken {
		out["token"] = ep.Token
	}
	if opts.jsonOut {
		return writeJSON(opts.stdout, out)
	}
	fmt.Fprintf(opts.stdout, "file:    %s\npid:     %d\nnetwork: %s\naddress: %s\n", path, ep.PID, ep.Network, ep.Address)
	if *showToken {
		fmt.Fprintf(opts.stdout, "token:   %s\n", ep.Token)
	}
	return 0
}

func runStatus(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	fs := newFlagSet("status", &opts)
	if parseFlags(fs, args) != nil {
		return 2
	}
	st, err := c.Status(ctx)
	if err != nil {
		return failCLI(opts, err)
	}
	if opts.jsonOut {
		return writeJSON(opts.stdout, st)
	}
	fmt.Fprintf(opts.stdout, "1loop %s (pid %d)  mode: %s  projects: %d  chats: %d\n",
		st.Version, st.PID, st.ApprovalMode, st.ProjectsCount, st.ChatsCount)
	if st.InLoopy {
		fmt.Fprintln(opts.stdout, "view:     Loopy")
	} else if st.ActiveChat != nil {
		state := "idle"
		if st.ActiveChat.Running {
			state = "running"
		}
		fmt.Fprintf(opts.stdout, "active:   %s  %q (%s)  [%s]\n",
			st.ActiveChat.ID, st.ActiveChat.Title, state, st.ActiveChat.Workspace)
	} else if st.ActiveWorkspace != "" {
		fmt.Fprintf(opts.stdout, "active:   (new chat)  [%s]\n", st.ActiveWorkspace)
	}
	if len(st.RunningChats) > 0 {
		fmt.Fprintf(opts.stdout, "running:  %d\n", len(st.RunningChats))
		for _, ch := range st.RunningChats {
			fmt.Fprintf(opts.stdout, "  - %s  %q  %s\n", ch.ID, ch.Title, ch.Model)
		}
	}
	if len(st.PendingApprovals) > 0 {
		fmt.Fprintf(opts.stdout, "approvals waiting: %d\n", len(st.PendingApprovals))
		for _, a := range st.PendingApprovals {
			fmt.Fprintf(opts.stdout, "  - %s  [%s] %s\n", a.ID, a.Chat, a.Title)
		}
	}
	if len(st.PendingQuestions) > 0 {
		fmt.Fprintf(opts.stdout, "questions waiting: %d\n", len(st.PendingQuestions))
		for _, q := range st.PendingQuestions {
			fmt.Fprintf(opts.stdout, "  - %s  [%s] (%d questions)\n", q.ID, q.Chat, q.Count)
		}
	}
	return 0
}

func runShow(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	fs := newFlagSet("show", &opts)
	chatID := fs.String("chat", "", "Focus the window showing this chat")
	if parseFlags(fs, args) != nil {
		return 2
	}
	var reply map[string]any
	if err := c.Do(ctx, http.MethodPost, "/api/ipc/window/show", ShowRequest{Chat: *chatID}, &reply); err != nil {
		return failCLI(opts, err)
	}
	if opts.jsonOut {
		return writeJSON(opts.stdout, reply)
	}
	return 0
}

func runOpen(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	fs := newFlagSet("open", &opts)
	chatID := fs.String("chat", "", "Open a chat by ID")
	newChat := fs.Bool("new", false, "Start a new chat")
	loopy := fs.Bool("loopy", false, "Open Loopy")
	noFocus := fs.Bool("no-focus", false, "Do not raise the window")
	if parseFlags(fs, args) != nil {
		return 2
	}
	workspace := ""
	if fs.NArg() > 0 {
		abs, err := filepath.Abs(fs.Arg(0))
		if err != nil {
			return failCLI(opts, err)
		}
		workspace = abs
	}
	focus := !*noFocus
	req := OpenRequest{
		Workspace: workspace,
		Chat:      *chatID,
		NewChat:   *newChat,
		Loopy:     *loopy,
		Focus:     &focus,
	}
	var reply OpenReply
	if err := c.Do(ctx, http.MethodPost, "/api/ipc/open", req, &reply); err != nil {
		return failCLI(opts, err)
	}
	if opts.jsonOut {
		return writeJSON(opts.stdout, reply)
	}
	if reply.InLoopy {
		fmt.Fprintln(opts.stdout, "opened Loopy")
	} else if reply.Chat != "" {
		fmt.Fprintf(opts.stdout, "opened chat %s (%s)\n", reply.Chat, reply.Workspace)
	} else if reply.Workspace != "" {
		fmt.Fprintf(opts.stdout, "opened %s\n", reply.Workspace)
	}
	return 0
}

func runProjects(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	if len(args) > 0 && args[0] == "add" {
		fs := newFlagSet("projects add", &opts)
		if parseFlags(fs, args[1:]) != nil || fs.NArg() == 0 {
			fmt.Fprintln(opts.stderr, "Usage: 1loop ctl projects add <path>")
			return 2
		}
		abs, err := filepath.Abs(fs.Arg(0))
		if err != nil {
			return failCLI(opts, err)
		}
		var reply map[string]any
		if err := c.Do(ctx, http.MethodPost, "/api/projects/add", map[string]string{"path": abs}, &reply); err != nil {
			return failCLI(opts, err)
		}
		if opts.jsonOut {
			return writeJSON(opts.stdout, reply)
		}
		fmt.Fprintln(opts.stdout, abs)
		return 0
	}
	fs := newFlagSet("projects", &opts)
	if parseFlags(fs, args) != nil {
		return 2
	}
	var state struct {
		Projects []string `json:"projects"`
	}
	if err := c.Do(ctx, http.MethodGet, "/api/state", nil, &state); err != nil {
		return failCLI(opts, err)
	}
	if opts.jsonOut {
		return writeJSON(opts.stdout, state.Projects)
	}
	for _, p := range state.Projects {
		fmt.Fprintln(opts.stdout, p)
	}
	return 0
}

func runChats(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	fs := newFlagSet("chats", &opts)
	project := fs.String("project", "", "Filter by project folder")
	runningOnly := fs.Bool("running", false, "Only show running chats")
	limit := fs.Int("limit", 0, "Maximum number of chats to show")
	if parseFlags(fs, args) != nil {
		return 2
	}
	filterProject := ""
	if *project != "" {
		if abs, err := filepath.Abs(*project); err == nil {
			filterProject = filepath.Clean(abs)
		} else {
			filterProject = *project
		}
	}
	var state struct {
		Chats []struct {
			ID        string `json:"id"`
			Title     string `json:"title"`
			Workspace string `json:"workspace"`
			Model     string `json:"model"`
			Running   bool   `json:"running"`
			Paused    bool   `json:"paused"`
			Failed    bool   `json:"failed"`
			Updated   string `json:"updated"`
		} `json:"chats"`
	}
	if err := c.Do(ctx, http.MethodGet, "/api/state", nil, &state); err != nil {
		return failCLI(opts, err)
	}
	filtered := state.Chats[:0]
	for _, ch := range state.Chats {
		if filterProject != "" && filepath.Clean(ch.Workspace) != filterProject {
			continue
		}
		if *runningOnly && !ch.Running {
			continue
		}
		filtered = append(filtered, ch)
		if *limit > 0 && len(filtered) >= *limit {
			break
		}
	}
	if opts.jsonOut {
		return writeJSON(opts.stdout, filtered)
	}
	tw := tabwriter.NewWriter(opts.stdout, 0, 2, 2, ' ', 0)
	for _, ch := range filtered {
		st := "idle"
		switch {
		case ch.Running && ch.Paused:
			st = "paused"
		case ch.Running:
			st = "running"
		case ch.Failed:
			st = "failed"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", ch.ID, st, ch.Title, ch.Workspace)
	}
	tw.Flush()
	return 0
}

func runChat(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	fs := newFlagSet("chat", &opts)
	last := fs.Int("last", 10, "Number of recent items to show")
	all := fs.Bool("all", false, "Show all items")
	textOnly := fs.Bool("text", false, "Print only the last assistant message")
	if parseFlags(fs, args) != nil {
		return 2
	}
	id := ""
	if fs.NArg() > 0 {
		id = fs.Arg(0)
	} else {
		st, err := c.Status(ctx)
		if err != nil {
			return failCLI(opts, err)
		}
		if st.ActiveChat == nil {
			return failCLI(opts, errors.New("no active chat; pass a chat ID"))
		}
		id = st.ActiveChat.ID
	}
	path := "/api/chats/" + url.PathEscape(id)
	if !*all && *last > 0 {
		path += fmt.Sprintf("?limit=%d", *last)
	}
	var raw json.RawMessage
	if err := c.Do(ctx, http.MethodGet, path, nil, &raw); err != nil {
		return failCLI(opts, err)
	}
	if opts.jsonOut {
		var pretty any
		_ = json.Unmarshal(raw, &pretty)
		return writeJSON(opts.stdout, pretty)
	}
	var chatResp struct {
		Chat struct {
			ID        string `json:"id"`
			Title     string `json:"title"`
			Workspace string `json:"workspace"`
			Model     string `json:"model"`
			Running   bool   `json:"running"`
		} `json:"chat"`
		Items []struct {
			Kind string `json:"kind"`
			Text string `json:"text"`
			Tool string `json:"tool"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &chatResp); err != nil {
		return failCLI(opts, err)
	}
	if *textOnly {
		for i := len(chatResp.Items) - 1; i >= 0; i-- {
			it := chatResp.Items[i]
			if (it.Kind == "assistant" || it.Kind == "error") && strings.TrimSpace(it.Text) != "" {
				fmt.Fprintln(opts.stdout, it.Text)
				return 0
			}
		}
		return 0
	}
	state := "idle"
	if chatResp.Chat.Running {
		state = "running"
	}
	fmt.Fprintf(opts.stdout, "%s  %q (%s)  [%s]  %s\n",
		chatResp.Chat.ID, chatResp.Chat.Title, state, chatResp.Chat.Workspace, chatResp.Chat.Model)
	for _, it := range chatResp.Items {
		switch it.Kind {
		case "user":
			fmt.Fprintf(opts.stdout, "\n> %s\n", strings.TrimSpace(it.Text))
		case "assistant":
			fmt.Fprintf(opts.stdout, "\n%s\n", strings.TrimSpace(it.Text))
		case "error":
			fmt.Fprintf(opts.stdout, "\n[error] %s\n", strings.TrimSpace(it.Text))
		case "note":
			fmt.Fprintf(opts.stdout, "\n[note] %s\n", strings.TrimSpace(it.Text))
		case "tool":
			if it.Tool != "" {
				fmt.Fprintf(opts.stdout, "[tool: %s]\n", it.Tool)
			}
		}
	}
	return 0
}

func runSend(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	fs := newFlagSet("send", &opts)
	chatID := fs.String("chat", "", "Target chat ID (defaults to active chat unless --new or --project)")
	project := fs.String("project", "", "Project folder for a new chat")
	fs.StringVar(project, "p", "", "Project folder (shorthand)")
	newChat := fs.Bool("new", false, "Start a new chat")
	noFolder := fs.Bool("no-folder", false, "Start a new chat with no project folder")
	mode := fs.String("mode", "send", "Delivery mode: send, queue, or steer")
	openWin := fs.Bool("open", false, "Focus the chat in 1loop's window")
	waitDone := fs.Bool("wait", false, "Wait until the turn finishes and print the reply")
	waitTimeout := fs.Duration("wait-timeout", 0, "Maximum time to wait when --wait is set")
	if parseFlags(fs, args) != nil {
		return 2
	}
	text := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if text == "-" || (text == "" && opts.stdin != nil && !isTerminal(opts.stdin)) {
		data, err := io.ReadAll(opts.stdin)
		if err != nil {
			return failCLI(opts, err)
		}
		text = strings.TrimSpace(string(data))
	}
	if text == "" {
		fmt.Fprintln(opts.stderr, "Usage: 1loop ctl send [flags] <message>")
		return 2
	}
	workspace := ""
	if *project != "" {
		abs, err := filepath.Abs(*project)
		if err != nil {
			return failCLI(opts, err)
		}
		workspace = abs
	}
	targetChat := *chatID
	if targetChat == "" && !*newChat && !*noFolder && workspace == "" {
		if st, err := c.Status(ctx); err == nil && st.ActiveChat != nil {
			targetChat = st.ActiveChat.ID
		}
	}

	// If --wait is requested, subscribe to events BEFORE sending so we never
	// miss a fast turn_end.
	var (
		waitCh     chan TurnEndEvent
		waitErrCh  chan error
		waitCancel context.CancelFunc
	)
	if *waitDone {
		wctx := ctx
		if *waitTimeout > 0 {
			wctx, waitCancel = context.WithTimeout(ctx, *waitTimeout)
		} else {
			wctx, waitCancel = context.WithCancel(ctx)
		}
		defer waitCancel()
		waitCh = make(chan TurnEndEvent, 4)
		waitErrCh = make(chan error, 1)
		q := url.Values{"types": {"turn_end"}}
		if targetChat != "" {
			q.Set("chat", targetChat)
		}
		go func() {
			err := c.Events(wctx, q, func(ev Event) error {
				if ev.Event != "turn_end" {
					return nil
				}
				var te TurnEndEvent
				if json.Unmarshal(ev.Data, &te) == nil {
					select {
					case waitCh <- te:
					default:
					}
				}
				return nil
			})
			waitErrCh <- err
		}()
	}

	body := map[string]any{
		"chat":      targetChat,
		"text":      text,
		"mode":      *mode,
		"workspace": workspace,
		"noFolder":  *noFolder,
	}
	var reply struct {
		Chat string `json:"chat"`
	}
	if err := c.Do(ctx, http.MethodPost, "/api/send", body, &reply); err != nil {
		return failCLI(opts, err)
	}
	if *openWin && reply.Chat != "" {
		focus := true
		_ = c.Do(ctx, http.MethodPost, "/api/ipc/open", OpenRequest{Chat: reply.Chat, Focus: &focus}, nil)
	}
	if !*waitDone {
		if opts.jsonOut {
			return writeJSON(opts.stdout, reply)
		}
		fmt.Fprintln(opts.stdout, reply.Chat)
		return 0
	}

	// Wait for the matching turn_end event for reply.Chat.
	for {
		select {
		case te := <-waitCh:
			if reply.Chat != "" && te.Chat != reply.Chat {
				continue
			}
			waitCancel()
			if opts.jsonOut {
				writeJSON(opts.stdout, te)
			} else if te.LastMessage != "" {
				fmt.Fprintln(opts.stdout, te.LastMessage)
			}
			return turnEndExitCode(te)
		case err := <-waitErrCh:
			if err != nil {
				return failCLI(opts, err)
			}
			return failCLI(opts, errors.New("event stream closed before turn ended"))
		case <-ctx.Done():
			return 130
		}
	}
}

func runStop(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	fs := newFlagSet("stop", &opts)
	if parseFlags(fs, args) != nil {
		return 2
	}
	id := ""
	if fs.NArg() > 0 {
		id = fs.Arg(0)
	} else {
		st, err := c.Status(ctx)
		if err != nil {
			return failCLI(opts, err)
		}
		if st.ActiveChat != nil {
			id = st.ActiveChat.ID
		} else if len(st.RunningChats) == 1 {
			id = st.RunningChats[0].ID
		} else {
			return failCLI(opts, errors.New("no active chat; pass a chat ID"))
		}
	}
	var reply map[string]any
	if err := c.Do(ctx, http.MethodPost, "/api/stop", map[string]string{"chat": id}, &reply); err != nil {
		return failCLI(opts, err)
	}
	if opts.jsonOut {
		return writeJSON(opts.stdout, reply)
	}
	return 0
}

func runRename(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	fs := newFlagSet("rename", &opts)
	if parseFlags(fs, args) != nil || fs.NArg() < 2 {
		fmt.Fprintln(opts.stderr, "Usage: 1loop ctl rename <chat-id> <title>")
		return 2
	}
	id := fs.Arg(0)
	title := strings.Join(fs.Args()[1:], " ")
	var reply map[string]any
	if err := c.Do(ctx, http.MethodPost, "/api/chats/"+url.PathEscape(id)+"/rename", map[string]string{"title": title}, &reply); err != nil {
		return failCLI(opts, err)
	}
	if opts.jsonOut {
		return writeJSON(opts.stdout, reply)
	}
	return 0
}

func runDelete(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	fs := newFlagSet("delete", &opts)
	if parseFlags(fs, args) != nil || fs.NArg() < 1 {
		fmt.Fprintln(opts.stderr, "Usage: 1loop ctl delete <chat-id>")
		return 2
	}
	id := fs.Arg(0)
	var reply map[string]any
	if err := c.Do(ctx, http.MethodPost, "/api/chats/"+url.PathEscape(id)+"/delete", map[string]any{}, &reply); err != nil {
		return failCLI(opts, err)
	}
	if opts.jsonOut {
		return writeJSON(opts.stdout, reply)
	}
	return 0
}

func runModel(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	fs := newFlagSet("model", &opts)
	chatID := fs.String("chat", "", "Chat ID (defaults to active chat)")
	effort := fs.String("effort", "", "Reasoning effort")
	if parseFlags(fs, args) != nil {
		return 2
	}
	if fs.NArg() == 0 && *effort == "" {
		st, err := c.Status(ctx)
		if err != nil {
			return failCLI(opts, err)
		}
		if opts.jsonOut {
			return writeJSON(opts.stdout, st.ActiveChat)
		}
		if st.ActiveChat != nil {
			fmt.Fprintf(opts.stdout, "%s %s\n", st.ActiveChat.Model, st.ActiveChat.Effort)
		}
		return 0
	}
	label := strings.Join(fs.Args(), " ")
	var reply map[string]any
	if err := c.Do(ctx, http.MethodPost, "/api/model", map[string]string{
		"chat":   *chatID,
		"label":  label,
		"effort": *effort,
	}, &reply); err != nil {
		return failCLI(opts, err)
	}
	if opts.jsonOut {
		return writeJSON(opts.stdout, reply)
	}
	return 0
}

func runMode(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	fs := newFlagSet("mode", &opts)
	if parseFlags(fs, args) != nil {
		return 2
	}
	if fs.NArg() == 0 {
		st, err := c.Status(ctx)
		if err != nil {
			return failCLI(opts, err)
		}
		if opts.jsonOut {
			return writeJSON(opts.stdout, map[string]string{"mode": st.ApprovalMode})
		}
		fmt.Fprintln(opts.stdout, st.ApprovalMode)
		return 0
	}
	mode := fs.Arg(0)
	var reply map[string]any
	if err := c.Do(ctx, http.MethodPost, "/api/approval-mode", map[string]string{"mode": mode}, &reply); err != nil {
		return failCLI(opts, err)
	}
	if opts.jsonOut {
		return writeJSON(opts.stdout, reply)
	}
	return 0
}

func runApprove(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	fs := newFlagSet("approve", &opts)
	deny := fs.Bool("deny", false, "Deny instead of allow")
	note := fs.String("note", "", "Optional note sent back to the model")
	if parseFlags(fs, args) != nil || fs.NArg() < 1 {
		fmt.Fprintln(opts.stderr, "Usage: 1loop ctl approve [--deny] [--note <text>] <approval-id>")
		return 2
	}
	var reply map[string]any
	if err := c.Do(ctx, http.MethodPost, "/api/approve", map[string]any{
		"id":    fs.Arg(0),
		"allow": !*deny,
		"note":  *note,
	}, &reply); err != nil {
		return failCLI(opts, err)
	}
	if opts.jsonOut {
		return writeJSON(opts.stdout, reply)
	}
	return 0
}

func runAnswer(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	fs := newFlagSet("answer", &opts)
	rawAnswers := fs.String("answers", "", "JSON object of question-id -> answer")
	var pairs stringListFlag
	fs.Var(&pairs, "set", "Answer as key=value (repeatable)")
	if parseFlags(fs, args) != nil || fs.NArg() < 1 {
		fmt.Fprintln(opts.stderr, "Usage: 1loop ctl answer [--set k=v | --answers '{...}'] <question-id>")
		return 2
	}
	answers := map[string]string{}
	if *rawAnswers != "" {
		if err := json.Unmarshal([]byte(*rawAnswers), &answers); err != nil {
			return failCLI(opts, fmt.Errorf("invalid --answers JSON: %w", err))
		}
	}
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		if !ok {
			return failCLI(opts, fmt.Errorf("invalid --set %q: want key=value", p))
		}
		answers[k] = v
	}
	var reply map[string]any
	if err := c.Do(ctx, http.MethodPost, "/api/answer", map[string]any{
		"id":      fs.Arg(0),
		"answers": answers,
	}, &reply); err != nil {
		return failCLI(opts, err)
	}
	if opts.jsonOut {
		return writeJSON(opts.stdout, reply)
	}
	return 0
}

func runLoopy(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	if len(args) == 0 {
		args = []string{"status"}
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "open":
		focus := true
		var reply OpenReply
		if err := c.Do(ctx, http.MethodPost, "/api/ipc/open", OpenRequest{Loopy: true, Focus: &focus}, &reply); err != nil {
			return failCLI(opts, err)
		}
		if opts.jsonOut {
			return writeJSON(opts.stdout, reply)
		}
		return 0
	case "status":
		fs := newFlagSet("loopy status", &opts)
		if parseFlags(fs, rest) != nil {
			return 2
		}
		var raw map[string]any
		if err := c.Do(ctx, http.MethodGet, "/api/loopy", nil, &raw); err != nil {
			return failCLI(opts, err)
		}
		if opts.jsonOut {
			return writeJSON(opts.stdout, raw)
		}
		return writeJSON(opts.stdout, raw)
	case "send":
		fs := newFlagSet("loopy send", &opts)
		if parseFlags(fs, rest) != nil {
			return 2
		}
		text := strings.TrimSpace(strings.Join(fs.Args(), " "))
		if text == "-" || (text == "" && opts.stdin != nil && !isTerminal(opts.stdin)) {
			data, err := io.ReadAll(opts.stdin)
			if err != nil {
				return failCLI(opts, err)
			}
			text = strings.TrimSpace(string(data))
		}
		if text == "" {
			fmt.Fprintln(opts.stderr, "Usage: 1loop ctl loopy send <message>")
			return 2
		}
		var reply map[string]any
		if err := c.Do(ctx, http.MethodPost, "/api/loopy/send", map[string]string{"text": text}, &reply); err != nil {
			return failCLI(opts, err)
		}
		if opts.jsonOut {
			return writeJSON(opts.stdout, reply)
		}
		return 0
	case "stop":
		fs := newFlagSet("loopy stop", &opts)
		if parseFlags(fs, rest) != nil {
			return 2
		}
		var reply map[string]any
		if err := c.Do(ctx, http.MethodPost, "/api/loopy/stop", map[string]any{}, &reply); err != nil {
			return failCLI(opts, err)
		}
		if opts.jsonOut {
			return writeJSON(opts.stdout, reply)
		}
		return 0
	case "messages":
		fs := newFlagSet("loopy messages", &opts)
		last := fs.Int("last", 10, "Number of recent messages")
		if parseFlags(fs, rest) != nil {
			return 2
		}
		path := fmt.Sprintf("/api/loopy/messages?limit=%d", *last)
		var raw any
		if err := c.Do(ctx, http.MethodGet, path, nil, &raw); err != nil {
			return failCLI(opts, err)
		}
		return writeJSON(opts.stdout, raw)
	default:
		fmt.Fprintf(opts.stderr, "1loop ctl loopy: unknown subcommand %q (want status, open, send, stop, messages)\n", sub)
		return 2
	}
}

func runWait(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	fs := newFlagSet("wait", &opts)
	timeout := fs.Duration("timeout", 0, "Maximum time to wait (0 = no limit)")
	textOnly := fs.Bool("text", false, "Print the final assistant message")
	if parseFlags(fs, args) != nil {
		return 2
	}
	id := ""
	if fs.NArg() > 0 {
		id = fs.Arg(0)
	} else {
		st, err := c.Status(ctx)
		if err != nil {
			return failCLI(opts, err)
		}
		if st.ActiveChat != nil {
			id = st.ActiveChat.ID
		} else if len(st.RunningChats) == 1 {
			id = st.RunningChats[0].ID
		} else {
			return failCLI(opts, errors.New("no active chat; pass a chat ID"))
		}
	}
	wctx := ctx
	var cancel context.CancelFunc
	if *timeout > 0 {
		wctx, cancel = context.WithTimeout(ctx, *timeout)
	} else {
		wctx, cancel = context.WithCancel(ctx)
	}
	defer cancel()

	// Subscribe BEFORE checking current state so a turn ending in between is
	// never missed.
	doneCh := make(chan TurnEndEvent, 1)
	errCh := make(chan error, 1)
	q := url.Values{"chat": {id}, "types": {"turn_end"}}
	go func() {
		err := c.Events(wctx, q, func(ev Event) error {
			if ev.Event != "turn_end" {
				return nil
			}
			var te TurnEndEvent
			if json.Unmarshal(ev.Data, &te) == nil && te.Chat == id {
				select {
				case doneCh <- te:
				default:
				}
				return errStopStream
			}
			return nil
		})
		errCh <- err
	}()

	// Check whether the chat is already idle right now.
	var chatResp struct {
		Chat struct {
			ID        string `json:"id"`
			Title     string `json:"title"`
			Workspace string `json:"workspace"`
			Running   bool   `json:"running"`
			Failed    bool   `json:"failed"`
		} `json:"chat"`
		Items []struct {
			Kind string `json:"kind"`
			Text string `json:"text"`
		} `json:"items"`
	}
	if err := c.Do(ctx, http.MethodGet, "/api/chats/"+url.PathEscape(id)+"?limit=5", nil, &chatResp); err != nil {
		return failCLI(opts, err)
	}
	if !chatResp.Chat.Running {
		cancel()
		te := TurnEndEvent{
			Chat:      chatResp.Chat.ID,
			Title:     chatResp.Chat.Title,
			Workspace: chatResp.Chat.Workspace,
			Ended:     "done",
		}
		if chatResp.Chat.Failed {
			te.Ended = "failed"
		}
		for i := len(chatResp.Items) - 1; i >= 0; i-- {
			if (chatResp.Items[i].Kind == "assistant" || chatResp.Items[i].Kind == "error") && strings.TrimSpace(chatResp.Items[i].Text) != "" {
				te.LastMessage = chatResp.Items[i].Text
				break
			}
		}
		if opts.jsonOut {
			writeJSON(opts.stdout, te)
		} else if *textOnly && te.LastMessage != "" {
			fmt.Fprintln(opts.stdout, te.LastMessage)
		}
		return turnEndExitCode(te)
	}

	select {
	case te := <-doneCh:
		if opts.jsonOut {
			writeJSON(opts.stdout, te)
		} else if *textOnly && te.LastMessage != "" {
			fmt.Fprintln(opts.stdout, te.LastMessage)
		}
		return turnEndExitCode(te)
	case err := <-errCh:
		if err != nil {
			return failCLI(opts, err)
		}
		return failCLI(opts, errors.New("event stream ended"))
	case <-wctx.Done():
		if errors.Is(wctx.Err(), context.DeadlineExceeded) {
			return failCLI(opts, errors.New("timed out waiting for turn to end"))
		}
		return 130
	}
}

func runEvents(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	fs := newFlagSet("events", &opts)
	chatID := fs.String("chat", "", "Only events for this chat ID")
	types := fs.String("types", "", "Comma-separated event types (e.g. turn_start,turn_end,approval,meta,item,loopy)")
	if parseFlags(fs, args) != nil {
		return 2
	}
	q := url.Values{}
	if *chatID != "" {
		q.Set("chat", *chatID)
	}
	if *types != "" {
		q.Set("types", *types)
	}
	enc := json.NewEncoder(opts.stdout)
	err := c.Events(ctx, q, func(ev Event) error {
		return enc.Encode(ev)
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		return failCLI(opts, err)
	}
	return 0
}

func runAPI(ctx context.Context, c *Client, args []string, opts cliOptions) int {
	fs := newFlagSet("api", &opts)
	if parseFlags(fs, args) != nil || fs.NArg() < 2 {
		fmt.Fprintln(opts.stderr, "Usage: 1loop ctl api <METHOD> <path> [json-body]")
		return 2
	}
	method := strings.ToUpper(fs.Arg(0))
	path := fs.Arg(1)
	var body any
	if fs.NArg() >= 3 {
		raw := fs.Arg(2)
		if raw == "-" && opts.stdin != nil {
			data, err := io.ReadAll(opts.stdin)
			if err != nil {
				return failCLI(opts, err)
			}
			body = data
		} else {
			body = raw
		}
	}
	data, err := c.DoRaw(ctx, method, path, body)
	if err != nil {
		return failCLI(opts, err)
	}
	if opts.jsonOut {
		var pretty any
		if json.Unmarshal(data, &pretty) == nil {
			return writeJSON(opts.stdout, pretty)
		}
	}
	opts.stdout.Write(data)
	if len(data) > 0 && data[len(data)-1] != '\n' {
		fmt.Fprintln(opts.stdout)
	}
	return 0
}

func turnEndExitCode(te TurnEndEvent) int {
	switch te.Ended {
	case "stopped":
		return 2
	case "failed":
		return 1
	default:
		return 0
	}
}

func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }
func (s *stringListFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}
