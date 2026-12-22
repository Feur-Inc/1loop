# SPDX-License-Identifier: MPL-2.0
"""1loop on a virtual screen of this container (Xvfb, openbox)."""
import os, pathlib, signal, subprocess, time
from PIL import Image

KEYS = {"Enter": "Return", "Escape": "Escape", "Up": "Up", "Down": "Down"}


class Machine:
    name, windows = "linux", False
    model_host = "127.0.0.1"

    def __init__(self, options, work, port):
        self.exe, self.out, self.port = pathlib.Path(options.linux_app).resolve(), work, port
        self.root = work / "linux-profile"
        self.log = work / "linux-app.log"
        self.app = None
        self.started = []

    def path(self, *parts): return str(self.root.joinpath(*parts))

    def open(self):
        for name in ("cfg/1loop", "home", "rt", "proj"): (self.root / name).mkdir(parents=True)
        (self.root / "rt").chmod(0o700)
        self.display = ":77"
        self.started.append(subprocess.Popen(["Xvfb", self.display, "-screen", "0", "1600x900x24", "-noreset"], stderr=subprocess.DEVNULL)); time.sleep(1)
        self.x = {**os.environ, "DISPLAY": self.display}
        if os.environ.get("SELFTEST_KEYBOARD"): subprocess.run(["setxkbmap", os.environ["SELFTEST_KEYBOARD"]], env=self.x, check=True)
        self.started.append(subprocess.Popen(["openbox"], env=self.x, stderr=subprocess.DEVNULL)); time.sleep(.5)

    def write(self, path, data): p = self.root / path; p.parent.mkdir(parents=True, exist_ok=True); p.write_bytes(data)
    def read(self, path):
        try: return (self.root / path).read_bytes()
        except FileNotFoundError: return None

    def start(self):
        r = self.root
        env = {"PATH": os.environ["PATH"], "DISPLAY": self.display, "HOME": str(r / "home"), "XDG_CONFIG_HOME": str(r / "cfg"), "XDG_DATA_HOME": str(r / "data"),
               "XDG_CACHE_HOME": str(r / "cache"), "XDG_RUNTIME_DIR": str(r / "rt"), "XDG_SESSION_TYPE": "x11", "LANG": "C.UTF-8", "ONELOOP_UPDATE_URL": "http://127.0.0.1:9/none"}
        process = subprocess.Popen([str(self.exe), "-dev"], env=env, stdout=open(self.log, "ab"), stderr=subprocess.STDOUT, cwd=r / "home")
        if self.app is None or self.app.poll() is not None: self.app = process
        return process

    def second(self):
        """Starts 1loop again while it runs: does this second one end?"""
        try: return self.start().wait(20) == 0
        except subprocess.TimeoutExpired: return False

    def running(self): return self.app is not None and self.app.poll() is None
    def do(self, *args): return subprocess.run(["xdotool", *map(str, args)], env=self.x, capture_output=True, text=True, timeout=30).stdout.strip()

    def window(self):
        best = None
        for wid in self.do("search", "--onlyvisible", "--pid", self.app.pid).split():
            g = dict(l.split("=") for l in self.do("getwindowgeometry", "--shell", wid).splitlines() if "=" in l)
            if int(g.get("WIDTH", 0)) > 300 and (not best or int(g["WIDTH"]) > best[3]): best = (wid, int(g["X"]), int(g["Y"]), int(g["WIDTH"]), int(g["HEIGHT"]))
        return best

    def size(self): w = self.window(); return w and w[3:]
    def resize(self, w, h): i = self.window()[0]; self.do("windowmove", i, 60, 40); self.do("windowsize", i, w, h); time.sleep(1)
    def focus(self): self.do("windowactivate", "--sync", self.window()[0])
    def minimize(self): self.hidden = self.window()[0]; self.do("windowminimize", self.hidden)
    def restore(self): self.do("windowactivate", "--sync", self.hidden)

    def click(self, x, y, button=1, count=1):
        _, left, top, _, _ = self.window()
        self.do("mousemove", left + x, top + y); time.sleep(.15); self.do("click", "--repeat", count, "--delay", 90, button); time.sleep(.4)

    def key(self, chord):
        *mods, name = chord.split("+")
        names = {",": "comma", ".": "period"}
        if name == "." and os.environ.get("SELFTEST_KEYBOARD") == "fr":  # Shift and the key right of the comma
            for what, code in (("keydown", 37), ("keydown", 50), ("key", 59), ("keyup", 50), ("keyup", 37)): self.do(what, code)
            return time.sleep(.25)
        self.do("key", "--clearmodifiers", "+".join([m.lower() for m in mods] + [KEYS.get(name) or names.get(name) or name.lower()])); time.sleep(.25)

    def type(self, text):
        if text.isascii(): self.do("type", "--delay", 12, text)
        else:  # xdotool loses some of the letters this keyboard lacks
            subprocess.run(["xclip", "-selection", "clipboard"], env=self.x, input=text.encode(), timeout=10, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL); self.key("Ctrl+V")
        time.sleep(.3)

    def copied(self): return subprocess.run(["xclip", "-o", "-selection", "clipboard"], env=self.x, capture_output=True, timeout=10).stdout.decode()

    def copy_picture(self, png):
        self.write("picture.png", png)
        subprocess.run(["xclip", "-selection", "clipboard", "-t", "image/png", "-i", self.path("picture.png")], env=self.x, timeout=10, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

    def shot(self, screen=False):
        file = self.out / "screen.png"
        subprocess.run(["import", "-window", "root", str(file)], env=self.x, check=True, timeout=20)
        image = Image.open(file).convert("RGB"); file.unlink()
        w = self.window()
        return image if screen or not w else image.crop((max(w[1], 0), max(w[2], 0), min(w[1] + w[3], image.width), min(w[2] + w[4], image.height)))

    def children(self, text):
        """Processes whose command line holds text."""
        found = []
        for p in pathlib.Path("/proc").glob("[0-9]*/cmdline"):
            try: line = p.read_bytes().replace(b"\0", b" ").decode(errors="replace")
            except OSError: continue
            if text in line and "selftest.py" not in line: found.append(line)
        return found

    def app_log(self): return self.log.read_text(errors="replace") if self.log.exists() else ""

    def ended(self, timeout):
        try: self.app.wait(timeout); return self.app.returncode
        except subprocess.TimeoutExpired: return None

    def close(self):
        if self.running(): self.app.send_signal(signal.SIGTERM); self.ended(8) is None and self.app.kill()
        for p in reversed(self.started): p.terminate(); p.wait(5)
