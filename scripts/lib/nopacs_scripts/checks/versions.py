# SPDX-License-Identifier: Apache-2.0
"""Fail where the public text names the newest release by another version
than the file VERSION, or the changelog is not ready for it.

A page tells a reader which release to pull, download or expect: an image
tag (ghcr.io/amrshadid/nopacs:X, shadidamr/nopacs:X), a release's download
or tag URL, "the newest release, vX", and the first line nopacs version
prints. Each was once written by hand and left behind by a release (the
site's install tab named a pre-release two releases on). The check reads
README.md, SECURITY.md, CONFORMANCE.md, every Markdown page under docs/ and
the site's pages and components, and fails on each such place whose version
is not VERSION's.

The changelog's first section must be "## [Unreleased]" or the one of
VERSION; with --release (the pull request that publishes a release) it must
be VERSION's, with its date, and no "## [Unreleased]" may be left, since the
release takes the first section as its notes.

Prints path:line: what: text for each failure; exit status 1 on any, 0 on
none.

Usage: versions.py [--release] [root]. root defaults to the current
directory. versions.py --self-test checks the check against a small tree of
its own. Standard library only.
"""

import os
import re
import tempfile

from nopacs_scripts import release_line

SEMVER = r"(\d+\.\d+\.\d+(?:-[0-9A-Za-z.]+)?)"

# Each entry is (pattern, what it names). A pattern's first group is the
# version; patterns run over a whole page, so a phrase broken across lines
# is found.
PLACES = (
    (r"(?:ghcr\.io/amrshadid/nopacs|(?:docker\.io/)?shadidamr/nopacs):" + SEMVER + r"\b",
     "an image tag"),
    (r"github\.com/amrshadid/nopacs/releases/(?:download|tag)/v" + SEMVER + r"\b",
     "a release's address"),
    (r"newest (?:release|one)(?:,| is| is the stable| \()\s*`?v" + SEMVER + r"\b",
     "the newest release"),
    (r"the tags `" + SEMVER + r"`", "the tags of a stable release's image"),
    (r"add `:" + SEMVER + r"`", "the tag a page's image takes"),
    (r"stable release · v" + SEMVER + r"\b", "the stable release line"),
    (r"^(?:nopacs|Server:)\s+v" + SEMVER + r" \(commit",
     "the version nopacs prints"),
)

PATTERNS = tuple((re.compile(p, re.IGNORECASE | re.MULTILINE), what) for p, what in PLACES)

SITE_DIRS = ("website/app", "website/components")
SKIP = ("node_modules", "out", ".next")
SITE_SUFFIXES = (".tsx", ".ts", ".mdx", ".md", ".json")


def pages(root):
    """Returns the paths, relative to root, of the public text the check reads."""
    out = [n for n in ("README.md", "SECURITY.md", "CONFORMANCE.md")
           if os.path.isfile(os.path.join(root, n))]
    for top, suffixes in [("docs", (".md",))] + [(d, SITE_SUFFIXES) for d in SITE_DIRS]:
        for base, dirs, files in os.walk(os.path.join(root, top)):
            dirs[:] = sorted(d for d in dirs if d not in SKIP)
            for name in sorted(files):
                if name.endswith(suffixes):
                    out.append(os.path.relpath(os.path.join(base, name), root))
    return out


def page_failures(root, version):
    """Returns one line per place that names the newest release by another
    version than version."""
    out = []
    for rel in pages(root):
        with open(os.path.join(root, rel), encoding="utf-8") as f:
            text = f.read()
        for pattern, what in PATTERNS:
            for found in pattern.finditer(text):
                if found.group(1) != version:
                    line = text.count("\n", 0, found.start()) + 1
                    out.append("%s:%d: %s names %s, VERSION is %s: %s"
                               % (rel, line, what, found.group(1), version,
                                  found.group(0).replace("\n", " ")))
    return out


