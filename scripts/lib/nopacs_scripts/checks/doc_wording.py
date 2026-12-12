# SPDX-License-Identifier: Apache-2.0
"""Fail on a phrase in the public text that claims more than NoPACs does.

It reads README.md, CONFORMANCE.md, every Markdown page under docs/ and the
site's pages and components (website/app, website/components,
website/content), and fails on each phrase below, case ignored. Each phrase
promises something no software can promise or that NoPACs does not do: the
US Department of Health and Human Services certifies no product as HIPAA
compliant and calls such marketing misleading; de-identified data still
leaves a site when an assistant reads it; "anonymized" is a legal term in
GDPR with a stronger meaning than de-identified; and no filter stops prompt
injection, so "guardrails" against it overclaims. A page that needs to name
such a phrase (to warn against it) cannot pass: say what is true instead.

Prints path:line: phrase: line for each failure; exit status 1 on any, 0 on
none.

Usage: doc-wording.py [root]. root defaults to the current directory.
doc-wording.py --self-test checks the check against a small tree of its own.
Standard library only.
"""

import os
import re
import tempfile

# Each entry is (pattern, what to write instead). Patterns match across a
# hyphen or a space, and spelling variants, so a reworded claim is caught too.
FORBIDDEN = (
    (r"\bhipaa[- ]compliant\b", "built to meet technical requirements of HIPAA; no legal claim"),
    (r"\bhipaa[- ]compliance\b", "built to meet technical requirements of HIPAA; no legal claim"),
    (r"\bgdpr[- ](?:ready|compliant)\b", "built to meet technical requirements of GDPR; no legal claim"),
    (r"\bzero phi\b", "a masked key is never answered an original value"),
    (r"\bnever leaves? (?:your|the) (?:site|premises|network|hospital)\b",
     "what the assistant reads goes to its model's vendor"),
    # The claim form only: "anonymize" names go-dicom's package and a search
    # term, and "anonymization" a site's own process outside NoPACs.
    (r"\b(?:anonymi[sz]ed|fully anonymous)\b", "de-identified"),
    (r"\b(?:ai|assistant|model) (?:cannot|can't|never) sees? (?:any )?patient data\b",
     "a masked key is never answered an original value"),
    (r"\bai[- ]diagnos(?:is|es|tic)\b", "a description of the pictures, not a reading"),
    (r"\bclinically validated\b", "no medical-device claim"),
    (r"\bprivacy guaranteed\b", "say what masking protects and what it does not"),
    (r"\bguardrails?\b", "name the structural limit (no tool sends data out)"),
    (r"\bsafe to use with (?:any |your )?(?:ai|assistant|model|chatbot|llm)\b",
     "what the assistant reads goes to its model's vendor"),
)

PATTERNS = tuple((re.compile(p, re.IGNORECASE), instead) for p, instead in FORBIDDEN)

# website/content/docs is a generated copy of docs/ (ignored by git), read
# once already as docs/.
SITE_DIRS = ("website/app", "website/components", "website/content")
SKIP = ("node_modules", "out", ".next")
GENERATED = os.path.join("website", "content", "docs")
SITE_SUFFIXES = (".tsx", ".ts", ".mdx", ".md", ".json")


def pages(root):
    """Returns the paths, relative to root, of the public text the check reads."""
    out = []
    for name in ("README.md", "CONFORMANCE.md"):
        if os.path.isfile(os.path.join(root, name)):
            out.append(name)
    walks = [("docs", (".md",))] + [(d, SITE_SUFFIXES) for d in SITE_DIRS]
    for top, suffixes in walks:
        for base, dirs, files in os.walk(os.path.join(root, top)):
            dirs[:] = sorted(d for d in dirs if d not in SKIP
                             and os.path.relpath(os.path.join(base, d), root) != GENERATED)
            for name in sorted(files):
                if name.endswith(suffixes):
                    out.append(os.path.relpath(os.path.join(base, name), root))
    return out


def failures(root):
    """Returns one line per forbidden phrase found: path:line: phrase: text."""
    out = []
    for rel in pages(root):
        with open(os.path.join(root, rel), encoding="utf-8") as f:
            for number, line in enumerate(f, 1):
                for pattern, instead in PATTERNS:
                    found = pattern.search(line)
                    if found:
                        out.append("%s:%d: %r (write instead: %s): %s"
                                   % (rel, number, found.group(0), instead, line.strip()))
    return out


def self_test():
    """Checks the check on a tree with one clean page and one of each kind of
    failure; returns 0 when it finds exactly the planted phrases."""
    planted = [
        "Our HIPAA-compliant archive.",
        "Data is anonymised before it is stored.",
        "Your data never leaves your site.",
        "Prompt guardrails keep it safe.",
        "It is safe to use with any AI assistant.",
    ]
    with tempfile.TemporaryDirectory() as root:
        os.makedirs(os.path.join(root, "docs"))
        os.makedirs(os.path.join(root, "website", "app"))
        os.makedirs(os.path.join(root, "website", "app", "node_modules"))
        with open(os.path.join(root, "README.md"), "w", encoding="utf-8") as f:
            f.write("A masked key is never answered an original value.\n"
                    "De-identified data can still point to a person.\n")
        # A page of the planted tree, named by its parts.
        with open(os.path.join(root, "docs", "planted" + ".md"), "w", encoding="utf-8") as f:
            f.write("\n".join(planted[:3]) + "\n")
        with open(os.path.join(root, "website", "app", "page.tsx"), "w", encoding="utf-8") as f:
            f.write("\n".join(planted[3:]) + "\n")
        with open(os.path.join(root, "website", "app", "node_modules", "x.ts"), "w",
                  encoding="utf-8") as f:
            f.write("HIPAA compliant, from a dependency, not ours.\n")
        got = failures(root)
    if len(got) != len(planted):
        print("doc-wording self-test: want %d failures, got %d:" % (len(planted), len(got)))
        for line in got:
            print("  " + line)
        return 1
    return 0


def main(argv):
    """Runs the check (or its self-test); returns the exit status."""
    if argv and argv[0] == "--self-test":
        return self_test()
    root = argv[0] if argv else "."
    found = failures(root)
    for line in found:
        print(line)
    return 1 if found else 0
