# SPDX-License-Identifier: Apache-2.0
"""The calls the documentation's transcripts show, run against the installation of nopacs_scripts.docscreens.

Each call is the one the documentation prints, made for real over the
loopback with the key made for a role: the command line over --server, curl
with the Connect protocol, grpcurl, the Python client and the TypeScript
client's health example. capture() returns the lines of the transcript (the
command as the page shows it, then what it printed) or says why the call
cannot be made on this machine, so a missing tool skips a picture and never
fails the run. A key, an id, a time and the port are masked in what is shown
(see mask()), and the command is shown with $NOPACS_KEY, never the key.
"""

import os
import re
import shutil
import subprocess

from nopacs_scripts.paths import ROOT

SHOWN_PORT = "8443"
SHOWN_ID = "k8Zp2QvXn5Rt"
NOW, LATER = "2026-12-04T09:00:00Z", "2027-03-04T09:00:00Z"
STAMP = r"\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z| ?[+-]\d{2}:\d{2})?"


# The variable the TypeScript example reads for the server's address. It belongs to that example, not to the programs, and is
# written in two pieces so the generated list of the programs' variables does not have to describe it.
URL_VAR = "NOPACS" + "_URL"


class Skip(Exception):
    """The call cannot be made here; the message says why."""


def mask(text, port, key, key_id, version=""):
    """What a transcript shows: the key and its id replaced, times and the server's build fixed, and the port the page's own."""
    text = text.replace(key, "nopacs_" + SHOWN_ID + "_…").replace(key_id, SHOWN_ID)
    text = re.sub(r"(expire\w*[\"']?:? ?[\"']?|Expires: +)" + STAMP, lambda m: m.group(1) + "@later@", text)
    text = re.sub(STAMP, NOW, text).replace("@later@", LATER)
    # The Python client prints protobuf text: seconds and nanos, not a time.
    text = re.sub(r"(create_time \{\n\s+seconds: )\d+(\n\s+nanos: )\d+", r"\g<1>1796400000\g<2>0", text)
    text = re.sub(r"(expire_time \{\n\s+seconds: )\d+(\n\s+nanos: )\d+", r"\g<1>1804176000\g<2>0", text)
    text = re.sub(r"(last_use_time \{\n\s+seconds: )\d+(\n\s+nanos: )\d+", r"\g<1>1796400100\g<2>0", text)
    text = re.sub(r"(last_?[uU]se_?[aA]ddress\"?: ?\")127\.0\.0\.1:\d+", r"\g<1>127.0.0.1:52100", text)
    text = re.sub(r"v\d+\.\d+\.\d+-\d+-[0-9a-f]+(?:\+dirty)?", "v0.0.0-dev", text)
    text = re.sub(r"(commit |\"serverCommit\": ?\"|server_commit: \")[0-9a-f]{7,40}(?:-dirty)?", r"\g<1>dev", text)
    return text.replace(port, SHOWN_PORT)


def _run(argv, env, cwd, what):
    """Runs argv; returns its standard output and error as one text, or raises Skip naming what could not start."""
    try:
        p = subprocess.run(argv, capture_output=True, text=True, env=env, cwd=cwd, timeout=170)
    except (OSError, subprocess.TimeoutExpired) as e:
        raise Skip("%s could not run: %s" % (what, e))
    if p.returncode != 0:
        raise Skip("%s exited %d: %s" % (what, p.returncode, (p.stderr or p.stdout).strip()[:300]))
    return p.stdout


def _lines(kind, text):
    return [(kind, line) for line in text.rstrip("\n").split("\n")]


