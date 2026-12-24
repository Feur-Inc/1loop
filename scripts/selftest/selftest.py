#!/usr/bin/env python3
# SPDX-License-Identifier: MPL-2.0
"""1loop's self-test: starts the real app, uses it with the mouse and the
keyboard against a fake model, and checks what it really did (files, answers,
saved state, processes), on Linux and on Windows.

  scripts/selftest/run.sh --linux-app bin/linux/1loop
  scripts/selftest/run.sh --windows-app 1loop.exe --windows user@pc [CHECK...]

Each check is PASS, FAIL or SKIP; the exit code is 1 when one failed. The
captures and results.json are in --out. See README.md beside this file."""
import argparse, contextlib, io, json, pathlib, random, re, sqlite3, sys, tempfile, time, traceback
from PIL import Image, ImageChops, ImageStat

import linux, windows
from model import Model

PORT = 18701
STOP = (1039, 712)  # the Stop button, in a window of 1180x760
ATTACH = ((375, 672), (228, 576))  # the composer's +, then Attach files…
CHECKS = []


class Skip(Exception): pass


def check(function):
    CHECKS.append(function); return function


def ensure(ok, what):
    if not ok: raise AssertionError(what)


def tool_shell(command, **more):
    return "shell", {"command": command, "workdir": None, "max_output_tokens": None, "timeout_ms": 60000, "run_in_background": None, "escalate": None, "justification": None, **more}


class Test:
    """What a check uses: the machine's hands, and what 1loop did."""

    def __init__(self, machine, model, out):
        self.m, self.model, self.out, self.shots = machine, model, out, 0
        self.windows = machine.windows

    def wait(self, test, what, timeout=30):
        end = time.time() + timeout
        while time.time() < end:
            value = test()
            if value: return value
            time.sleep(.25)
        raise AssertionError(f"after {timeout} s, still not: {what}")

    def shot(self, name, screen=False):
        image = self.m.shot(screen); self.shots += 1
        image.save(self.out / f"{self.m.name}-{self.shots:02}-{name}.png")
        ensure(max(ImageStat.Stat(image).stddev) > 3, f"the window is blank ({name})")
        return image

    def changed(self, before, after):
        """The part of the window, 0 to 1, that is not the same."""
        if before.size != after.size: return 1
        mask = ImageChops.difference(before, after).convert("L").point(lambda v: 255 if v > 24 else 0)
        return ImageStat.Stat(mask).mean[0] / 255

    def send(self, name, steps, text="", keep=False):
        """Sends a message whose turn plays steps."""
        self.model.scripts[name] = steps
        self.m.focus()
        if not keep: self.m.key("Ctrl+N")
        self.m.key("Ctrl+L"); self.m.type(f"{text}[check:{name}]"); self.m.key("Enter")
        self.wait(lambda: self.model.sent(name), "the model is asked")

    def done(self, name, answer, timeout=40):
        """Waits for the turn's last answer, saved; returns what the tools said."""
        self.wait(lambda: any(i.get("text", "").strip() == answer for c in self.state().get("chats") or [] for i in c.get("items") or []), f"the answer {answer!r} is saved", timeout)
        return self.model.results(name)

    def run(self, name, steps, text="", timeout=40):
        answer = f"finished {name}"
        self.send(name, [*steps, answer], text)
        return self.done(name, answer, timeout)

    def state(self):
        """The saved settings and chats: 1loop.db's, or state.json's before it."""
        for _ in range(5):
            try:
                with self.database() as db:
                    if not db: return json.loads(self.m.read("cfg/1loop/state.json") or b"{}")
                    saved = {name: json.loads(value) for name, value in db.execute("SELECT name, value FROM documents WHERE document = 'settings'")}
                    chats = {row: {"id": chat, "items": []} for row, chat in db.execute("SELECT id, chat FROM chats")}
                    for row, value in db.execute("SELECT chat, value FROM chat_rows WHERE list = 'items' ORDER BY chat, position"): chats[row]["items"].append(json.loads(value))
                    return {**saved, "chats": list(chats.values())}
            except (ValueError, KeyError, sqlite3.Error): time.sleep(.2)  # being written
        return {}

    def set(self, name, value):
        """Changes a saved setting while 1loop is closed."""
        with self.database() as db:
            if db:
                db.execute("INSERT OR REPLACE INTO documents VALUES ('settings', ?, ?)", (name, json.dumps(value))); db.commit()
                db.execute("PRAGMA journal_mode = DELETE")  # all of it in the one file sent back
                data = pathlib.Path(db.execute("PRAGMA database_list").fetchone()[2]).read_bytes()
        if db: self.m.write("cfg/1loop/1loop.db", data)
        else: self.m.write("cfg/1loop/state.json", json.dumps({**self.state(), name: value}).encode())

    @contextlib.contextmanager
    def database(self):
        """A copy of 1loop's database, with what is only in its journal yet; None before there is one."""
        with tempfile.TemporaryDirectory() as folder:
            file = pathlib.Path(folder, "1loop.db")
            for end in ("-wal", ""):
                data = self.m.read("cfg/1loop/1loop.db" + end)
                if data: pathlib.Path(f"{file}{end}").write_bytes(data)
            if not file.exists(): yield None; return
            with contextlib.closing(sqlite3.connect(file)) as db: yield db


