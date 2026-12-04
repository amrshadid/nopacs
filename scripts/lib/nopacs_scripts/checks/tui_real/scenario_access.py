# SPDX-License-Identifier: Apache-2.0
"""Make an operator key on lab by arrows and use it, then add a webhook by arrows: the test delivery reaches an endpoint before anything is saved, and after Add a study's settling is delivered with a signature the Standard Webhooks library verifies."""

import base64
import json
import os
import re
import subprocess
import threading
import time
from http.server import BaseHTTPRequestHandler, HTTPServer

from nopacs_scripts.checks.tui_real.scene import rows_marked
from nopacs_scripts.checks.tui_real.scenario_grant import whoami
from nopacs_scripts.net import free_ports
from nopacs_scripts.whole import make_study

LIST_WEBHOOKS = "/nopacs.v1.WebhookService/ListWebhooks"
JSON_CALL = ("-X", "POST", "-H", "Content-Type: application/json", "-H", "Connect-Protocol-Version: 1")
ENTER, TAB, RIGHT, ESC = "\r", "\t", "\x1b[C", "\x1b"
WHVENV = os.environ.get("NOPACS_WHVENV", os.path.expanduser("~/nopacs-venvs/whvenv"))
SCRIPTS = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "..", "..", ".."))


class Recorder:
    """A plain HTTP endpoint that keeps every request it is sent, as (headers, body), and answers 204."""

    def __init__(self, port):
        self.requests = []
        rec = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self):
                body = self.rfile.read(int(self.headers.get("Content-Length", "0")))
                rec.requests.append(({k.lower(): v for k, v in self.headers.items()}, body))
                self.send_response(204)
                self.send_header("Content-Length", "0")
                self.end_headers()

            def log_message(self, *args):
                pass

        self.server = HTTPServer(("127.0.0.1", port), Handler)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def stop(self):
        """Stops listening and frees the port."""
        self.server.shutdown()
        self.server.server_close()


def focus(s, scene, label):
    """Presses tab until the form's focused field (the row that starts with "> ") is the one labeled label."""
    for _ in range(12):
        s.read(0.2)
        if any(r.startswith("> " + label) for r in s.screen.text().split("\n")):
            return
        s.press(TAB)
    scene.require(False, "the form's focus reaches %r" % label, s)


def field_row(s, label):
    """The text of the form row of a field."""
    s.read(0.2)
    return next((r for r in s.screen.text().split("\n") if r[2:].startswith(label)), "")


def webhooks(scene):
    """The names of lab's webhooks, asked by curl, an outside client of the API."""
    code, _, body, rc = scene.curl(LIST_WEBHOOKS, *JSON_CALL, "-d", '{"tenant": "lab"}')
    scene.require(rc == 0 and code == 200, "curl ListWebhooks answers 200 (got %d, curl status %d)" % (code, rc))
    return [w.get("name") for w in json.loads(body or b"{}").get("webhooks", [])]


def make_key(s, scene):
    """From the tenant lab: grants, a key made with a role here; operator picked by arrows; the summary; the secret is read from the screen and left."""
    scene.choose(s, "grants")
    scene.expect(s, "Grants on tenant lab", "choosing grants opens the tenant's grants")
    scene.choose(s, "make a key with a role here", tab=True)
    scene.expect(s, "New key", "m opens the form for a key with a role here")
    s.press("scenario key")
    focus(s, scene, "Role")
    for _ in range(4):
        if "[operator]" in field_row(s, "Role"):
            break
        s.press(RIGHT)
    scene.require("[operator]" in field_row(s, "Role"), "the arrows reach operator", s)
    focus(s, scene, "Where")
    scene.require("lab" in field_row(s, "Where"), "the place is preset to the open tenant", s)
    focus(s, scene, "Client cert")
    scene.expect(s, "--role operator --tenant lab", "the command shows operator on lab")
    s.press(ENTER)  # sends the form
    scene.expect(s, "key for scenario key, operator on lab, expires", "the summary says who, the role, where and when")
    scene.expect(s, "Make the key", "the summary offers to make the key")
    s.press(ENTER)
    scene.expect(s, "This is the only time the key is shown", "the secret's screen is drawn")
    found = re.search(r"nopacs_[A-Za-z0-9_\-]+", s.screen.text())
    scene.require(found is not None, "the key is read from the screen", s)
    return found.group(0)


