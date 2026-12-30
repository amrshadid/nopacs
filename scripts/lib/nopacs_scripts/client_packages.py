# SPDX-License-Identifier: Apache-2.0
"""The client packages' version, their build, and their trial on a clean machine.

The file VERSION is the one place a version is written. The two packages carry
it in their own files because their registries read it there: npm takes it as
it is (Semantic Versioning), PyPI in the form of PEP 440 (0.1.0-rc.1 is
0.1.0rc1).
"""

import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time
import zipfile

PRE = {"alpha": "a", "beta": "b", "rc": "rc"}


def pep440(version):
    """VERSION as PyPI writes it; ValueError for one the two registries would not agree on."""
    m = re.fullmatch(r"(\d+\.\d+\.\d+)(?:-(alpha|beta|rc)\.(\d+))?", version)
    if not m:
        raise ValueError("VERSION is %r: want X.Y.Z, or X.Y.Z-rc.N (alpha and beta likewise)" % version)
    return m[1] + (PRE[m[2]] + m[3] if m[2] else "")


def wanted_files(repo):
    """The files that carry the version, each with the text it must have."""
    version = (repo / "VERSION").read_text().strip()
    out = {}

    def put(name, pattern, text, count=1):
        path = repo / name
        old = out.get(path, path.read_text())
        new, n = re.subn(pattern, lambda m: m[1] + text + m[2], old, count=count, flags=re.M)
        if n != count:
            raise ValueError("%s: the version was found %d times, want %d" % (name, n, count))
        out[path] = new

    put("clients/python/pyproject.toml", r'^(version = ")[^"]*(")', pep440(version))
    put("clients/typescript/package.json", r'^(  "version": ")[^"]*(")', version)
    # The lock names the package itself twice, before any dependency.
    put("clients/typescript/package-lock.json", r'^(  (?:    )?"version": ")[^"]*(")', version, 2)
    put("clients/typescript/README.md", r"(nopacs-)\d[0-9A-Za-z.-]*(\.tgz)", version, 2)
    return out


def stale_files(repo):
    """The files whose version is not VERSION's."""
    return [p for p, text in wanted_files(repo).items() if p.read_text() != text]


def run(args, cwd=None, env=None, timeout=600):
    """Run a command and answer its standard output; RuntimeError with its output when it fails."""
    done = subprocess.run([str(a) for a in args], cwd=cwd, env=env, capture_output=True, text=True, timeout=timeout)
    if done.returncode != 0:
        raise RuntimeError("%s: exit %d\n%s%s" % (" ".join(map(str, args[:4])), done.returncode, done.stdout[-3000:], done.stderr[-3000:]))
    return done.stdout


def build(repo, out, python):
    """Build the wheel, the source archive and the npm archive into out, and answer their three paths."""
    out.mkdir(parents=True, exist_ok=True)
    if any(out.iterdir()):
        raise ValueError("%s is not empty: an old package in it could be published" % out)
    # Each build rewrites sys.argv, so the folder is read once, before both.
    hook = "import sys; from setuptools import build_meta as b; out = sys.argv[1]; b.build_sdist(out); b.build_wheel(out)"
    with tempfile.TemporaryDirectory() as tmp:
        # From a copy without what earlier builds left: a file in build/ that
        # the source no longer has would go into the wheel.
        clean = pathlib.Path(tmp) / "python"
        shutil.copytree(repo / "clients/python", clean, ignore=shutil.ignore_patterns("build", "dist", "*.egg-info", "__pycache__", ".pytest_cache"))
        run([python, "-c", hook, out], cwd=clean)
    ts = repo / "clients/typescript"
    run(["npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund"], cwd=ts)
    shutil.rmtree(ts / "dist", ignore_errors=True)
    run(["npm", "run", "build"], cwd=ts)
    run(["npm", "pack", "--ignore-scripts", "--pack-destination", out], cwd=ts)
    found = [sorted(out.glob(g)) for g in ("*.whl", "*.tar.gz", "*.tgz")]
    if [len(f) for f in found] != [1, 1, 1]:
        raise RuntimeError("built %s, want one of each" % [p.name for f in found for p in f])
    return [f[0] for f in found]


def content_problems(wheel, sdist, tgz, version):
    """What is wrong with the files the packages hold."""
    out = []
    for path in (wheel, sdist):
        if pep440(version) not in path.name:
            out.append("%s does not carry version %s" % (path.name, pep440(version)))
    if tgz.name != "nopacs-%s.tgz" % version:
        out.append("%s does not carry version %s" % (tgz.name, version))
    with zipfile.ZipFile(wheel) as z:
        names = {"wheel": z.namelist()}
    for key, path in (("sdist", sdist), ("npm", tgz)):
        with tarfile.open(path) as t:
            names[key] = [n.split("/", 1)[1] for n in t.getnames() if "/" in n]
    need = {
        "wheel": ["nopacs/__init__.py", "nopacs/py.typed", "nopacs/v1/access_pb2_grpc.py", "nopacs/v1/access_pb2.pyi"],
        "sdist": ["pyproject.toml", "LICENSE", "README.md", "src/nopacs/__init__.py"],
        "npm": ["package.json", "LICENSE", "README.md", "dist/node.js", "dist/node.d.ts", "dist/browser.js", "dist/gen/nopacs/v1/access_pb.js"],
    }
    for key, wanted in need.items():
        out += ["the %s lacks %s" % (key, w) for w in wanted if w not in names[key]]
        out += ["the %s holds %s" % (key, n) for n in names[key] if re.search(r"node_modules|__pycache__|\.env|\.pem$|\.key$", n)]
    if not any(n.endswith("licenses/LICENSE") for n in names["wheel"]):
        out.append("the wheel lacks its license")
    out += ["the npm package holds %s" % n for n in names["npm"] if n.startswith(("src/", "test/", "scripts/"))]
    return out