# ---- the checks, in order: they share one running 1loop -----------------

@check
def window(t):
    """The window opens, draws, and 1loop is alone in it."""
    t.shot("start"); ensure(t.m.running(), "1loop ended by itself")


@check
def chat(t):
    """A typed message, accents included, reaches the model; its answer is saved."""
    t.run("chat", [], "héllo çà €uro ")
    ensure("héllo çà €uro" in json.dumps(t.model.sent("chat"), ensure_ascii=False), f"the text reached the model changed: {t.model.sent('chat')[0]['content']!r}")
    t.shot("chat")


@check
def shell(t):
    """Commands run in the project, with their output, accents and exit code."""
    out = t.run("shell", [tool_shell("Write-Output 'été ✓ 日本'; (Get-Location).Path" if t.windows else "echo 'été ✓ 日本'; pwd"), tool_shell("cmd /c exit 7" if t.windows else "exit 7"),
                          tool_shell("cmd /c echo native; Write-Output (1+1)" if t.windows else "echo native; echo 2")])
    ensure("été ✓ 日本" in out[0], f"accents lost: {out[0][:200]!r}")
    ensure("proj" in out[0], f"not in the project's folder: {out[0][:200]!r}")
    ensure("exit 7 " in out[1], f"the exit code is not told: {out[1][:200]!r}")
    ensure("native" in out[2] and "2" in out[2], f"output lost: {out[2][:200]!r}")


@check
def files(t):
    """Files are read, created, edited and patched; Windows line ends stay."""
    t.m.write("proj/crlf.txt", "one\r\ntwo\r\nthree\r\n".encode()); t.m.write("proj/dossier é/a b.txt", b"spaces\n")
    out = t.run("files", [("read_file", {"path": "dossier é/a b.txt", "offset": None, "limit": None}), ("list_directory", {"path": "."}),
                          ("edit_file", {"path": "new.txt", "old_text": "", "new_text": "créé\n"}), ("edit_file", {"path": "crlf.txt", "old_text": "two", "new_text": "TWO"}),
                          ("apply_patch", {"patch": "*** Begin Patch\n*** Update File: crlf.txt\n@@\n one\n-TWO\n+deux\n three\n*** Add File: sub/added.txt\n+added\n*** End Patch"})])
    ensure("spaces" in out[0], f"read_file: {out[0][:200]!r}"); ensure("crlf.txt" in out[1], f"list_directory: {out[1][:200]!r}")
    ensure(t.m.read("proj/new.txt") == "créé\n".encode(), f"edit_file made {t.m.read('proj/new.txt')!r}: {out[2][:200]!r}")
    ensure(t.m.read("proj/crlf.txt") == b"one\r\ndeux\r\nthree\r\n", f"the edited file is {t.m.read('proj/crlf.txt')!r}: {out[3][:150]!r} {out[4][:150]!r}")
    ensure((t.m.read("proj/sub/added.txt") or b"").strip() == b"added", f"apply_patch: {out[4][:200]!r}")


@check
def search(t):
    """search_files finds text without anything installed."""
    t.m.write("proj/needle.txt", b"a needle here\n")
    out = t.run("search", [("search_files", {"pattern": "needle h", "path": None})])
    ensure("needle.txt" in out[0], f"search_files: {out[0][:300]!r}")


@check
def stop(t):
    """Stop ends the command at once, with its children."""
    mark = f"selftest-{random.randrange(10**9)}"
    t.send("stop", [tool_shell(f"cmd /c \"ping -n 60 127.0.0.1 & echo {mark}\"" if t.windows else f"sh -c 'sleep 60; echo {mark}'"), "not here"])
    t.wait(lambda: t.m.children(mark), "the command runs"); time.sleep(.5); t.m.click(*STOP)
    t.wait(lambda: not t.m.children(mark), "its processes end", 10)
    t.run("after-stop", [])


