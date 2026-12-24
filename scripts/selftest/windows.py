# SPDX-License-Identifier: MPL-2.0
"""1loop on a Windows PC with OpenSSH and a user signed in on its screen.
Everything goes in a new folder of that PC; agent.ps1, started in the desktop
session, is reached through an SSH tunnel, as the fake model is from there."""
import base64, io, json, os, pathlib, shlex, socket, subprocess, time
from PIL import Image

HERE = pathlib.Path(__file__).resolve().parent
VK = {"Enter": 13, "Escape": 27, "Up": 38, "Down": 40, "Ctrl": 17, "Shift": 16, "Alt": 18}
AGENT = 18702


class Machine:
    name, windows = "windows", True
    model_host = "127.0.0.1"

    def __init__(self, options, work, port):
        self.exe, self.out, self.port, self.host = pathlib.Path(options.windows_app), work, port, options.windows
        self.stamp = "selftest-" + time.strftime("%m%d%H%M%S")
        self.task = "1loop-" + self.stamp
        self.tunnel = None
        self.ssh_options = ["-o", "LogLevel=ERROR", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=10", *shlex.split(os.environ.get("SELFTEST_SSH_OPTIONS", ""))]
        self.wrap = ["sshpass", "-e"] if os.environ.get("SSHPASS") else []
        # The user's own folder: C:\\Windows\\Temp is closed to the desktop session.
        self.root = (options.windows_dir or self.ssh("$env:LOCALAPPDATA").strip() + "\\Temp") + "\\" + self.stamp

    def path(self, *parts): return "\\".join([self.root, *("\\".join(parts).split("/"))])

    def ssh(self, script, timeout=90):
        code = base64.b64encode(("$ProgressPreference='SilentlyContinue';[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false);" + script).encode("utf-16-le")).decode()
        r = subprocess.run([*self.wrap, "ssh", *self.ssh_options, self.host, f"powershell -NoProfile -NonInteractive -EncodedCommand {code}"], capture_output=True, text=True, errors="replace", timeout=timeout)
        if r.returncode: raise RuntimeError(f"on Windows: {(r.stdout + r.stderr).strip()[-400:]}")
        return r.stdout

    def put(self, source, path):
        subprocess.run([*self.wrap, "scp", *self.ssh_options, str(source), f"{self.host}:{self.path(path)}".replace("\\", "/")], check=True, capture_output=True, timeout=300)

    def open(self):
        self.ssh("; ".join(f"New-Item -ItemType Directory -Force '{self.path(d)}' | Out-Null" for d in ("cfg/1loop", "cache", "proj")))
        self.put(self.exe, "1loop.exe"); self.put(HERE / "agent.ps1", "agent.ps1")
        self.tunnel = subprocess.Popen([*self.wrap, "ssh", *self.ssh_options, "-N", "-o", "ExitOnForwardFailure=yes", "-L", f"{AGENT}:127.0.0.1:{AGENT}", "-R", f"{self.port}:127.0.0.1:{self.port}", self.host])
        self.ssh(f"""$a = New-ScheduledTaskAction -Execute powershell.exe -Argument '-NoProfile -STA -WindowStyle Hidden -ExecutionPolicy Bypass -File "{self.path('agent.ps1')}" {AGENT} "{self.path('1loop.exe')}"'
            Register-ScheduledTask -TaskName '{self.task}' -Action $a -Principal (New-ScheduledTaskPrincipal -UserId $env:USERNAME -LogonType Interactive) -Settings (New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries) | Out-Null
            Start-ScheduledTask -TaskName '{self.task}'""")
        end = time.time() + 60
        while True:
            try: self.do("ping"); return
            except (OSError, ValueError):
                if time.time() > end: raise RuntimeError("the agent does not answer: is a user signed in on the PC's screen?")
                time.sleep(1)

    def do(self, what, **args):
        with socket.create_connection(("127.0.0.1", AGENT), 15) as s:
            s.settimeout(60); s.sendall((json.dumps({"do": what, **args}) + "\n").encode()); data = b""
            while not data.endswith(b"\n"):
                part = s.recv(1 << 20)
                if not part: break
                data += part
        answer = json.loads(data)
        if not answer.pop("ok"): raise RuntimeError(f"{what}: {answer.get('error')}")
        return answer

    def write(self, path, data):
        file = self.out / "to-windows"; file.write_bytes(data)
        folder = self.path(path).rsplit("\\", 1)[0]
        if folder not in getattr(self, "made", set()):
            self.ssh(f"New-Item -ItemType Directory -Force '{folder}' | Out-Null"); self.made = getattr(self, "made", set()) | {folder}
        self.put(file, path); file.unlink()

    def read(self, path):
        data = self.do("read", path=self.path(path)).get("data")
        return None if data is None else base64.b64decode(data)

    def launch(self, how):
        return self.do(how, dir=self.root, log=self.path(f"app-{time.time_ns()}.log"), env={"APPDATA": self.path("cfg"), "LOCALAPPDATA": self.path("cache"), "ONELOOP_UPDATE_URL": "http://127.0.0.1:9/none"})

    def start(self): self.launch("start")
    def second(self): return self.launch("second")["ended"]
    def running(self): return self.do("window")["running"]
    def window(self): return self.do("window")["handle"] or None
    def size(self): w = self.do("window"); return (w["w"], w["h"]) if w["handle"] and not w["iconic"] else None
    def resize(self, w, h): self.do("show", how=9); self.do("move", x=60, y=20, w=w, h=h); time.sleep(1.5)
    def focus(self): self.do("show", how=9); time.sleep(.4)
    def minimize(self): self.do("show", how=6); time.sleep(.6)
    def restore(self): self.do("show", how=9); time.sleep(1)
    def click(self, x, y, button=1, count=1): self.do("click", x=x, y=y, button=button, count=count); time.sleep(.5)
    def key(self, chord): self.do("keys", vk=[VK.get(k) or (ord(k) if k.isdigit() or k.isupper() else k) for k in chord.split("+")]); time.sleep(.4)
    def type(self, text): self.do("type", text=text); time.sleep(.4)
    def copied(self): return self.do("copied")["text"].replace("\r\n", "\n")
    def copy_picture(self, png): self.do("picture", png=base64.b64encode(png).decode())
    def shot(self, screen=False): return Image.open(io.BytesIO(base64.b64decode(self.do("screen" if screen else "shot")["png"]))).convert("RGB")
    def children(self, text): return [l for l in self.do("children", text=text)["lines"] or []]
    def consoles(self): return self.do("windows", classes="ConsoleWindowClass,CASCADIA_HOSTING_WINDOW_CLASS")["titles"] or []
    def dialogs(self): return self.do("windows", classes="#32770")["titles"] or []
    def app_log(self): return self.ssh(f"Get-Content '{self.path('app-*.log')}' -Raw -Encoding UTF8")
    def ended(self, timeout): return 0 if self.do("ended", timeout=timeout)["ended"] else None

    def close(self):
        try: self.do("bye")
        except Exception: pass
        try:
            # Only what this run made: its task and its folder.
            self.ssh(f"Unregister-ScheduledTask -TaskName '{self.task}' -Confirm:$false -EA 0; Start-Sleep 2; if ('{self.stamp}' -like 'selftest-*' -and (Test-Path -LiteralPath '{self.root}')) {{ Remove-Item -LiteralPath '{self.root}' -Recurse -Force }}")
        finally:
            if self.tunnel: self.tunnel.terminate(); self.tunnel.wait(5)
