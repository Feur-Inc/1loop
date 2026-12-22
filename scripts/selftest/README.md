# Self-test

Starts the real 1loop, uses it with the mouse and the keyboard against a fake
model, and checks what it did: files, saved chats, requests, processes. The
same checks run on Linux (in a container) and on Windows (a PC reached
through SSH). They complete `go test`, which never opens the real window.

```sh
scripts/selftest/run.sh --linux-app bin/linux/1loop
SELFTEST_KEYBOARD=fr scripts/selftest/run.sh --linux-app bin/linux/1loop stop_key
SSHPASS=… scripts/selftest/run.sh --windows-app dist/1loop-VERSION-windows-amd64.exe --windows user@pc
```

Names after the options play only these checks; `--help` lists them. Each is
`PASS`, `FAIL` or `SKIP`, the exit code is 1 when one failed, and
`selftest-out/DATE/` holds the captures, 1loop's log and `results.json`.

It needs Docker here. The Windows PC needs OpenSSH, its host key in
`~/.ssh/known_hosts`, and the same user signed in on its screen (unlocked):
the mouse and the keyboard are really used, so nobody else can work on it
meanwhile. The run makes one folder (`--windows-dir`, the user's Temp by
default) and one scheduled task there, and removes both; the 1loop installed
on that PC and its chats are not touched.

A new check is a function with `@check` in `selftest.py`: `t.run(name, steps)`
sends a message whose answers are `steps`, tool calls or text, and returns
what the tools said.
