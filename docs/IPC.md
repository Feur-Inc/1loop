# Local IPC & `1loop ctl`

1loop exposes a local inter-process communication interface while the desktop app is running, so other applications, editor plugins, and shell scripts can drive 1loop, read chat state, and react to live events.

## Discovery & authentication

On startup, 1loop opens a private Unix domain socket (`ipc.sock`, mode `0600`) in its config directory (falling back to `$XDG_RUNTIME_DIR` or a private temp folder if the path exceeds 100 bytes, or `127.0.0.1:<port>` on systems without `AF_UNIX`), generates a fresh per-session 256-bit bearer token, and atomically writes `ipc.json` (mode `0600`) next to `state.json`:

- Linux: `~/.config/1loop/ipc.json`
- macOS: `~/Library/Application Support/1loop/ipc.json`
- Windows: `%AppData%\1loop\ipc.json`

Override the path with `ONELOOP_IPC=/path/to/ipc.json` (or `--ipc` in `1loop ctl`).

```json
{
  "version": 1,
  "pid": 12345,
  "network": "unix",
  "address": "/home/user/.config/1loop/ipc.sock",
  "token": "<64-hex-chars>"
}
```

Every HTTP request must include `Authorization: Bearer <token>`. When 1loop exits cleanly, it removes both `ipc.sock` and `ipc.json`. Local IPC works even when the LAN phone remote is turned off in Settings.

## CLI wrapper: `1loop ctl`

`1loop ctl` connects directly to the running instance without initializing the GUI, so it runs quickly from terminals, scripts, editors, and SSH sessions.

### Global flags

- `-j`, `--json` — machine-readable JSON output
- `--ipc <path>` — path to `ipc.json` (defaults to `$ONELOOP_IPC` or the config directory)
- `--timeout <duration>` — per-request timeout (default `15s`)

### Commands

```sh
# Status & window control
1loop ctl status [--json]
1loop ctl show [--chat <id>]
1loop ctl open [path] [--chat <id>] [--new] [--loopy] [--no-focus]
1loop ctl endpoint [--token]

# Projects & chats
1loop ctl projects [add <path>]
1loop ctl chats [--project <path>] [--running] [--limit <n>]
1loop ctl chat [id] [--last <n>] [--all] [--text]
1loop ctl rename <id> <title>
1loop ctl delete <id>

# Sending, steering & stopping
1loop ctl send [--chat <id>] [--project <path>] [--new] [--no-folder] \
               [--mode send|queue|steer] [--open] [--wait] [--wait-timeout <dur>] <message...>
echo "Fix the failing test" | 1loop ctl send --project . --wait
1loop ctl stop [chat-id]

# Model, approval mode, approvals & questions
1loop ctl model [label] [--chat <id>] [--effort <level>]
1loop ctl mode [approval|auto|yolo]
1loop ctl approve <id> [--deny] [--note <text>]
1loop ctl answer <id> [--set key=value ...] [--answers '{"q1":"yes"}']

# Loopy
1loop ctl loopy [status | open | send <msg...> | stop | messages [--last <n>]]

# Waiting & live events
1loop ctl wait [chat-id] [--timeout <dur>] [--text]
1loop ctl events [--chat <id>] [--types turn_start,turn_end,approval,meta,item,loopy]

# Raw API access (any route from the IPC HTTP API)
1loop ctl api GET /api/ipc/status
```

Exit codes for `wait` and `send --wait`:
- `0` — turn finished (`done`)
- `2` — turn was stopped by the user (`stopped`)
- `1` — turn failed, timed out, or request error

## HTTP & SSE API

The IPC server mounts:
- All desktop/phone API routes (`GET /api/state`, `GET /api/chats/{id}`, `POST /api/send`, `POST /api/stop`, `POST /api/approve`, `POST /api/answer`, `GET /api/loopy`, `POST /api/loopy/send`, `GET /api/events`, etc.).
- Desktop-specific IPC routes:
  - `GET /api/ipc/status` — active window/chat, running chats, pending approvals/questions, Loopy state
  - `POST /api/ipc/window/show` — `{chat?}` bring the window to front
  - `POST /api/ipc/open` — `{workspace?, chat?, new_chat?, loopy?, focus?}` open a project, chat, or Loopy
  - `GET /api/ipc/events` — SSE stream supporting `?chat=<id>` and `?types=<csv>` filters, including `turn_start`, `turn_end`, `approval`, `meta`, `item`, `chats`, `projects`, `settings`, `loopy`, `loopy_notice`

### Example with `curl`

```sh
eval "$(1loop ctl endpoint --token --json | jq -r '"SOCK=\(.address) TOKEN=\(.token)"')"
curl --unix-socket "$SOCK" -H "Authorization: Bearer $TOKEN" http://1loop.local/api/ipc/status
```
