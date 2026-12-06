# SPDX-License-Identifier: Apache-2.0
"""Check NoPACs' key requests against the real server with curl and the
command line.

A person who holds no key asks for one over the network, and an administrator
on the server's machine approves it. The server is built here (or the two
programs named by CHECK_CLI and CHECK_SERVER_BIN are used), started on a
free loopback port with a data directory of its own, and driven only from
outside: curl for the two calls that need no key and for the first call with
the new key, the command line for what an administrator does.

What must hold:

  * with the feature off, RequestKey, KeyRequestStatus and any other call
    without a key get the same 401, byte for byte;
  * with it on, a tenant that is not listed gets that same answer, no sooner
    than a quarter of a second after the call began;
  * a request made with curl gets an id and a code; a pending key is refused
    by every other call; after "key approve" with the code, the key works;
  * a status asked again within five seconds is told to slow down;
  * five wrong codes refuse the request, and the right one is too late;
  * the sixth call in an hour from one address is refused;
  * afterwards, the server's log, the audit log (listed and exported) and the
    installation's event feed hold none of the secrets made, their SHA-256 in
    any usual spelling, or the codes.

Everything the check makes is removed at the end, whether it passed or not.

Usage: key-request.py [workdir-parent]   (default /tmp: a socket's path is short)
"""

import base64
import hashlib
import json
import os
import secrets
import shutil
import subprocess
import tempfile
import time

from nopacs_scripts.net import free_port
from nopacs_scripts.proc import build_binaries
from nopacs_scripts.report import failing

fail = failing("check-key-request: ")

CURL = os.environ.get("CURL", "curl")
GO = os.environ.get("GO", "go")
BASE58 = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"
JSON = "Content-Type: application/json"

# The server reads the settings of key requests again after this long, so a
# change applies within it.
SETTINGS_LAG = 6.0
# A status asked again sooner than this is told to slow down.
POLL_INTERVAL = 5.0
# RequestKey answers a request that names a tenant no sooner than this.
FLOOR = 0.25
PER_ADDRESS = 5


def make_secret():
    """A key's secret as the server makes one: 44 base58 characters from the
    system's cryptographic source."""
    return "".join(secrets.choice(BASE58) for _ in range(44))


def spellings(raw):
    """The usual ways the SHA-256 of a text is written: hex and the four
    base64 forms (standard and URL-safe, padded and not)."""
    digest = hashlib.sha256(raw.encode("ascii")).digest()
    std = base64.b64encode(digest).decode()
    url = base64.urlsafe_b64encode(digest).decode()
    return {digest.hex(), digest.hex().upper(), std, std.rstrip("="), url, url.rstrip("=")}


def post(base, procedure, body, key=None):
    """One call over curl: (status, response headers by lower-case name,
    body text, seconds taken). The body is the Connect JSON form."""
    cmd = [CURL, "-sS", "-D", "-", "-o", "-", "-w", "\n%{http_code}", "-H", JSON]
    if key:
        cmd += ["-H", "Authorization: Bearer " + key]
    cmd += ["-d", json.dumps(body), base + "/nopacs.v1.AccessService/" + procedure]
    started = time.monotonic()
    # Bytes, decoded here: text mode would turn the headers' CR LF into LF.
    done = subprocess.run(cmd, capture_output=True, check=False)
    taken = time.monotonic() - started
    if done.returncode != 0:
        fail("curl %s: exit %d: %s" % (procedure, done.returncode, done.stderr.decode(errors="replace").strip()))
    text, _, status = done.stdout.decode("utf-8", errors="replace").rpartition("\n")
    head, _, payload = text.partition("\r\n\r\n")
    headers = {}
    for line in head.split("\r\n")[1:]:
        name, _, value = line.partition(":")
        headers[name.strip().lower()] = value.strip()
    return int(status), headers, payload, taken


def run(cli, env, *args):
    """The command line with env added: (exit status, stdout, stderr)."""
    done = subprocess.run([cli, *args], capture_output=True, text=True, check=False, env={**os.environ, **env})
    return done.returncode, done.stdout, done.stderr


