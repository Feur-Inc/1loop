#!/usr/bin/env python3
# SPDX-License-Identifier: MPL-2.0
"""A stand-in for Google's agy, for the tests: it keeps its sign-in where the
real one does (a file of its data folder when told to, else the one entry of
the "keyring", FAKE_AGY_KEYRING) and answers for the account it finds there.

FAKE_AGY_OLD=1 knows neither --gemini_dir nor the file; FAKE_AGY_LOG gets a
line per run. The code of an account is code-NAME; a NAME with "team" in it
has two plans."""
import json, os, sys

args = sys.argv[1:]
home = os.path.join(os.environ["HOME"], ".gemini")
old = os.environ.get("FAKE_AGY_OLD") == "1"
if args and args[0].startswith("--gemini_dir="):
    if not old:
        home = args[0].split("=", 1)[1]
    args = args[1:]
if "--gemini-dir" in args:
    home = args[args.index("--gemini-dir") + 1]
in_file = os.environ.get("AGY_CLI_FORCE_FILE_TOKEN_STORAGE") == "true" and not old
data = os.path.join(home, "antigravity-cli")
token = os.path.join(data, "antigravity-oauth-token-unified") if in_file else os.environ["FAKE_AGY_KEYRING"]

if os.environ.get("FAKE_AGY_LOG"):
    with open(os.environ["FAKE_AGY_LOG"], "a") as log:
        log.write(" ".join(args) + "\n")

try:
    account = open(token).read().strip()
except OSError:
    account = ""


def fail(text):
    print("Error: " + text, file=sys.stderr)
    sys.exit(1)


def say(text, end="\n"):
    sys.stdout.write(text + end)
    sys.stdout.flush()


def login():
    say("Open this URL in a browser to sign in with Google:\n\n  https://accounts.google.com/o/oauth2/auth?state=x\n")
    say("Paste the authorization code (or full callback URL) and press enter:")
    code = sys.stdin.readline().strip()
    if not code.startswith("code-"):
        fail("the authorization code is not valid")
    name = code[len("code-"):]
    plans = ["Google AI Pro", "Team plan"] if "team" in name else ["Google AI Pro"]
    say("\nSelect a plan for %s@example.com:" % name)
    for i, plan in enumerate(plans):
        say("  %d. %s" % (i + 1, plan))
    say("Enter plan number (1-%d, or q to cancel): " % len(plans), end="")
    plan = plans[int(sys.stdin.readline()) - 1]
    os.makedirs(os.path.dirname(token), exist_ok=True)
    with open(token, "w") as f:
        f.write(name)
    say("Signed in as %s@example.com (%s)." % (name, plan))


def acp():
    sessions = os.path.join(data, "conversations")
    os.makedirs(sessions, exist_ok=True)
    session = ""
    for raw in sys.stdin:
        message = json.loads(raw)
        method, ident, params = message.get("method"), message.get("id"), message.get("params") or {}
        result = {}
        if method == "initialize":
            result = {"protocolVersion": 1, "agentCapabilities": {"_meta": {"antigravity": {"systemPrompt": {"append": True}}}}}
        elif method == "session/new":
            session = "s%d-%s" % (len(os.listdir(sessions)) + 1, account)
            open(os.path.join(sessions, session), "w").close()
            result = {"sessionId": session}
        elif method == "session/resume":
            session = params["sessionId"]
            if not os.path.exists(os.path.join(sessions, session)):
                say(json.dumps({"jsonrpc": "2.0", "id": ident, "error": {"code": -32000, "message": "session not found"}}))
                continue
            result = {"sessionId": session}
        elif method == "session/prompt":
            text = "".join(part.get("text", "") for part in params["prompt"])
            with open(os.path.join(sessions, session), "a") as f:
                f.write(text + "\n")
            say(json.dumps({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": session, "update": {
                "sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "answer of " + account}}}}))
            result = {"stopReason": "end_turn"}
        if ident is not None:
            say(json.dumps({"jsonrpc": "2.0", "id": ident, "result": result}))


if args[:2] == ["login", "--status"]:
    if not account:
        fail("not signed in; run 'agy login' to sign in")
    say("Signed in as %s@example.com (Google OAuth)." % account)
elif args[:1] == ["login"]:
    login()
elif args[:1] == ["logout"]:
    if os.path.exists(token):
        os.remove(token)
elif not account:
    fail("Please sign in. Launch the CLI without arguments to sign in.")
elif args[:1] == ["models"]:
    say("gemini-4-neon-high\tGemini 4 Neon (High)\nonly-%s\tOnly %s" % (account, account))
elif args[:1] == ["usage"]:
    left = {"alice": 0.9, "bob": 0.4}.get(account, 0.1)
    say(json.dumps({"command": {"name": "usage", "data": {"groups": [{"name": "Gemini Models", "buckets": [
        {"window": "5h", "remaining_fraction": left, "reset_time": "2030-01-01T00:00:00Z"}]}]}}}))
elif args[:1] == ["acp"]:
    acp()
else:
    fail("unknown command: " + " ".join(args))