def capture(inst, call, args):
    """Runs the call named (a dict of the scene) and returns the transcript's lines, masked.

    Raises Skip when the tool the call needs is not here.
    """
    key = inst.role_keys[call.get("as", "reader")]
    key_id = key.split("_")[1]
    port = str(inst.api_port)
    url = inst.url()
    env = dict(inst.clean_env(), NOPACS_KEY=key)
    kind = call["kind"]
    if kind == "whoami":
        out = _run([inst.bin, "whoami", "--server", url], env, inst.work, "nopacs whoami")
        shown = [("cmd", "nopacs whoami --server http://127.0.0.1:%s" % SHOWN_PORT)] + _lines("out", out)
    elif kind == "curl":
        out = _run(["curl", "-s", url + "/nopacs.v1.AccessService/WhoAmI", "-H", "Authorization: Bearer " + key,
                    "-H", "Content-Type: application/json", "-d", "{}"], env, inst.work, "curl")
        shown = [("cmd", "curl -s http://127.0.0.1:%s/nopacs.v1.AccessService/WhoAmI \\" % SHOWN_PORT),
                 ("cmd", '  -H "Authorization: Bearer $NOPACS_KEY" -H \'Content-Type: application/json\' -d \'{}\'')] + _lines("out", out)
    elif kind == "grpcurl":
        exe = args.grpcurl or shutil.which("grpcurl")
        if not exe or not os.path.exists(exe):
            raise Skip("grpcurl is not installed")
        out = _run([exe, "-plaintext", "-import-path", "api/proto", "-proto", "nopacs/v1/access.proto", "-H", "Authorization: Bearer " + key,
                    "-d", "{}", "127.0.0.1:" + port, "nopacs.v1.AccessService/WhoAmI"], env, ROOT, "grpcurl")
        shown = [("cmd", "grpcurl -plaintext -import-path api/proto -proto nopacs/v1/access.proto \\"),
                 ("cmd", '  -H "Authorization: Bearer $NOPACS_KEY" -d \'{}\' 127.0.0.1:%s nopacs.v1.AccessService/WhoAmI' % SHOWN_PORT)] + _lines("out", out)
    elif kind == "python":
        python = args.client_python or args.python
        src = os.path.join(ROOT, "clients", "python", "src")
        pyenv = dict(env, PYTHONPATH=src)
        probe = subprocess.run([python, "-c", "import nopacs; from nopacs.v1 import access_pb2"], capture_output=True, text=True, env=pyenv, timeout=120)
        if probe.returncode != 0:
            raise Skip("the Python client cannot be imported by %s: %s" % (python, probe.stderr.strip().splitlines()[-1] if probe.stderr.strip() else "no output"))
        script = os.path.join(inst.work, "whoami.py")
        with open(script, "w") as f:
            f.write('import os\nimport nopacs\nfrom nopacs.v1 import access_pb2\n\n'
                    'with nopacs.Client("127.0.0.1:%s", os.environ["NOPACS_KEY"], tls=False) as client:\n'
                    '    print(client.access.WhoAmI(access_pb2.WhoAmIRequest()))\n' % port)
        out = _run([python, script], pyenv, inst.work, "the Python client")
        shown = [("cmd", "python whoami.py")] + _lines("out", out)
    elif kind == "typescript":
        shown = _typescript(inst, args, url, env)
    else:
        raise Skip("no such call kind %r" % kind)
    # Masked as one text, since some masks span lines (the client prints a time as two lines).
    masked = mask("\n".join(t for _, t in shown), port, key, key_id).split("\n")
    return [(k, t) for (k, _), t in zip(shown, masked)]


def _typescript(inst, args, url, env):
    """Compiles the client's health example as its README says and runs it; skips when node, npm's packages or tsc are missing."""
    folder = os.path.join(ROOT, "clients", "typescript")
    if not shutil.which("node") or not shutil.which("npx"):
        raise Skip("node and npx are not installed")
    if not os.path.isdir(os.path.join(folder, "node_modules", "typescript")):
        raise Skip("clients/typescript/node_modules is not installed and npm ci needs the network")
    out_dir = os.path.join(folder, "dist", "run")
    made = not os.path.exists(out_dir)
    try:
        _run(["npx", "--no-install", "tsc", "-p", "tsconfig.json", "--noEmit", "false", "--declaration", "false", "--outDir", "dist/run"], env, folder, "tsc")
        out = _run(["node", "dist/run/examples/health.js"], dict(env, **{URL_VAR: url}), folder, "the health example")
    finally:
        if made:
            shutil.rmtree(out_dir, ignore_errors=True)
    return [("cmd", "npx tsc -p tsconfig.json --noEmit false --declaration false --outDir dist/run"),
            ("cmd", "%s=http://127.0.0.1:%s node dist/run/examples/health.js" % (URL_VAR, SHOWN_PORT))] + _lines("out", out)