def must(cli, env, *args):
    """run, and a failure if the exit status is not 0; the output."""
    code, out, err = run(cli, env, *args)
    if code != 0:
        fail("nopacs %s: exit %d: %s" % (" ".join(args), code, err.strip()))
    return out


def ok(text):
    print("ok   " + text, flush=True)


def expect(cond, what):
    if not cond:
        fail(what)


def the_uniform_answer(base):
    """The answer of a call that carries no key, which every keyless failure
    must repeat: (status, body)."""
    status, _, body, _ = post(base, "WhoAmI", {})
    expect(status == 401, "a call without a key was not answered 401: %d %s" % (status, body))
    return status, body


def wait_for(path, seconds, what):
    """Returns once path exists, or fails after the seconds."""
    deadline = time.monotonic() + seconds
    while not os.path.exists(path):
        if time.monotonic() > deadline:
            fail(what)
        time.sleep(0.1)


def ask(base, tenant, secret_text):
    """RequestKey with curl for a masked reader key whose secret is
    secret_text; (status, body text, seconds taken)."""
    digest = base64.b64encode(hashlib.sha256(secret_text.encode("ascii")).digest()).decode()
    body = {"tenant": tenant, "role": "ROLE_READER", "holder": "check asker", "masked": True,
            "justification": "the outside check", "hash": digest}
    status, _, text, taken = post(base, "RequestKey", body)
    return status, text, taken


def outcome(answer):
    """The status and the body of an answer of post, which is all a uniform
    answer is compared on (the request id is in a header)."""
    return answer[0], answer[2]


def made_request(base, tenant, made):
    """Asks with a new secret and returns (id, code); the secret and its
    hash are added to made, which the final search reads."""
    sec = make_secret()
    status, text, _ = ask(base, tenant, sec)
    doc = json.loads(text)
    expect(status == 200 and doc.get("id") and doc.get("code"),
           "RequestKey was not answered with an id and a code: %s %s" % (status, text))
    made["secrets"].append(sec)
    made["codes"].append(doc["code"])
    return doc["id"], doc["code"], sec


def feature_off(base):
    """Off by default: both keyless calls answer as any call without a key."""
    want = the_uniform_answer(base)
    got_ask = ask(base, "lab1", make_secret())[:2]
    key = "nopacs_" + "".join(secrets.choice(BASE58) for _ in range(12)) + "_" + make_secret()
    got_status = outcome(post(base, "KeyRequestStatus", {}, key=key))
    expect(got_ask == want, "RequestKey with the feature off answered %r, a call without a key %r" % (got_ask, want))
    expect(got_status == want, "KeyRequestStatus with the feature off answered %r, a call without a key %r" % (got_status, want))
    ok("feature off: RequestKey and KeyRequestStatus answer the same 401 as a call without a key")
    return want


