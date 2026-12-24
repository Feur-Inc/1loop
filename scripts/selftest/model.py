# SPDX-License-Identifier: MPL-2.0
"""A fake OpenAI-compatible model that plays scripts. The last user message
names one as [check:NAME]; each answer in the turn plays its next step: a
string, a (tool, arguments) call, a number (an HTTP error), or a function
making one of them from what the turn's tools answered. Requests are kept, for the checks to read what 1loop really sent."""
import json, re, threading, time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


class Model:
    def __init__(self, port):
        self.scripts, self.requests, self.lock = {}, [], threading.Lock()
        model = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *_): pass

            def send(self, code, kind, body):
                self.send_response(code); self.send_header("Content-Type", kind)
                self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)

            def do_GET(self):
                if self.path.endswith("/models"):
                    self.send(200, "application/json", json.dumps({"object": "list", "data": [{"id": "selftest", "object": "model", "max_model_len": 200000}]}).encode())
                else:
                    self.send(200, "text/html; charset=utf-8", b"<!doctype html><title>Selftest page</title><body style='background:#f60'><h1>Selftest page</h1>")

            def do_POST(self):
                request = json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0))) or b"{}")
                with model.lock: model.requests.append(request)
                answer = model.answer(request.get("messages", []))
                if isinstance(answer, int):
                    return self.send(answer, "application/json", b'{"error":{"message":"selftest: the model broke"}}')
                self.send_response(200); self.send_header("Content-Type", "text/event-stream"); self.end_headers()
                try:
                    self.stream(answer)
                except OSError:
                    pass  # stopped

            def event(self, value):
                self.wfile.write(b"data: " + json.dumps(value).encode() + b"\n\n"); self.wfile.flush()

            def stream(self, answer):
                end = "stop"
                if isinstance(answer, tuple):
                    end = "tool_calls"
                    self.event({"choices": [{"index": 0, "delta": {"role": "assistant", "tool_calls": [{"index": 0, "id": f"c{time.time_ns()}", "type": "function", "function": {"name": answer[0], "arguments": json.dumps(answer[1])}}]}}]})
                else:
                    for word in re.findall(r"\S+\s*", answer):
                        self.event({"choices": [{"index": 0, "delta": {"content": word}}]})
                self.event({"choices": [{"index": 0, "delta": {}, "finish_reason": end}]})
                self.event({"choices": [], "usage": {"prompt_tokens": 4000, "completion_tokens": 100}})
                self.wfile.write(b"data: [DONE]\n\n")

        self.server = ThreadingHTTPServer(("0.0.0.0", port), Handler)
        self.server.daemon_threads = True
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    @staticmethod
    def turn(messages):
        """The check's name and the messages since the user asked for it."""
        for i in range(len(messages) - 1, -1, -1):
            found = messages[i]["role"] == "user" and re.search(r"\[check:([\w-]+)\]", json.dumps(messages[i]["content"]))
            if found: return found.group(1), messages[i:]
        return "", messages

    def answer(self, messages):
        name, since = self.turn(messages)
        steps = self.scripts.get(name) or ["ok"]
        step = steps[min(sum(m["role"] == "assistant" for m in since), len(steps) - 1)]
        return step(self.outputs(since)) if callable(step) else step

    def sent(self, name):
        """The last request of a check's turn, or None."""
        with self.lock:
            for request in reversed(self.requests):
                if self.turn(request.get("messages", []))[0] == name: return self.turn(request["messages"])[1]

    def results(self, name):
        """What the check's tools answered, in order."""
        return self.outputs(self.sent(name) or [])

    @staticmethod
    def outputs(messages):
        return [m["content"] if isinstance(m["content"], str) else json.dumps(m["content"], ensure_ascii=False) for m in messages if m["role"] == "tool"]