@check
def stop_key(t):
    """Ctrl+. stops too, typed as this PC's keyboard has it."""
    mark = f"selftest-{random.randrange(10**9)}"
    t.send("stop-key", [tool_shell(f"ping -n 40 127.0.0.1; '{mark}'" if t.windows else f"sleep 40; echo {mark}"), "not here"])
    t.wait(lambda: t.m.children(mark), "the command runs"); time.sleep(.5); t.m.key("Ctrl+.")
    try: t.wait(lambda: not t.m.children(mark), "Ctrl+. stops the command", 8)
    finally: t.m.children(mark) and t.m.click(*STOP)


@check
def terminal(t):
    """A terminal of the side panel runs commands and is drawn."""
    out = t.run("terminal", [("tool_search", {"group": "panel_terminal"}), ("terminal_tabs", {"action": "open", "session_id": "", "cwd": ""}),
                             ("terminal_command", {"session_id": "", "command": "echo été-$(40+2)" if t.windows else "echo été-$((40+2))", "wait_ms": 8000}), ("terminal_screen", {"session_id": ""})])
    t.shot("terminal"); ensure("été-42" in out[2], f"terminal_command: {out[2][:300]!r}")


@check
def browser(t):
    """The side panel's browser opens a page, reads it and runs JavaScript."""
    tab = lambda opened: (re.search(r'"(?:tab_id|id)":\s*"([^"]+)"', opened) or [0, ""])[1]
    page = f"http://{t.m.model_host}:{PORT}/page"
    out = t.run("browser", [("tool_search", {"group": "panel_browser"}), ("browser_tabs", {"action": "open", "tab_id": "", "url": page}),
                            lambda out: ("browser_read", {"tab_id": tab(out[1]), "action": "snapshot", "full_page": False, "after": 0}),
                            lambda out: ("browser_evaluate", {"tab_id": tab(out[1]), "expression": "document.title + (40+2)"})], timeout=90)
    t.shot("browser"); ensure("Selftest page42" in out[3], f"browser: {[o[:200] for o in out[1:]]}")


@check
def background(t):
    """A background command keeps running while the chat goes on."""
    mark = f"selftest-bg-{random.randrange(10**9)}"
    t.run("background", [tool_shell(f"ping -n 90 127.0.0.1 > $null; '{mark}'" if t.windows else f"sleep 90; echo {mark}", run_in_background=True)])
    ensure(t.m.children(mark), "the background command does not run"); t.background = mark


@check
def error(t):
    """A model that breaks shows an error, and the chat goes on."""
    t.send("error", [400]); time.sleep(2); t.shot("error"); t.run("after-error", [])


@check
def clipboard(t):
    """The last answer is copied; a pasted picture is sent."""
    t.run("copy", []); t.m.key("Ctrl+Shift+C"); time.sleep(.5)
    ensure(t.m.copied().strip() == "finished copy", f"copied {t.m.copied()[:100]!r}")
    png = io.BytesIO(); Image.new("RGB", (64, 48), (255, 96, 0)).save(png, "PNG")
    t.m.copy_picture(png.getvalue()); t.m.key("Ctrl+N"); t.m.key("Ctrl+L"); t.m.key("Ctrl+V"); time.sleep(3); t.shot("picture")
    t.model.scripts["picture"] = ["finished picture"]; t.m.type("[check:picture]"); t.m.key("Enter")
    sent = t.wait(lambda: t.model.sent("picture"), "the model is asked"); ensure("image_url" in json.dumps(sent), "the picture is not in the message")


@check
def dialogs(t):
    """Search, Settings, the model picker, the sidebar and split panes open and close."""
    for name, chord, back in (("search", "Ctrl+K", "Escape"), ("settings", "Ctrl+,", "Ctrl+,"), ("models", "Ctrl+M", "Escape"), ("sidebar", "Ctrl+B", "Ctrl+B"), ("split", "Ctrl+Shift+E", "Ctrl+Shift+W")):
        t.m.focus(); time.sleep(.6); before = t.m.shot(); t.m.key(chord); time.sleep(1.2); opened = t.shot(name)
        ensure(t.changed(before, opened) > .01, f"{chord} changes nothing"); t.m.key(back); time.sleep(1.2)
        ensure(t.changed(before, t.m.shot()) < .02, f"{back} does not close {name}")