def run_checks(cli, server, work, made):
    """Starts the server in work and runs every check; the caller stops it."""
    data = os.path.join(work, "d")
    port = free_port()
    base = "http://127.0.0.1:%d" % port
    env = {"NOPACS_DATA_DIR": data}
    must(server, {}, "init", "--data-dir", data)
    log = open(os.path.join(work, "server.log"), "wb")
    made["process"] = subprocess.Popen([server, "serve", "--data-dir", data, "--listen", "127.0.0.1:%d" % port],
                                       stdout=log, stderr=subprocess.STDOUT)
    made["log"] = os.path.join(work, "server.log")
    wait_for(os.path.join(data, "run", "nopacs.sock"), 20, "the server did not open its local socket")
    must(cli, env, "tenant", "create", "lab1")

    uniform = feature_off(base)

    # The installation's event feed is followed from before the first request.
    feed_path = os.path.join(work, "feed.out")
    feed = open(feed_path, "wb")
    made["feed"] = subprocess.Popen([cli, "tenant", "watch", "--installation"], stdout=feed, stderr=subprocess.STDOUT,
                                    env={**os.environ, **env})
    made["feed_path"] = feed_path

    must(cli, env, "setting", "set", "key.request.tenants", "lab1")
    time.sleep(SETTINGS_LAG)

    # A tenant that is not listed gets the uniform answer, and no sooner than
    # the floor. This is the first call counted against the address.
    status, body, taken = ask(base, "nolab", make_secret())
    expect((status, body) == uniform,
           "a tenant that is not listed was not answered as a call without a key: %s %s" % (status, body))
    expect(taken >= FLOOR - 0.01, "an unlisted tenant was answered in %.3f s, under the floor of %.2f s" % (taken, FLOOR))
    ok("on: an unlisted tenant gets the same 401, after %.3f s (floor %.2f s)" % (taken, FLOOR))

    # A request made with curl.
    req_id, code, sec = made_request(base, "lab1", made)
    key = "nopacs_%s_%s" % (req_id, sec)
    ok("a request made with curl: id %s, a code of the form %s" % (req_id, code[:2] + "**-****"))

    status, _, body, _ = post(base, "WhoAmI", {}, key=key)
    expect(status == 401, "a pending key was not refused by WhoAmI: %d %s" % (status, body))
    ok("the pending key is refused by every call but the status")

    status, _, body, _ = post(base, "KeyRequestStatus", {}, key=key)
    doc = json.loads(body)
    expect(status == 200 and doc.get("state") == "KEY_REQUEST_STATE_PENDING" and doc.get("code") == code,
           "the first status was not pending with the code: %d %s" % (status, body))
    status, _, body, _ = post(base, "KeyRequestStatus", {}, key=key)
    doc = json.loads(body)
    expect(status == 429 and doc.get("code") == "resource_exhausted" and doc.get("message", "").startswith("slow_down"),
           "a status asked at once again was not told to slow down: %d %s" % (status, body))
    ok("a status asked again at once: %d %s" % (status, doc["message"]))

    listed = must(cli, env, "key", "requests", "--json")
    expect(req_id in listed and code not in listed and code.replace("-", "") not in listed,
           "the list of requests lacks the request, or shows its code")
    out = must(cli, env, "key", "approve", req_id, "--code", code, "--role", "reader", "--expires", "1d", "--json")
    expect(req_id in out, "key approve did not name the key: " + out)
    status, _, body, _ = post(base, "WhoAmI", {}, key=key)
    expect(status == 200 and req_id in body, "the approved key did not work: %d %s" % (status, body))
    ok("approved from the command line with the code: the key works (WhoAmI 200)")
    time.sleep(POLL_INTERVAL + 0.3)
    status, _, body, _ = post(base, "KeyRequestStatus", {}, key=key)
    expect(status == 200 and json.loads(body).get("state") == "KEY_REQUEST_STATE_APPROVED",
           "the status after approval was not approved: %d %s" % (status, body))
    ok("the status after approval says approved")

    # Five wrong codes refuse the request; the right one is then too late.
    bad_id, bad_code, _ = made_request(base, "lab1", made)
    wrong = "BBBB-BBBB" if bad_code != "BBBB-BBBB" else "CCCC-CCCC"
    for n in range(1, 6):
        status, _, err = run(cli, env, "key", "approve", bad_id, "--code", wrong, "--masked")
        expect(status != 0 and "does not match" in err, "wrong code %d was not refused as a mismatch: %s" % (n, err.strip()))
    expect("is refused" in err, "the fifth wrong code did not refuse the request: " + err.strip())
    status, _, err = run(cli, env, "key", "approve", bad_id, "--code", bad_code, "--masked")
    expect(status != 0, "the right code approved a request five wrong codes had refused")
    states = json.loads(must(cli, env, "key", "requests", "--state", "all", "--json"))
    expect(any(r.get("id") == bad_id and r.get("state") == "KEY_REQUEST_STATE_REFUSED" for r in states.get("keyRequests", [])),
           "the request is not listed as refused after five wrong codes: %s" % states)
    ok("five wrong codes refuse the request; the right code is too late")

    # Two more requests make five calls in the hour from this address; the
    # sixth is refused.
    made_request(base, "lab1", made)
    made_request(base, "lab1", made)
    status, text, _ = ask(base, "lab1", make_secret())
    doc = json.loads(text)
    expect(status == 429 and doc.get("code") == "resource_exhausted" and "as many keys as allowed" in doc.get("message", ""),
           "the sixth call in the hour was not refused: %s %s" % (status, text))
    ok("the sixth call in an hour from one address is refused: %s" % doc["message"])

    # Clear what is left, as an administrator would.
    must(cli, env, "key", "refuse", "--all-pending", "--reason", "the check is over", "--yes")
    return env


