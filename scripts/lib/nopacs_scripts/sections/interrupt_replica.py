# SPDX-License-Identifier: Apache-2.0
"""The replica group of the interruption harness: a second storage attached
as a replica, the server killed at the steps of its copy, and the replica
judged after each restart by os.walk and hashlib alone: the same keys as its
primary, the same bytes, and every series in step by the API's own count.
interrupt.py runs it."""

import os
import time

from nopacs_scripts.interrupt import setup, studies
from nopacs_scripts.whole import listing


def replica_status(p):
    """The first replica `replica list` shows for the tenant, as the API
    names its fields; an empty dict when none is listed."""
    got = p.mj("replica", "list", "lab").get("replicas", [])
    return got[0] if got else {}


def wait_in_step(p, series, timeout=150):
    """Waits until the replica holds every series in step and none is
    waiting or being copied; returns the status as last read."""
    deadline = time.time() + timeout
    st = {}
    while time.time() < deadline:
        st = replica_status(p)
        if int(st.get("seriesInStep", 0)) == series and not int(st.get("seriesPending", 0)) and not int(st.get("seriesCopying", 0)):
            return st
        time.sleep(0.5)
    return st


def same_keys(p):
    """(keys the primary holds that the replica lacks or holds with other
    bytes, keys only the replica holds, how many keys the primary holds),
    over every object under the two storages' roots."""
    a, b = listing(p.storage_root("lab", "main")), listing(p.storage_root("lab", "copy"))
    return sorted(k for k in a if b.get(k) != a[k]), sorted(k for k in b if k not in a), len(a)


def kill_round(p, name, step, trigger):
    """Arms the server at step, runs trigger (what makes it copy), waits for
    it to die there, restarts it; returns (what the replica held at the
    kill, the status the restart settled to) after the checks are printed."""
    p.arm(step)
    trigger()
    killed, seen = p.died()
    held_then = listing(p.storage_root("lab", "copy"))
    p.restart()
    p.result("%s: the server stopped there" % name, killed, seen)
    return held_then


def group_replica(p):
    """A replica attached to a tenant that already holds two series: the
    server killed after the objects of the first series' copy were put and
    before its manifest, restarted, and the replica comes in step with the
    same keys and bytes; then a series archived with the server armed to
    die after its manifest is put, killed, restarted, in step again."""
    setup(p)
    studies(p, "Replica", 2, ["CT_small.dcm", "MR_small.dcm"])
    p.m("storage", "add", "lab", "copy", "--type", "dir", "--root", "fast", "--path", "copy")
    primary_keys = listing(p.storage_root("lab", "main"))
    held_then = kill_round(p, "attaching a replica killed after a series' objects are copied", "replica:copy:objects",
                           lambda: p.run("replica", "attach", "lab", "copy", "--primary", "main"))
    manifests = sorted(k for k in held_then if k.startswith("meta/") and k.endswith("manifest.json"))
    objects = sorted(k for k in held_then if k.startswith("data/"))
    p.result("replica killed at objects: the copy had put objects but not every manifest, the order the replica's whole series rests on",
             objects and len(manifests) < len([k for k in primary_keys if k.startswith("meta/") and k.endswith("manifest.json")]),
             "%d objects and %d manifests on the replica at the kill (os.walk); the primary has %d manifests"
             % (len(objects), len(manifests), len([k for k in primary_keys if k.endswith("manifest.json")])), p.warnings())
    st = wait_in_step(p, 2)
    lacking, extra, n = same_keys(p)
    p.result("replica killed at objects: after the restart the replica is in step with the same keys and the same bytes as its primary",
             int(st.get("seriesInStep", 0)) == 2 and not lacking and not extra and n > 0,
             "series in step %s, pending %s; %d of the primary's %d keys missing or different on the replica (hashlib), %d keys only the replica holds"
             % (st.get("seriesInStep", 0), st.get("seriesPending", 0), len(lacking), n, len(extra)), lacking[:4] + extra[:4] + p.warnings())
    # A series that arrives after the attach is copied as it arrives; killed
    # right after its manifest is put, before the copy is recorded ended.
    p.arm("replica:copy:manifest")
    studies(p, "Arrival", 1, ["CT_small.dcm"])
    killed, seen = p.died()
    p.restart()
    p.result("replica killed at manifest: the server stopped there", killed, seen)
    st = wait_in_step(p, 3)
    lacking, extra, n = same_keys(p)
    p.result("replica killed at manifest: after the restart the new series is in step too, the same keys and bytes as its primary",
             int(st.get("seriesInStep", 0)) == 3 and not lacking and not extra,
             "series in step %s, pending %s; %d of the primary's %d keys missing or different on the replica (hashlib), %d keys only the replica holds"
             % (st.get("seriesInStep", 0), st.get("seriesPending", 0), len(lacking), n, len(extra)), lacking[:4] + extra[:4] + p.warnings())


GROUPS = {"replica": group_replica}
