# SPDX-License-Identifier: Apache-2.0
"""A scripted assistant's session with the real `nopacs mcp`, written down.

A client that speaks the Model Context Protocol over standard input and
output (JSON-RPC, one message a line; the standard library only) starts
`nopacs mcp` with the masked context of nopacs_scripts.docshowcase, sends a
fixed list of requests and records each request with the server's real
answer. A picture is not copied into the text: a line names its type and
size. The transcript is what the documentation prints; the assistant's own
words are not part of it, since a model's sentences differ from run to run.
"""

import json
import os
import subprocess

from nopacs_scripts.report import Failure

PROTOCOL = "2025-06-18"
CLIENT = {"name": "transcript", "version": "1"}
# The calls after the handshake and the listing: (tool, arguments, what the answer must hold).
# A "{name}" in an argument is the value of that name in the installation (see names()).
CALLS = [
    ("list_tenants", {}, ["demo"], False),
    ("list_patients", {"tenant": "demo"}, ["patients"], False),
    ("list_series", {"tenant": "demo"}, ["valuesWithheld"], False),
    ("search", {"tenant": "demo", "condition": "Modality == \"CT\"", "count": True}, ["totalCount"], False),
    # The study archived as received: its header is refused to a masked key.
    ("series_metadata", {"tenant": "demo", "id": "{raw_series_id}", "attributes": ["PatientName", "StudyDescription", "Modality"]},
     ["a masked key is never answered an original value"], True),
    ("view_images", {"tenant": "demo", "mode": "sheet", "id": "{chest_series_id}", "tiles": 8, "tile_size": 128, "window": "lung"}, ["image"], False),
    # A change is a preview first; the token of the preview does not carry over to another change.
    ("manage_settings", {"action": "setting set", "args": ["receiver.allow-as-received", "false"], "flags": {"tenant": "demo"}}, ["confirmToken"], False),
    ("manage_settings", {"action": "setting set", "args": ["receiver.allow-as-received", "true"], "flags": {"tenant": "demo"}, "confirm_token": "{confirm_token}"},
     [], True),
]


class Client:
    """The assistant's side of the protocol: starts the server, sends requests, reads answers."""

    def __init__(self, argv, env, cwd, stderr_path):
        self.err = open(stderr_path, "w")
        self.proc = subprocess.Popen(argv, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=self.err, text=True, env=env, cwd=cwd)
        self.n = 0

    def send(self, method, params=None, notify=False):
        """Sends one message; returns the answer to a request (None for a notification)."""
        msg = {"jsonrpc": "2.0", "method": method}
        if params is not None:
            msg["params"] = params
        if not notify:
            self.n += 1
            msg["id"] = self.n
        self.proc.stdin.write(json.dumps(msg) + "\n")
        self.proc.stdin.flush()
        if notify:
            return None
        while True:
            line = self.proc.stdout.readline()
            if not line:
                raise Failure("nopacs mcp ended before it answered %s" % method)
            answer = json.loads(line)
            if answer.get("id") == self.n:
                return answer

    def close(self):
        """Ends the session as a host does: closes standard input and waits for the server to end."""
        try:
            self.proc.stdin.close()
            self.proc.wait(30)
        except (OSError, subprocess.TimeoutExpired):
            self.proc.kill()
            self.proc.wait()
        finally:
            self.err.close()


def names(inst):
    """The values the calls' arguments name: the ids of the two series and of the plain key (what a person reads from the first answers)."""
    rows = inst.mj("catalog", "series", "demo").get("series", [])
    out = {"plain_key_id": inst.key_ids["reviewer"]}
    for r in rows:
        out["chest_series_id" if str(r.get("instanceCount")) == "65" else "raw_series_id"] = r["id"]
    return out


def fill(value, values):
    """value with every "{name}" string replaced by its value (strings, lists and objects)."""
    if isinstance(value, str):
        return values.get(value[1:-1], value) if value.startswith("{") and value.endswith("}") else value
    if isinstance(value, list):
        return [fill(v, values) for v in value]
    if isinstance(value, dict):
        return {k: fill(v, values) for k, v in value.items()}
    return value