@check
def picker(t):
    """Attach files opens Explorer's own dialog, and Escape closes it."""
    if not t.windows: raise Skip("Windows only")
    before = len(t.m.dialogs()); t.m.key("Ctrl+N"); time.sleep(1); t.m.click(*ATTACH[0]); time.sleep(1); t.m.click(*ATTACH[1])
    t.wait(lambda: len(t.m.dialogs()) > before, "Explorer's dialog opens", 15); time.sleep(1); t.shot("picker", screen=True)
    t.m.key("Escape"); t.wait(lambda: len(t.m.dialogs()) <= before, "the dialog closes", 10)


@check
def sizes(t):
    """The window is resized, minimised and shown again, still drawn."""
    for w, h in ((1000, 700), (640, 560), (1180, 760)):
        t.m.resize(w, h); size = t.m.size(); ensure(abs(size[0] - w) < 40 and abs(size[1] - h) < 60, f"asked {w}x{h}, got {size}"); t.shot(f"size-{w}")
    small = t.m.size(); t.m.click(small[0] - 68, 24); time.sleep(1.5); large = t.m.size(); t.shot("maximised", screen=True)
    ensure(large[0] > small[0] and large[1] > small[1], f"the title bar's button does not maximise: {large}")
    t.m.click(large[0] - 68, 24); time.sleep(1.5); ensure(abs(t.m.size()[0] - small[0]) < 40, f"nor bring the size back: {t.m.size()}")
    t.m.minimize(); time.sleep(1); t.m.restore(); time.sleep(1); t.shot("restored")


@check
def once(t):
    """Starting 1loop again shows the running one instead of a second."""
    ensure(t.m.second(), "a second 1loop stays open"); ensure(t.m.running(), "the first one ended")


@check
def approvals(t):
    """In Ask mode nothing is written before the user approves, and a refusal writes nothing."""
    quit(t); t.set("approvalMode", "approval"); start(t)
    t.send("approve", [("edit_file", {"path": "asked.txt", "old_text": "", "new_text": "yes\n"}), "finished approve"]); time.sleep(3); t.shot("approval")
    ensure(t.m.read("proj/asked.txt") is None, "written before the approval")
    t.m.key("Ctrl+Enter"); t.done("approve", "finished approve"); ensure(t.m.read("proj/asked.txt") == b"yes\n", "approved, but not written")
    t.send("refuse", [("edit_file", {"path": "refused.txt", "old_text": "", "new_text": "no\n"}), "finished refuse"]); time.sleep(3); t.m.key("Escape"); time.sleep(3); t.shot("refused")
    ensure(t.m.read("proj/refused.txt") is None, "refused, but written")


@check
def restart(t):
    """The Restart shortcut brings 1loop back, with its chats."""
    before = {c["id"] for c in t.state()["chats"]}; old = t.m.window(); t.m.focus(); t.m.key("Ctrl+Shift+R")
    t.wait(lambda: t.m.window() not in (None, old), "a new window", 60); time.sleep(5); t.m.resize(1180, 760); t.m.focus()
    ensure(before <= {c["id"] for c in t.state()["chats"]}, "chats lost"); t.run("after-restart", [])


@check
def consoles(t):
    """No console window appears for the programs 1loop starts (an MCP server here)."""
    if not t.windows: raise Skip("Windows only")
    before = len(t.m.consoles()); quit(t)
    t.m.write("cfg/1loop/extensions/extensions.json", json.dumps({"skills": [], "plugins": [], "mcp": [{"name": "selftest", "type": "stdio", "command": "ping.exe", "args": ["-n", "25", "127.0.0.1"], "enabled": True}]}).encode()); start(t)
    seen, late = [], None
    try:
        t.model.scripts["consoles"] = ["finished consoles"]; t.m.key("Ctrl+N"); t.m.key("Ctrl+L"); t.m.type("[check:consoles]"); t.m.key("Enter")
        end = time.time() + 12
        while time.time() < end and len(seen) <= before: seen = t.m.consoles(); time.sleep(.2)
        if len(seen) > before: t.shot("consoles", screen=True)
        try: t.wait(lambda: t.model.sent("consoles"), "the model is asked", 60)
        except AssertionError as e: late = e
    finally:  # the next checks run without that server, whatever happened
        try: quit(t)
        finally: t.m.write("cfg/1loop/extensions/extensions.json", b"{}")
    start(t)
    ensure(len(seen) <= before, f"a console window is on screen: {seen}")
    if late: raise late


@check
def reopen(t):
    """Quit ends 1loop and what it started; the chats are there again."""
    before = {c["id"] for c in t.state()["chats"]}; quit(t)
    if getattr(t, "background", ""): t.wait(lambda: not t.m.children(t.background), "the background command ends with 1loop", 10)
    start(t); time.sleep(1); after = {c["id"] for c in t.state()["chats"]}
    ensure(before <= after, f"{len(before - after)} chats lost"); t.shot("reopened"); t.run("again", [])


