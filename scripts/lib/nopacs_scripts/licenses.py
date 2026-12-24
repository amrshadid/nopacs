# SPDX-License-Identifier: Apache-2.0
"""The licenses of what the two binaries link: which modules they are, which
license each carries, and the third-party notices text built from them.

Written here, not taken from a tool, so the repository gains no dependency and
the rules (the allow list, the files that count as a license, what is shipped
verbatim) are in one short file a reader can audit. Arguments in, data out; the
only thing it runs is the go command, to learn which packages a binary links.
"""

import os
import re
import subprocess

from nopacs_scripts.report import Failure

# The binaries and the operating systems they are built for. A module reached
# on only one system (x/sys on Windows, a terminal package on Unix) is still
# linked into a shipped binary, so the set is the union over all three.
BINARIES = ("nopacs-server", "nopacs")
SYSTEMS = ("linux", "darwin", "windows")

# The licenses a linked module may carry. MPL-2.0 is allowed because its terms
# are per file: unmodified files stay under it and nothing else is touched.
ALLOWED = (
    "MIT", "BSD-2-Clause", "BSD-3-Clause", "Apache-2.0", "ISC", "MPL-2.0",
    "Unlicense", "CC0-1.0", "Zlib", "SQLite-public-domain",
)

# A license file is recognized by name; a file named in NOTICES is shipped
# verbatim and not classified (Apache-2.0 requires a NOTICE to travel with the
# work; the others are lists of upstream notices, not terms of their own).
LICENSE_NAME = re.compile(r"^(LICENSE|LICENCE|COPYING|UNLICENSE)([-_.][A-Za-z0-9_.-]*)?$", re.I)
NOTICE_NAME = re.compile(r"^(NOTICE|PATENTS|THIRD[_-]PARTY[_-]NOTICES)(\.[a-z]+)?$|^LICENSE-3RD-PARTY\.md$", re.I)

# A file that names a license-like file but holds none: modernc.org/memory's
# LICENSE-LOGO is a one-line link to the origin of an image that is not part
# of any Go package.
NOT_A_LICENSE = {"LICENSE-LOGO"}

# Marker text of each license, matched on lower-cased text with whitespace
# collapsed. A license is named only when every pattern of its entry matches.
MARKERS = (
    ("Apache-2.0", (r"apache license", r"version 2\.0, january 2004")),
    ("MPL-2.0", (r"mozilla public license,? version 2\.0",)),
    ("Unlicense", (r"this is free and unencumbered software released into the public domain",)),
    ("CC0-1.0", (r"cc0 1\.0 universal",)),
    ("SQLite-public-domain", (r"sqlite is public domain", r"dedicated to the public domain by the authors")),
    ("Zlib", (r"this software is provided ['\"]as-is['\"]", r"altered source versions must be plainly marked")),
    # ISC as the ISC wrote it ("and/or distribute") and as OpenBSD's copy
    # reads ("and distribute"); the SPDX template takes both.
    ("ISC", (r"permission to use, copy, modify, and(/or)? distribute this software for any purpose with or without fee",)),
    ("MIT", (r"permission is hereby granted, free of charge, to any person obtaining a copy",
             r"the above copyright notice and this permission notice shall be included")),
    ("BSD-3-Clause", (r"redistribution and use in source and binary forms",
                      r"redistributions in binary form must reproduce",
                      r"neither the name|nor the names of its contributors|the name of .{1,80} nor the names")),
    ("BSD-2-Clause", (r"redistribution and use in source and binary forms",
                      r"redistributions in binary form must reproduce")),
)


def go_output(root, args, goos=None):
    """Runs the go command in root with cgo off and returns its standard
    output; a failure is a Failure naming the command and what it said."""
    env = dict(os.environ, CGO_ENABLED="0")
    if goos:
        env["GOOS"] = goos
    run = subprocess.run(["go", *args], cwd=root, env=env, capture_output=True, text=True)
    if run.returncode != 0:
        raise Failure("licenses: go %s failed: %s" % (" ".join(args), run.stderr.strip()))
    return run.stdout


def linked_modules(root):
    """Returns {module path: (version, directory, set of binaries)} for every
    module outside the standard library that either binary links on any of
    the systems, the repository's own module excluded."""
    found = {}
    template = "{{if and .Module (not .Standard)}}{{.Module.Path}}\t{{.Module.Version}}\t{{.Module.Dir}}\t{{.Module.Main}}{{end}}"
    for binary in BINARIES:
        for goos in SYSTEMS:
            out = go_output(root, ["list", "-deps", "-f", template, "./cmd/" + binary], goos)
            for line in out.splitlines():
                if not line:
                    continue
                path, version, directory, main = line.split("\t")
                if main == "true":
                    continue
                if not directory or not os.path.isdir(directory):
                    raise Failure("licenses: module %s %s is not in the module cache; run go mod download" % (path, version))
                entry = found.setdefault(path, (version, directory, set()))
                if entry[0] != version:
                    raise Failure("licenses: %s is linked at two versions, %s and %s" % (path, entry[0], version))
                entry[2].add(binary)
    return found