def changelog_failures(root, version, release):
    """Returns the failures of the changelog's first section for version."""
    path = os.path.join(root, "CHANGELOG.md")
    with open(path, encoding="utf-8") as f:
        heads = [(n, line.rstrip("\n")) for n, line in enumerate(f, 1) if line.startswith("## ")]
    if not heads:
        return ["CHANGELOG.md: no section"]
    n, first = heads[0]
    own = re.match(r"## \[" + re.escape(version) + r"\] - \d{4}-\d{2}-\d{2}$", first)
    if release:
        out = []
        if not own:
            out.append("CHANGELOG.md:%d: the first section is %r; a release's must be "
                       "\"## [%s] - YYYY-MM-DD\"" % (n, first, version))
        out += ["CHANGELOG.md:%d: an [Unreleased] section is left in a release" % m
                for m, h in heads if h.startswith("## [Unreleased]")]
        return out
    if first == "## [Unreleased]" or own:
        return []
    return ["CHANGELOG.md:%d: the first section is %r; it must be \"## [Unreleased]\" "
            "or VERSION's, \"## [%s] - YYYY-MM-DD\"" % (n, first, version)]


def failures(root, release):
    """Returns every failure of the tree at root."""
    with open(os.path.join(root, "VERSION"), encoding="utf-8") as f:
        version = f.read().strip()
    return page_failures(root, version) + changelog_failures(root, version, release)


def self_test():
    """Checks the check on a tree with each kind of place, right and wrong,
    and both changelog forms, and the rules of a release's line; returns 0 when it finds exactly the planted
    failures."""
    with tempfile.TemporaryDirectory() as root:
        def write(rel, text):
            os.makedirs(os.path.dirname(os.path.join(root, rel)) or root, exist_ok=True)
            with open(os.path.join(root, rel), "w", encoding="utf-8") as f:
                f.write(text)
        write("VERSION", "2.1.0\n")
        write("README.md", "docker pull ghcr.io/amrshadid/nopacs:2.1.0\n"
                           "From 1.0.0 on the versions are stable.\n"
                           "**Stable release · v2.0.0.** Upgraded in place.\n")
        write("SECURITY.md", "The newest release is the stable\n`v2.0.0`.\n")
        write("docs/start/connect.md", "curl -fLO https://github.com/amrshadid/nopacs/releases/download/v2.1.0/x\n"
                                       "<https://github.com/amrshadid/nopacs/releases/tag/v1.9.0>\n"
                                       "```\nnopacs v2.0.1 (commit 1a2b3c4d5e6f, go1.26.11)\n```\n")
        write("docs/operate/containerization.md", "The newest release is\nv2.1.0, its image has the tags `2.0.0`,\n"
                                                  "and an image with no tag takes `:2.1.0`; add `:1.9.0` to it.\n")
        write("website/components/tabs.tsx", "'docker run shadidamr/nopacs:0.1.0-rc.2 init'\n")
        write("website/components/node_modules/x.ts", "ghcr.io/amrshadid/nopacs:0.0.1\n")
        write("CHANGELOG.md", "# Changelog\n\n## [Unreleased]\n\n## [2.0.0] - 2026-01-01\n")
        got = failures(root, False)
        released = failures(root, True)
        write("CHANGELOG.md", "# Changelog\n\n## [2.1.0] - 2026-02-01\n\n## [2.0.0] - 2026-01-01\n")
        ready = changelog_failures(root, "2.1.0", True)
    wrong = release_line.self_test()
    if wrong:
        print("versions self-test: release_line answered wrong (case, got, want): %r" % wrong)
        return 1
    want = 7
    if len(got) != want or len(released) != want + 2 or ready:
        print("versions self-test: want %d failures, %d for a release and none for a "
              "ready changelog; got %d, %d, %d:" % (want, want + 2, len(got), len(released), len(ready)))
        for line in got + released + ready:
            print("  " + line)
        return 1
    return 0


def main(argv):
    """Runs the check (or its self-test); returns the exit status."""
    if argv and argv[0] == "--self-test":
        return self_test()
    release = bool(argv) and argv[0] == "--release"
    if release:
        argv = argv[1:]
    root = argv[0] if argv else "."
    found = failures(root, release)
    for line in found:
        print(line)
    return 1 if found else 0