@check
def logs(t):
    """No crash was noted."""
    crash = (t.m.read("cfg/1loop/crash.log") or b"").decode(errors="replace").strip(); ensure(not crash, f"crash.log: {crash[:300]}")
    text = t.m.app_log(); (t.out / f"{t.m.name}-app.log").write_text(text)
    for bad in ("panic:", "fatal error:", "internal error in this turn"): ensure(bad not in text, f"the log holds {bad!r}")


# -------------------------------------------------------------------------

def start(t):
    t.m.start(); t.wait(t.m.window, "the window opens", 90); time.sleep(5); t.m.resize(1180, 760); t.m.focus(); time.sleep(1)


def quit(t):
    t.m.focus(); t.m.key("Ctrl+Q"); ensure(t.m.ended(15) is not None, "Quit does not end 1loop")


def play(machine, model, out, names):
    t, results = Test(machine, model, out), []
    url = f"http://{machine.model_host}:{PORT}/v1"
    try:
        machine.open()
        machine.write("proj/README.md", b"# Selftest\n")
        machine.write("cfg/1loop/state.json", json.dumps({
            "connections": [{"id": "mock", "name": "Selftest", "provider": "vllm", "baseURL": url, "enabled": True, "allModels": True}],
            "config": {"connectionId": "mock", "provider": "vllm", "baseURL": url, "model": "selftest", "workspace": machine.path("proj")},
            "approvalMode": "yolo", "localWorkspace": machine.path("proj"), "claudeOffered": True, "theme": "dark", "remoteEnabled": False, "closeQuits": True}).encode())
        start(t)
        for function in CHECKS:
            if names and function.__name__ not in names and function is not window: continue
            begun, status, detail = time.time(), "PASS", ""
            try: function(t)
            except Skip as e: status, detail = "SKIP", str(e)
            except Exception as e:
                status, detail = "FAIL", str(e) or type(e).__name__
                if not isinstance(e, AssertionError): (out / f"{machine.name}-{function.__name__}.txt").write_text(traceback.format_exc())
                try: t.shot(f"failed-{function.__name__}", screen=True)
                except Exception: pass
                try:
                    if not machine.running(): start(t)
                    else: machine.focus(); machine.key("Escape")
                except Exception: pass
            results.append({"on": machine.name, "check": function.__name__, "what": function.__doc__, "status": status, "detail": detail, "seconds": round(time.time() - begun, 1)})
            print(f"{machine.name:8} {status} {function.__name__:11} {results[-1]['seconds']:5.1f} s  {detail or function.__doc__}", flush=True)
    finally:
        # What was left behind is said; it takes neither the results nor the first error away.
        try: machine.close()
        except Exception as e: print(f"{machine.name}: not cleaned up: {e}", file=sys.stderr, flush=True)
    return results


def main():
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("checks", nargs="*", metavar="CHECK", help="only these: " + ", ".join(f.__name__ for f in CHECKS))
    p.add_argument("--linux-app"); p.add_argument("--windows-app"); p.add_argument("--windows", metavar="USER@PC", help="the PC, through SSH (SSHPASS: its password)")
    p.add_argument("--windows-dir", help="where the run's own folder goes: the user's Temp unless given"); p.add_argument("--out", default="selftest-out")
    options = p.parse_args(); out = pathlib.Path(options.out); out.mkdir(parents=True, exist_ok=True)
    unknown = set(options.checks) - {f.__name__ for f in CHECKS}
    if unknown: p.error("no such check: " + ", ".join(unknown))
    if options.windows_app and not options.windows: p.error("--windows-app needs --windows USER@PC")
    machines = [m for app, m in ((options.linux_app, linux.Machine), (options.windows_app, windows.Machine)) if app]
    if not machines: p.error("give --linux-app or --windows-app")
    model, results = Model(PORT), []
    for machine in machines:
        try: results += play(machine(options, out, PORT), model, out, options.checks)
        except Exception as e: traceback.print_exc(); results.append({"on": machine.name, "check": "start", "status": "FAIL", "detail": str(e)})
    (out / "results.json").write_text(json.dumps(results, indent=1, ensure_ascii=False))
    count = {s: sum(r["status"] == s for r in results) for s in ("PASS", "FAIL", "SKIP")}
    print(f"{count['PASS']} passed, {count['FAIL']} failed, {count['SKIP']} skipped: {out}")
    sys.exit(1 if count["FAIL"] else 0)


if __name__ == "__main__": main()