def read_text(path):
    """Reads a license file as text with Unix line ends and exactly one final
    newline, so a file saved with other line ends gives the same notices."""
    with open(path, "rb") as f:
        text = f.read().decode("utf-8", "replace")
    return text.replace("\r\n", "\n").replace("\r", "\n").strip("\n") + "\n"


def classify(text):
    """Returns the id of the license a text states, or None. Markers are
    checked in order, so a text that holds several (a notice that quotes
    another license) is named for the first, most specific one."""
    flat = re.sub(r"\s+", " ", text.lower())
    for name, patterns in MARKERS:
        if all(re.search(p, flat) for p in patterns):
            return name
    return None


def license_files(directory):
    """Returns (licenses, notices): the names of the files in a module's
    top directory that state its terms, and those shipped without being
    classified. Sorted, so the output is the same on every machine."""
    licenses, notices = [], []
    for name in sorted(os.listdir(directory)):
        if not os.path.isfile(os.path.join(directory, name)) or name in NOT_A_LICENSE:
            continue
        if NOTICE_NAME.match(name):
            notices.append(name)
        elif LICENSE_NAME.match(name):
            licenses.append(name)
    return licenses, notices


def describe(path, version, directory):
    """Returns (ids, files): the sorted license ids of a module and its files
    as (name, text, kind) with kind "license" or "notice". An unreadable or
    unrecognized license file, or a module with none, is a Failure naming
    the module: it is never guessed."""
    licenses, notices = license_files(directory)
    if not licenses:
        raise Failure("licenses: %s %s has no license file" % (path, version))
    files, ids = [], set()
    for name in licenses:
        text = read_text(os.path.join(directory, name))
        found = classify(text)
        if found is None:
            raise Failure("licenses: %s %s: %s is not a license this check knows" % (path, version, name))
        ids.add(found)
        files.append((name, text, "license"))
    for name in notices:
        files.append((name, read_text(os.path.join(directory, name)), "notice"))
    return sorted(ids), files


def go_license(root):
    """Returns (id, text) of the license of Go itself, from the toolchain that
    builds the binaries: the standard library and the runtime are linked in."""
    goroot = go_output(root, ["env", "GOROOT"]).strip()
    text = read_text(os.path.join(goroot, "LICENSE"))
    return classify(text), text


def audit(root):
    """Returns (rows, problems): rows of (module, version, license ids,
    binaries) for Go and every linked module, and the lines naming each
    license outside ALLOWED. Descriptions that cannot be made raise."""
    rows, problems = [], []
    gid, _ = go_license(root)
    rows.append(("Go standard library and runtime", "toolchain", [gid or "unknown"], list(BINARIES)))
    if gid not in ALLOWED:
        problems.append("Go's own license is %s, not on the allow list" % gid)
    for path, (version, directory, binaries) in sorted(linked_modules(root).items()):
        ids, _ = describe(path, version, directory)
        rows.append((path, version, ids, sorted(binaries)))
        for i in ids:
            if i not in ALLOWED:
                problems.append("%s %s: license %s is not on the allow list" % (path, version, i))
    return rows, problems


RULE = "=" * 78


def notices(root):
    """Returns the third-party notices text: one section for Go and one for
    each linked module with its path, version, the binaries that link it, its
    license ids and every license and notice file in full, in a fixed order."""
    out = [
        "nopacs third-party notices\n",
        "nopacs is licensed under the Apache License, Version 2.0 (see LICENSE). The binaries\n"
        "nopacs-server and nopacs link the software below, each under its own license, which is\n"
        "reproduced here as its terms require. A module's section names the binaries that link it.\n"
        "MPL-2.0 terms, where a module carries them, apply per file to that module's own files.\n",
    ]
    gid, gtext = go_license(root)
    out.append(section("Go standard library and runtime", "the Go toolchain that built the binary",
                       [gid], BINARIES, [("LICENSE", gtext, "license")]))
    for path, (version, directory, binaries) in sorted(linked_modules(root).items()):
        ids, files = describe(path, version, directory)
        out.append(section(path, version, ids, binaries, files))
    return "\n".join(out)


def section(name, version, ids, binaries, files):
    """One module's block of the notices text."""
    head = [RULE, "Module: %s" % name, "Version: %s" % version,
            "License: %s" % ", ".join(ids), "Linked by: %s" % ", ".join(sorted(binaries)), RULE, ""]
    body = []
    for fname, text, kind in files:
        body.append("--- %s (%s) ---\n\n%s" % (fname, kind, text))
    return "\n".join(head) + "\n".join(body)
