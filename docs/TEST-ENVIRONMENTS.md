# Test environments

Machines the agents test on: a PC or a VM over SSH (Windows, Linux, macOS), an
Android device over adb, a Docker container, or anything reached by a command
(`podman exec`, `wsl`, `kubectl exec`…). Several chats share them: one at a
time on each, 1loop keeps the line and cleans up in between.

## Using them

1. **Settings → Tools & extensions → Test environments**: add one, press
   **Test**. A new SSH machine shows its host key, to trust once.
2. **A project's menu → Test environments…**: choose what its agents may use.
   A project starts with none, and an agent never hears of the others.
3. Ask the agent to test something. It asks for its turn with the
   `test_environment` tool and goes on with other work while it waits.
4. Above the message box, the chat shows each environment its agent uses or
   waits for: the time left, or its place in line and who is ahead. **Return**
   takes it back, **Leave** leaves the line. The settings page shows every line.

A paired phone or desktop shows and does the same for a server's chats.

### What can be set

| Setting | For |
|---|---|
| Notes for the agent | What it should know: installed tools, quirks. The agent reads them; it never gets the address nor the password. |
| Time | What a turn lasts unless the agent asks otherwise, and the most it can ask for. |
| Before / after each turn | Commands run on the computer 1loop runs on: start a VM, go back to a snapshot. |
| Run without asking | Skips the chat's approval mode for commands sent to this environment. Off by default. |
| At once (Docker image) | How many containers can run together. |

## Design

`internal/testenv` holds everything that is not an interface: the list, the
line, and one *link* per kind of environment. The desktop and the server each
own a `testenv.Manager` in their data folder.

### A turn

`waiting → preparing → active → cleaning → gone`

- **Request.** One ticket per chat and environment, first come first served.
- **Preparing.** Connect, take the lock (below), run the *before* command,
  clean what an earlier turn could not, make the turn's folder. A machine that
  does not answer fails the ticket after a few tries, and the agent is told.
- **Active.** The agent is told with a message that joins its turn or starts
  one, as when a background task ends, so it works with every connection.
  Commands go through 1loop, which stops them when the turn ends: there is no
  password to give the model and no way to stay on after the end. Something
  that must keep running is started with `run_in_background`; a phone's
  `install`, `uninstall`, `reverse`, `forward` and `logcat` have an `adb` action.
- **Cleaning.** Kill what the turn started, delete its folder, uninstall the
  Android apps it installed, remove its `adb reverse`/`forward`, delete its
  Windows scheduled tasks, or remove its container; then the *after* command.
  What fails is retried, then kept for the next turn's preparation and shown.

### When a turn ends

| Event | What happens |
|---|---|
| The agent returns it, or the user takes it back | Cleaned, next in line |
| Time is up | Same; the agent is warned 5 minutes before. It can renew, but while others wait a turn cannot outlast the environment's limit |
| The agent stopped without returning it | Returned after 3 minutes, unless a command still runs on it |
| Granted but unused for 10 minutes while others wait | Passes to the next |
| The user stops the chat | It leaves every line; what it holds follows the rule above |
| The chat is deleted, the project loses access, the environment is removed | Ended at once, cleaned |

### 1loop closed, crashed, or two of them

Tickets are saved at each change. At the next start a turn that still has time
goes on, one that has not is cleaned, and the line keeps its order.

Two 1loops (a desktop and a server) can share a machine, so the lock is **on
the machine**: a folder, whose creation is atomic, naming its owner, with a
counter the owner increases every 30 seconds. Another 1loop waits, and takes
over only once the counter has not moved for 2 min 30 s by its own clock: the
machines' clocks are never compared. An owner that comes back finds the lock
taken and ends its turn without touching the machine: no cleaning, no *after*
command. The new owner deleted its folder and stopped its programs already; on
Android, the apps it installed stay. A container made for a turn needs no lock.

### Secrets

The password and passphrase are in `test-environments-secrets.json`, readable
by the user only, as the SSH machines' are. They are never sent to a client,
logged, nor given to the model; errors shown to it have the address and the
user name removed (a command there can still read who it runs as).

A new machine's host key is shown once, for the user to trust; a changed one
is refused, as `ssh` does. Keys `ssh` already knows are accepted.

### Adding a kind

Implement `link` (`internal/testenv/link.go`) and add it to `kinds`. Anything
with a POSIX shell only needs `posixLink` and a way to run a command.

`TestRealEnvironments` puts a real machine through everything a turn does.
Name a JSON file with a list of environments as the settings save them, each
with its `password` if it has one:

```sh
ONELOOP_TEST_ENVIRONMENTS=my-machines.json go test -v -run RealEnvironments ./internal/testenv
```
