"""Put one SPDX license line at the top of every source file the repository
writes by hand, or check that each has it.

    spdx.py [--check] [--self-test] [root]

The identifier is the license LICENSE states. Go, Python, shell, proto,
TypeScript and ES module files are covered; generated files (a "DO NOT EDIT" or "@generated" line near the
top, and everything under gen/) are left as the generator wrote them, since the
next run of the generator would remove the line. Without --check the line is
added where it is missing; with it nothing is written and the files that lack
the line, or carry another identifier, are listed and the status is 1.

Where the line goes, and why:
  Go      first line, then a blank line. The blank line keeps a package comment
          that follows from becoming part of the SPDX comment, and a
          "//go:build" line may follow other line comments as long as a blank
          line comes after it, which gofmt keeps.
  Python, shell
          after a "#!" line when there is one, else first, so the interpreter
          line stays on line one and a module docstring stays a docstring.
  proto   first line, before the syntax statement; comments may precede it.
  TypeScript, ES module
          first line, then a blank line, as Go; after a "#!" line when there
          is one, so the interpreter line stays on line one.

Standard library only.
"""

import os
import re
import sys
import tempfile

from nopacs_scripts import licenses
from nopacs_scripts.report import Failure

SKIPPED_DIRS = {"gen", "node_modules", "bin", "vendor", "testdata", "__pycache__"}
# next-env.d.ts is written again by Next.js on every website build, which would
# drop an added line; git ignores it, so a clone never holds it.
SKIPPED_FILES = {"next-env.d.ts"}
SPDX = re.compile(r"SPDX-License-Identifier:\s*(\S+)")
GENERATED = re.compile(r"DO NOT EDIT|@generated", re.I)
KINDS = {".go": "go", ".py": "hash", ".sh": "hash", ".proto": "go", ".ts": "go", ".tsx": "go", ".mjs": "go"}


def license_id(root):
    """Returns the SPDX identifier LICENSE states, a Failure if it is not one
    this repository can name."""
    with open(os.path.join(root, "LICENSE"), encoding="utf-8") as f:
        found = licenses.classify(f.read())
    if found is None:
        raise Failure("spdx: LICENSE is not a license this tool can name")
    return found


def source_files(root):
    """Returns the relative paths of the hand-written files of a kind it
    covers, in order. Hidden directories and the skipped ones are not entered."""
    out = []
    for here, dirs, names in os.walk(root):
        dirs[:] = sorted(d for d in dirs if not d.startswith(".") and d not in SKIPPED_DIRS)
        for name in sorted(names):
            if os.path.splitext(name)[1] in KINDS and name not in SKIPPED_FILES:
                out.append(os.path.relpath(os.path.join(here, name), root))
    return out


def existing(lines):
    """Returns the identifier of an SPDX line among the first lines, or None."""
    for line in lines[:5]:
        m = SPDX.search(line)
        if m:
            return m.group(1)
    return None


def with_line(kind, text, ident):
    """Returns text with the SPDX line added where kind puts it."""
    if kind == "go":
        if text.startswith("#!"):
            first, _, rest = text.partition("\n")
            return "%s\n// SPDX-License-Identifier: %s\n\n%s" % (first, ident, rest)
        return "// SPDX-License-Identifier: %s\n\n%s" % (ident, text)
    line = "# SPDX-License-Identifier: %s\n" % ident
    if text.startswith("#!"):
        first, _, rest = text.partition("\n")
        return first + "\n" + line + rest
    return line + text


def process(root, check):
    """Returns the relative paths that lack the line or carry another
    identifier, and writes the missing ones unless check is set. A file with a
    different identifier is reported and never rewritten."""
    ident = license_id(root)
    wrong = []
    for rel in source_files(root):
        path = os.path.join(root, rel)
        with open(path, encoding="utf-8", newline="") as f:
            text = f.read()
        lines = text.split("\n")
        if any(GENERATED.search(line) for line in lines[:30]):
            continue
        have = existing(lines)
        if have == ident:
            continue
        wrong.append(rel if have is None else "%s (has %s)" % (rel, have))
        if have is None and not check:
            kind = KINDS[os.path.splitext(rel)[1]]
            with open(path, "w", encoding="utf-8", newline="") as f:
                f.write(with_line(kind, text, ident))
    return wrong


