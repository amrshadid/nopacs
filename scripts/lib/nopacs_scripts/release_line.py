# SPDX-License-Identifier: Apache-2.0
"""Where a release stands among those already out, for the release workflows.

A patch of an older line (1.0.3 once 1.1.0 is out) is published from its own
branch, release/1.0, and must never take the names that point at the newest
release: the image's major and latest tags, GitHub's latest release, npm's
latest tag. Plain functions: arguments in, data out.
"""

import re

STABLE = re.compile(r"v?(\d+)\.(\d+)\.(\d+)")


def parse(version):
    """The (major, minor, patch) of a stable version such as 1.2.3 or v1.2.3;
    None for a pre-release or anything else."""
    m = STABLE.fullmatch(version.strip())
    return tuple(int(n) for n in m.groups()) if m else None


def is_newest(version, tags):
    """Whether version is at least every stable release among tags (git tag
    names such as v1.0.0; pre-releases and other names are ignored). A
    pre-release is never the newest stable release."""
    own = parse(version)
    if own is None:
        return False
    return all(own >= t for t in (parse(tag) for tag in tags) if t is not None)


def moving_names(version, tags):
    """The image's names that move to a version: its major.minor when it is
    the newest of that line, its major and latest when it is the newest of
    all; none for a pre-release."""
    own = parse(version)
    if own is None:
        return []
    line = [t for t in tags if (parse(t) or ())[:2] == own[:2]]
    names = ["%d.%d" % own[:2]] if is_newest(version, line) else []
    return names + (["%d" % own[0], "latest"] if is_newest(version, tags) else [])


def before(version, tags):
    """The tag of the newest stable release below version, the one most sites
    upgrade from: v1.1.0 for 1.1.1, and for 1.2.0-rc.1 v1.1.1. A pre-release
    counts as the version it leads to. None when there is none."""
    own = parse(version.strip().split("-", 1)[0])
    older = [t for t in (parse(tag) for tag in tags) if t is not None and own is not None and t < own]
    return "v%d.%d.%d" % max(older) if older else None


def branch_of(version):
    """The maintenance branch of a stable version's line: release/X.Y."""
    own = parse(version)
    if own is None:
        raise ValueError("%r is not a stable version" % version)
    return "release/%d.%d" % own[:2]


def npm_tag(version, tags):
    """The npm dist-tag a version is published under: next for a
    pre-release, latest for the newest stable release, release-X.Y for a
    patch of an older line (npm install then never takes it unasked)."""
    if parse(version) is None:
        return "next"
    if is_newest(version, tags):
        return "latest"
    return "release-%d.%d" % parse(version)[:2]


def self_test():
    """Returns the cases that do not answer as expected (none when sound)."""
    tags = ["v0.1.0-rc.1", "v0.1.0-rc.2", "v1.0.0", "v1.0.1", "v1.1.0", "other"]
    cases = (
        (is_newest("1.1.1", tags), True),
        (is_newest("1.1.0", tags), True),
        (is_newest("1.0.2", tags), False),
        (is_newest("1.2.0-rc.1", tags), False),
        (is_newest("2.0.0", []), True),
        (moving_names("1.1.1", tags), ["1.1", "1", "latest"]),
        (moving_names("1.0.2", tags), ["1.0"]),
        (moving_names("1.0.0", tags), []),
        (moving_names("1.2.0-rc.1", tags), []),
        (before("1.1.1", tags), "v1.1.0"),
        (before("1.1.0", tags), "v1.0.1"),
        (before("1.2.0-rc.1", tags), "v1.1.0"),
        (before("1.0.0", tags), None),
        (branch_of("1.0.2"), "release/1.0"),
        (npm_tag("1.0.2", tags), "release-1.0"),
        (npm_tag("1.1.1", tags), "latest"),
        (npm_tag("1.2.0-rc.1", tags), "next"),
    )
    return [(n, got, want) for n, (got, want) in enumerate(cases) if got != want]