def compact(value):
    """One line of JSON, as a person reads it."""
    return json.dumps(value, ensure_ascii=False, separators=(", ", ": "))


def content_lines(result):
    """The lines that show one tools/call answer: its state, then each part of its content (a picture is named, never copied)."""
    lines = ["<- %s" % ("error" if result.get("isError") else "ok")]
    for part in result.get("content", []):
        if part.get("type") == "text":
            text = part.get("text", "")
            try:
                text = compact(json.loads(text))
            except ValueError:
                pass
            lines.append("   text: " + text)
            meta = part.get("_meta")
            if meta:
                lines.append("   (labeled: %s)" % compact(meta))
        elif part.get("type") == "image":
            data = part.get("data", "")
            lines.append("   image: %s, %d bytes (not shown)" % (part.get("mimeType", "?"), len(data) * 3 // 4 - data.count("=")))
        else:
            lines.append("   %s part" % part.get("type", "?"))
    return lines


def record(inst, context, stable_for):
    """Runs the session; returns (the transcript's lines as (kind, text) pairs, the plain text of every answer for the leak check).

    stable_for() gives a fresh nopacs_scripts.showstable.Stable for the text.
    """
    values = names(inst)
    stable = stable_for()
    client = Client([inst.bin, "--context", context, "mcp"], inst.env(), inst.work, os.path.join(inst.work, "mcp.stderr"))
    shown, raw = [("cmd", "nopacs --context %s mcp" % context), ("out", "(the assistant's host runs this, and speaks JSON-RPC on its standard input and output)")], []

    def request(text):
        shown.append(("cmd", "  -> " + text))

    def answer(lines):
        for line in lines:
            shown.append(("out", line))

    try:
        init = {"protocolVersion": PROTOCOL, "capabilities": {}, "clientInfo": CLIENT}
        request("initialize " + compact(init))
        r = client.send("initialize", init)
        raw.append(json.dumps(r))
        answer(["<- " + compact(r.get("result", r.get("error")))])
        request("notifications/initialized")
        client.send("notifications/initialized", notify=True)
        request("tools/list")
        r = client.send("tools/list")
        tools = r["result"]["tools"]
        raw.append(json.dumps(r))
        answer(["<- %d tools: %s" % (len(tools), ", ".join(t["name"] for t in tools)),
                "   (%d of them only read; the rest are the manage_ tools that change settings, each in two calls: a preview, then the change)"
                % sum(1 for t in tools if t.get("annotations", {}).get("readOnlyHint"))])
        request("prompts/list")
        r = client.send("prompts/list")
        raw.append(json.dumps(r))
        answer(["<- " + compact(r.get("result", r.get("error")))])
        for tool, args, want, refused in CALLS:
            args = fill(args, values)
            request("tools/call " + compact({"name": tool, "arguments": args}))
            r = client.send("tools/call", {"name": tool, "arguments": args})
            raw.append(json.dumps(r))
            if "error" in r:
                raise Failure("the protocol refused %s: %s" % (tool, compact(r["error"])))
            lines = content_lines(r["result"])
            text = "\n".join(lines)
            if bool(r["result"].get("isError")) != refused:
                raise Failure("%s was %s, and the session expects it %s:\n%s" % (tool, "refused" if refused else "answered", "refused" if not refused else "answered", text[:800]))
            missing = [w for w in want if w not in text]
            if missing:
                raise Failure("the answer to %s lacks %s:\n%s" % (tool, missing, text[:800]))
            for part in r["result"].get("content", []):
                if part.get("type") == "text" and "confirmToken" in part.get("text", ""):
                    values["confirm_token"] = json.loads(part["text"])["confirmToken"]
            answer(lines)
    finally:
        client.close()
    return [(kind, stable.apply(text)) for kind, text in shown], raw