def found(text, made):
    """What of the secrets, the spellings of their hashes and the codes made
    is in text: a list of (kind, first characters)."""
    hits = []
    for sec in made["secrets"]:
        if sec in text:
            hits.append(("a secret", sec[:6]))
        hits += [("a secret's hash", h[:6]) for h in sorted(spellings(sec)) if h in text]
    for code in made["codes"]:
        hits += [("a code", c[:2]) for c in (code, code.replace("-", "")) if c in text]
    return hits


def search(name, text, made):
    """Fails if text holds anything found names; returns its length."""
    hits = found(text, made)
    expect(not hits, "%s holds %s" % (name, ", ".join("%s (%s...)" % h for h in hits)))
    return len(text)


def nothing_leaked(cli, env, made):
    """Searches every place a secret, its hash or a code must never reach."""
    time.sleep(2.5)  # the refusals' entries are written in batches
    made["feed"].terminate()
    made["feed"].wait(timeout=10)
    with open(made["feed_path"], encoding="utf-8", errors="replace") as f:
        feed = f.read()
    with open(made["log"], encoding="utf-8", errors="replace") as f:
        server_log = f.read()
    listing = must(cli, env, "audit", "list", "--installation", "--all", "--json")
    exported = os.path.join(os.path.dirname(made["log"]), "audit.jsonl")
    must(cli, env, "audit", "export", "--installation", "--out", exported)
    with open(exported, encoding="utf-8") as f:
        export = f.read()

    # The search must be able to find something: the entries of the run are there.
    for method in ("AccessService/RequestKey", "AccessService/ApproveKeyRequest"):
        expect(method in listing, "the audit list does not hold %s, so the search proves nothing" % method)
    planted = {"secrets": ["Z" * 44], "codes": ["QQQQ-QQQQ"]}
    expect(found("x %s y %s" % ("Z" * 44, hashlib.sha256(b"Z" * 44).hexdigest()), planted) and
           found("QQQQ-QQQQ", planted), "the search did not find a planted secret, hash and code")

    sizes = []
    for name, text in (("the server's log", server_log), ("the audit list", listing),
                       ("the audit export", export), ("the event feed", feed)):
        sizes.append("%s %d bytes" % (name, search(name, text, made)))
    ok("none of %d secrets, their hashes or %d codes is in: %s" % (len(made["secrets"]), len(made["codes"]), ", ".join(sizes)))


def stop(made):
    """Ends the processes the check started."""
    for name in ("feed", "process"):
        proc = made.get(name)
        if proc is not None and proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(timeout=20)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()


def main(argv):
    if len(argv) > 1:
        fail("usage: key-request.py [workdir-parent]")
    parent = argv[0] if argv else "/tmp"
    work = tempfile.mkdtemp(prefix="nopacs-keyreq.", dir=parent)
    made = {"secrets": [], "codes": []}
    try:
        cli, server = os.environ.get("CHECK_CLI"), os.environ.get("CHECK_SERVER_BIN")
        if not (cli and server):
            cli, server = os.path.join(work, "nopacs"), os.path.join(work, "nopacs-server")
            build_binaries(GO, cli, server)
        env = run_checks(cli, server, work, made)
        nothing_leaked(cli, env, made)
        print("check-key-request: every check passed")
    finally:
        stop(made)
        shutil.rmtree(work, ignore_errors=True)
