#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The released programs of this system, as a person who downloads them gets
them.

released-programs.py VERSION COMMIT

Downloads nopacs, nopacs-server and SHA256SUMS of the release v<VERSION> with
gh, holds the two against their checksums, asks each its version and commit,
then makes an installation, starts the server and uses it: a tenant, a key and
a grant are made and the tenant is listed. Python's standard library and gh
only, so it runs on Linux, macOS and Windows alike.
"""

import hashlib
import os
import pathlib
import platform
import subprocess
import sys
import tempfile
import time

REPO = pathlib.Path(__file__).resolve().parents[2]
sys.path.insert(0, str(REPO / "scripts/lib"))

from nopacs_scripts import client_packages as cp  # noqa: E402

SYSTEMS = {"Linux": "linux", "Darwin": "darwin", "Windows": "windows"}
MACHINES = {"x86_64": "amd64", "AMD64": "amd64", "arm64": "arm64", "aarch64": "arm64", "ARM64": "arm64"}


def download(command):
    """Run command, three times at most: one lost connection is no fault of the release."""
    for left in (2, 1, 0):
        if subprocess.run(command, check=left == 0).returncode == 0:
            return
        time.sleep(10)


def main(version, commit):
    target = "%s-%s" % (SYSTEMS[platform.system()], MACHINES[platform.machine()])
    end = ".exe" if platform.system() == "Windows" else ""
    repo = os.environ.get("GITHUB_REPOSITORY", "amrshadid/nopacs")
    problems = []
    # A short name: the server's local socket must fit a Unix socket's path.
    with tempfile.TemporaryDirectory(prefix="nopacs-rp.", dir=None if end else "/tmp", ignore_cleanup_errors=True) as tmp:
        work = pathlib.Path(tmp)
        files = {"%s-%s%s" % (p, target, end): p for p in ("nopacs", "nopacs-server")}
        for name in [*files, "SHA256SUMS"]:
            download(["gh", "release", "download", "v" + version, "--repo", repo, "--pattern", name, "--dir", str(work), "--clobber"])
        sums = {line.split()[1].lstrip("*"): line.split()[0] for line in (work / "SHA256SUMS").read_text().splitlines() if line.strip()}
        for name, program in files.items():
            if hashlib.sha256((work / name).read_bytes()).hexdigest() != sums.get(name):
                problems.append("%s is not the file SHA256SUMS names" % name)
                continue
            path = work / (program + end)
            (work / name).rename(path)
            path.chmod(0o755)
            said = subprocess.run([str(path), "version"], check=True, capture_output=True, text=True, timeout=60).stdout.strip()
            print("%s: %s" % (name, said))
            if " v%s " % version not in said + " " or commit[:12] not in said:
                problems.append("%s says %r, not v%s of %s" % (name, said, version, commit[:12]))
        if not problems:
            server = cp.Server(work, work)
            try:
                if "lab1" not in server.command("nopacs", "tenant", "list"):
                    problems.append("the tenant made is not listed")
                print("the server started, and a tenant, a key and a grant were made")
            finally:
                server.stop()
    for p in problems:
        print("released-programs: " + p, file=sys.stderr)
    print("released-programs: v%s on %s, %d problems" % (version, target, len(problems)))
    return 1 if problems else 0


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    sys.exit(main(*sys.argv[1:]))