PY_USE = """
import importlib.metadata, os, sys
import nopacs
from nopacs.v1 import access_pb2, tenant_pb2
assert "site-packages" in nopacs.__file__, nopacs.__file__
with nopacs.Client(os.environ["ADDRESS"], os.environ["KEY"], tls=False) as c:
    assert c.health()
    print(importlib.metadata.version("nopacs"), c.access.WhoAmI(access_pb2.WhoAmIRequest()).principal.key.holder,
          ",".join(t.name for t in c.pages(c.tenants.ListTenants, tenant_pb2.ListTenantsRequest(), "tenants")))
try:
    with nopacs.Client(os.environ["ADDRESS"], os.environ["KEY"][:-1] + "!", tls=False) as c:
        c.access.WhoAmI(access_pb2.WhoAmIRequest())
    sys.exit("a wrong key was accepted")
except nopacs.Error:
    pass
"""

NODE_USE = """
import { readFileSync } from "node:fs";
import { createNopacsClient, pages, NopacsError } from "nopacs/node";
import "nopacs/gen/access_pb";
const baseUrl = "http://" + process.env.ADDRESS;
const c = createNopacsClient({ baseUrl, key: process.env.KEY });
if (!(await c.health())) throw new Error("not serving");
const me = await c.access.whoAmI({});
const names = [];
for await (const t of pages(c.tenants.listTenants, { pageSize: 50 }, "tenants")) names.push(t.name);
const version = JSON.parse(readFileSync("node_modules/nopacs/package.json", "utf8")).version;
console.log(version, me.principal?.caller.case === "key" ? me.principal.caller.value.holder : "", names.join(","));
try {
  await createNopacsClient({ baseUrl, key: process.env.KEY.slice(0, -1) + "!" }).access.whoAmI({});
} catch (err) {
  if (!(err instanceof NopacsError)) throw err;
  process.exit(0);
}
throw new Error("a wrong key was accepted");
"""


def build_programs(repo, work):
    """Build nopacs and nopacs-server of this tree; answer their folder."""
    out = work / "programs"
    out.mkdir()
    run(["go", "build", "-o", out, "./cmd/nopacs", "./cmd/nopacs-server"], cwd=repo, env=dict(os.environ, CGO_ENABLED="0"), timeout=900)
    return out


def install_python(what, work):
    """Install what (a wheel, or a name and version) in a new environment; answer its interpreter."""
    run([sys.executable, "-m", "venv", work / "venv"])
    python = work / "venv/bin/python"
    run([python, "-m", "pip", "install", "--quiet", "--disable-pip-version-check", "--no-cache-dir", what])
    return python


def install_npm(what, work):
    """Install what (a packed file, or a name and version) in a new project; answer its folder."""
    project = work / "project"
    project.mkdir()
    (project / "package.json").write_text(json.dumps({"name": "trial", "private": True, "type": "module"}))
    run(["npm", "install", "--ignore-scripts", "--no-audit", "--no-fund", what], cwd=project)
    (project / "use.mjs").write_text(NODE_USE)
    return project


class Server:
    """A new installation served on a loopback port, with one tenant and an admin key."""

    def __init__(self, programs, work):
        self.programs = pathlib.Path(programs).resolve()
        # Windows does not promise to find a program named by its path alone.
        self.end = ".exe" if os.name == "nt" else ""
        self.env = dict(os.environ, NOPACS_DATA_DIR=str(work / "d"))
        self.command("nopacs-server", "init")
        self.log = work / "serve.log"
        with open(self.log, "wb") as log:
            self.process = subprocess.Popen([str(self.programs / ("nopacs-server" + self.end)), "serve", "--listen", "127.0.0.1:0"], env=self.env, stdout=log, stderr=log)
        try:
            self.address = self.wait()
            self.command("nopacs", "tenant", "create", "lab1")
            self.key = self.command("nopacs", "key", "create", "--holder", "trial", "--no-expiry").splitlines()[0].strip()
            self.command("nopacs", "grant", "set", self.key.split("_")[1], "--role", "admin", "--installation")
        except BaseException:
            self.stop()
            raise

    def command(self, program, *args):
        return run([self.programs / (program + self.end), *args], env=self.env, timeout=60)

    def wait(self):
        """Wait until the server listens, and answer its address."""
        for _ in range(300):
            if self.process.poll() is not None:
                break
            for line in self.log.read_text().splitlines():
                if '"server: listening on the network"' in line:
                    return json.loads(line)["address"]
            time.sleep(0.1)
        raise RuntimeError("the server did not listen:\n" + self.log.read_text()[-3000:])

    def stop(self):
        self.process.terminate()
        try:
            self.process.wait(timeout=30)
        except subprocess.TimeoutExpired:
            self.process.kill()
            self.process.wait(timeout=10)


def use(server, python, project, version):
    """Use both installed packages against the server; answer what is wrong."""
    env = {"PATH": os.environ["PATH"], "HOME": os.environ.get("HOME", "/"), "ADDRESS": server.address, "KEY": server.key}
    out = []
    for name, args, cwd, carries in (("Python", [python, "-I", "-c", PY_USE], project, pep440(version)), ("npm", ["node", "use.mjs"], project, version)):
        said, want = run(args, cwd=cwd, env=env, timeout=120).strip(), "%s trial lab1" % carries
        print("%s package: %s" % (name, said))
        if said != want:
            out.append("the %s package said %r, want %r" % (name, said, want))
    return out