def self_test():
    """Checks where the line goes for each kind, that a second run changes
    nothing, that --check writes nothing, and that a generated file and one
    with another identifier are left alone."""
    with tempfile.TemporaryDirectory() as root:
        files = {
            "LICENSE": open(os.path.join(os.path.dirname(licenses.__file__), "..", "..", "..", "LICENSE"), encoding="utf-8").read(),
            "a.go": "// Package a does a.\npackage a\n",
            "b.go": "//go:build linux\n\npackage b\n",
            "gen_c.go": "// Code generated by x. DO NOT EDIT.\n\npackage c\n",
            "d.go": "// SPDX-License-Identifier: MIT\n\npackage d\n",
            "e.py": "#!/usr/bin/env python3\n\"\"\"Doc.\"\"\"\n",
            "f.sh": "#!/usr/bin/env bash\nset -e\n",
            "g.proto": "syntax = \"proto3\";\n",
            "h.ts": "/** Doc. */\nexport const h = 1;\n",
            "i.mjs": "#!/usr/bin/env node\nimport x from \"x\";\n",
            "j.tsx": "export const J = () => <p />;\n",
        }
        for name, text in files.items():
            with open(os.path.join(root, name), "w", encoding="utf-8") as f:
                f.write(text)
        ident = license_id(root)
        before = {n: open(os.path.join(root, n), encoding="utf-8").read() for n in files}
        wrong = process(root, True)
        assert sorted(wrong) == ["a.go", "b.go", "d.go (has MIT)", "e.py", "f.sh", "g.proto", "h.ts", "i.mjs", "j.tsx"], wrong
        assert before == {n: open(os.path.join(root, n), encoding="utf-8").read() for n in files}, "--check wrote"
        process(root, False)
        want = {
            "a.go": "// SPDX-License-Identifier: %s\n\n// Package a does a.\npackage a\n" % ident,
            "b.go": "// SPDX-License-Identifier: %s\n\n//go:build linux\n\npackage b\n" % ident,
            "gen_c.go": files["gen_c.go"], "d.go": files["d.go"],
            "e.py": "#!/usr/bin/env python3\n# SPDX-License-Identifier: %s\n\"\"\"Doc.\"\"\"\n" % ident,
            "f.sh": "#!/usr/bin/env bash\n# SPDX-License-Identifier: %s\nset -e\n" % ident,
            "g.proto": "// SPDX-License-Identifier: %s\n\nsyntax = \"proto3\";\n" % ident,
            "h.ts": "// SPDX-License-Identifier: %s\n\n/** Doc. */\nexport const h = 1;\n" % ident,
            "i.mjs": "#!/usr/bin/env node\n// SPDX-License-Identifier: %s\n\nimport x from \"x\";\n" % ident,
            "j.tsx": "// SPDX-License-Identifier: %s\n\nexport const J = () => <p />;\n" % ident,
        }
        for name, text in want.items():
            got = open(os.path.join(root, name), encoding="utf-8").read()
            assert got == text, "%s: %r" % (name, got)
        assert process(root, True) == ["d.go (has MIT)"], "second run is not quiet"
    print("spdx: self-test passed")
    return 0


def main(argv):
    if "--self-test" in argv:
        return self_test()
    check = "--check" in argv
    args = [a for a in argv if not a.startswith("--")]
    root = os.path.abspath(args[0] if args else ".")
    wrong = process(root, check)
    if check:
        for rel in wrong:
            print("spdx: " + rel)
        if wrong:
            print("spdx: %d file(s) lack the SPDX line; run scripts/tools/spdx.py" % len(wrong), file=sys.stderr)
            return 1
        print("spdx: every source file has its SPDX line")
        return 0
    for rel in wrong:
        print("spdx: " + rel)
    print("spdx: %d file(s) changed or reported" % len(wrong))
    return 0