def run(scene):
    """The key made by arrows is operator on lab by WhoAmI, its secret is on one screen only; a webhook is tested before it is saved, its test reaches an endpoint, and after Add a settled study is delivered and verified."""
    port = free_ports(1)[0]
    scene.m("setting", "set", "webhook.destinations", "127.0.0.1 ports=%d" % port)
    scene.m("setting", "set", "webhook.allow-plain-http", "true")

    s = scene.program(cols=160, rows=45)
    scene.expect(s, "Audit log", "the home screen is drawn")
    s.press(ENTER)
    scene.expect(s, "lab", "the tenant list is drawn")
    s.press(ENTER)
    scene.expect(s, "NoPACs › Tenants › lab", "the tenant is open")

    key = make_key(s, scene)
    got = whoami(scene, key)
    scene.require(got == [("lab", "ROLE_OPERATOR")], "WhoAmI with the new key answers operator on lab (got %s)" % got, s)
    s.press(ENTER)
    s.press("y")
    scene.expect(s, "Grants on tenant lab", "leaving the secret lands on the tenant's grants")
    mark = len(s.raw)
    scene.expect(s, "operator", "the grants list shows the new role")
    scene.require(key.split("_")[1] in rows_marked(s), "the new key is the selected row of the grants", s)
    scene.require(key not in s.screen.text() and key.encode() not in s.raw[mark:], "the screen after the secret holds no part of the key", s)
    scene.require(key.split("_")[-1][:12] not in s.screen.text(), "the screen after the secret holds none of the key's secret text", s)

    # A webhook, tested before it is saved.
    s.press(ESC)
    scene.expect(s, "NoPACs › Tenants › lab", "esc returns to the tenant")
    scene.choose(s, "webhooks")
    scene.expect(s, "Webhooks of lab", "choosing webhooks opens the tenant's webhooks")
    scene.require(webhooks(scene) == [], "lab holds no webhook before")
    s.press("a")
    scene.expect(s, "Add a webhook to lab", "a opens the add flow")
    s.press("platform")
    focus(s, scene, "URL")
    s.press("http://127.0.0.1:%d/in" % port)
    focus(s, scene, "Event types")
    recorder = Recorder(port)
    try:
        s.press(ENTER)
        scene.expect(s, "preset: a study is archived and settled", "the event types offer the preset by name")
        s.press(" ")
        scene.expect(s, "[x] preset: a study is archived and settled", "the preset marks its types")
        s.press(ENTER)
        scene.expect(s, "1 chosen: study-settled", "enter keeps the marked types and returns to the form")
        focus(s, scene, "Allow identified")
        s.press(ENTER)
        scene.expect(s, "nothing is saved yet", "the test step is drawn before any save")
        scene.require(len(recorder.requests) == 1, "the endpoint got one delivery at the test step (got %d)" % len(recorder.requests), s)
        headers, body = recorder.requests[0]
        sig = headers.get("webhook-signature", "")
        scene.require(headers.get("webhook-id", "").startswith("evt_") and abs(time.time() - int(headers.get("webhook-timestamp", "0"))) < 120,
                      "the test delivery carries a webhook-id and a fresh webhook-timestamp")
        # The test is signed with a secret made for it alone and dropped, so no
        # library can verify it; its form is checked, and the real secret's
        # signature is verified on the delivery after Add.
        scene.require(sig.startswith("v1,") and len(base64.b64decode(sig[3:])) == 32, "the test delivery carries a v1 signature of 32 bytes")
        scene.require(json.loads(body).get("type", "").endswith("test"), "the test delivery's body is of type test (%s)" % body[:80])
        scene.require(webhooks(scene) == [], "curl ListWebhooks shows no webhook at the test step")
    finally:
        recorder.stop()
    s.press(ENTER)
    scene.expect(s, "whsec_", "Add saves the webhook and shows its secret once")
    secret = re.search(r"whsec_[A-Za-z0-9+/=_\-]+", s.screen.text())
    scene.require(secret is not None, "the signing secret is read from the screen", s)
    scene.require(webhooks(scene) == ["platform"], "curl ListWebhooks shows the webhook after Add")
    secret_file = os.path.join(scene.work, "webhook.secret")
    # Made with the owner-only mode from the start: the secret never sits in a
    # file others could read, not even for the moment before a chmod.
    fd = os.open(secret_file, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as f:
        f.write(secret.group(0))
    out_file = os.path.join(scene.work, "webhook-kept.jsonl")
    py = os.path.join(WHVENV, "bin", "python3")
    scene.require(os.path.exists(py), "the Standard Webhooks venv is at %s" % WHVENV)
    receiver = subprocess.Popen([py, os.path.join(SCRIPTS, "check", "webhook-receiver.py"), str(port), secret_file, "1", "150", out_file],
                                stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    try:
        mark = len(s.raw)
        s.press(ENTER)
        s.press("y")
        scene.expect(s, "Webhook platform", "leaving the secret lands on the webhook")
        scene.require(secret.group(0) not in s.screen.text() and secret.group(0).encode() not in s.raw[mark:], "the webhook's screen holds no secret", s)
        time.sleep(1.0)
        files = make_study(scene.args.pydicom_corpus, os.path.join(scene.work, "corpus-access"), "Tui^Hook", "TUI-H", ["MR_small.dcm"])
        sent, output = scene.storescu(scene.raw_port, files)
        scene.require(sent == len(files), "storescu sent %d of %d files (%s)" % (sent, len(files), output[-200:]))
        scene.sent["TUI-H"] = files  # the catalog now holds this patient too, and later scenarios count it
        out, err = receiver.communicate(timeout=170)
    except subprocess.TimeoutExpired:
        receiver.kill()
        out, err = receiver.communicate()
    scene.require(receiver.returncode == 0, "the Standard Webhooks library verified the delivery (status %s: %s %s)" % (receiver.returncode, out.strip(), err.strip()[-300:]))
    with open(out_file) as f:
        kept = [json.loads(line) for line in f if line.strip()]
    scene.require(len(kept) == 1 and kept[0]["type"].endswith("study_settled") and kept[0]["tenant"] == "lab",
                  "the endpoint kept one settled study, verified (%s)" % [k["type"] for k in kept])
    scene.quit(s)
