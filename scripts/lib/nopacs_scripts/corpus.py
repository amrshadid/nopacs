# SPDX-License-Identifier: Apache-2.0
"""The public files the proof of kinds of imaging uses, and where they live.

Nothing binary is committed: corpus_manifest.json pins each file by URL,
SHA-256 and size, with its license and attribution, and fetch() downloads the
ones the cache lacks and checks each against its pin. The cache is outside the
checkout (NOPACS_KINDS_CORPUS, default ~/.cache/nopacs/kinds). Files the proof
needs that no public source has (video, a two-part whole slide image, key
object notes, presentation states, planted words) are built from fetched
ones by nopacs_scripts.corpusbuild into the cache's built/ directory.

Plain functions: arguments in, data out.
"""

import hashlib
import json
import os
import time
import urllib.error
import urllib.request

from nopacs_scripts.report import Failure

MANIFEST = os.path.join(os.path.dirname(os.path.abspath(__file__)), "corpus_manifest.json")
ENV = "NOPACS_KINDS_CORPUS"
CHUNK = 1 << 20


def cache_dir():
    """The cache directory: NOPACS_KINDS_CORPUS, else ~/.cache/nopacs/kinds."""
    return os.environ.get(ENV) or os.path.join(os.path.expanduser("~"), ".cache", "nopacs", "kinds")


def manifest():
    """The manifest's entries, in file order."""
    with open(MANIFEST) as f:
        return json.load(f)["files"]


def entry(id):
    """The manifest entry with the id given."""
    for e in manifest():
        if e["id"] == id:
            return e
    raise Failure("the corpus manifest has no file %r" % id)


def fetched_path(e, cache=None):
    """Where the cache keeps the manifest entry e."""
    return os.path.join(cache or cache_dir(), "public", e["file"])


def path(id, cache=None):
    """The cached path of a fetched file by its id; raises Failure when the
    file is not in the cache (run scripts/tools/fetch-corpus.py)."""
    p = fetched_path(entry(id), cache)
    if not os.path.exists(p):
        raise Failure("the corpus file %s is not in %s: run scripts/tools/fetch-corpus.py" % (id, os.path.dirname(p)))
    return p


def built_path(name, cache=None):
    """The path a built (generated) file has in the cache."""
    return os.path.join(cache or cache_dir(), "built", name)


def sha256_of(p):
    """The SHA-256 of a file, in lowercase hexadecimal."""
    h = hashlib.sha256()
    with open(p, "rb") as f:
        for block in iter(lambda: f.read(CHUNK), b""):
            h.update(block)
    return h.hexdigest()


def check(e, cache=None):
    """What is wrong with the cached copy of e: None when it is there and
    equals its pin, else a sentence naming the file."""
    p = fetched_path(e, cache)
    if not os.path.exists(p):
        return "%s is not in the cache" % e["file"]
    if os.path.getsize(p) != e["size"]:
        return "%s is %d bytes, its pin says %d (%s)" % (e["file"], os.path.getsize(p), e["size"], e["url"])
    if sha256_of(p) != e["sha256"]:
        return "%s has another SHA-256 than its pin (%s): the source changed, or the file is damaged" % (e["file"], e["url"])
    return None


# How many times a download is tried, and the longest wait between two.
# A host that serves many files to many runners answers 429 Too Many
# Requests, or a 5xx, for a while; a fetch of the whole corpus once failed
# on GitHub's raw file host that way.
ATTEMPTS, LONGEST_WAIT = 6, 60


def download(url, dest, timeout=300, sleep=time.sleep):
    """Downloads url (http, https or ftp) to dest through a temporary name,
    so a file that is half there is never taken for a whole one. A refusal
    that passes by itself (429, a 5xx, a broken connection) is tried again,
    after the wait the server's Retry-After names or a doubling one."""
    os.makedirs(os.path.dirname(dest), exist_ok=True)
    tmp = dest + ".part"
    req = urllib.request.Request(url, headers={"User-Agent": "nopacs-kinds-corpus"})
    for attempt in range(ATTEMPTS):
        try:
            with urllib.request.urlopen(req, timeout=timeout) as r, open(tmp, "wb") as f:
                for block in iter(lambda: r.read(CHUNK), b""):
                    f.write(block)
            os.replace(tmp, dest)
            return
        except urllib.error.HTTPError as err:
            if (err.code != 429 and err.code < 500) or attempt == ATTEMPTS - 1:
                raise
            wait = retry_after(err.headers.get("Retry-After"), 5 * 2 ** attempt)
        except (urllib.error.URLError, OSError):
            if attempt == ATTEMPTS - 1:
                raise
            wait = 5 * 2 ** attempt
        sleep(min(wait, LONGEST_WAIT))


def retry_after(value, otherwise):
    """The seconds a Retry-After header of seconds names, or otherwise."""
    try:
        return max(0, int(value))
    except (TypeError, ValueError):
        return otherwise


def fetch(cache=None, optional=False, log=print, kinds=()):
    """Downloads every manifest file the cache lacks or has changed (the
    optional ones only when optional is set; only those of the kinds named,
    when kinds is not empty) and checks each against its pin. Returns the
    list of problems, empty when every file is there and whole."""
    problems = []
    for e in manifest():
        if e["optional"] and not optional:
            continue
        if kinds and e["kind"] not in kinds:
            continue
        bad = check(e, cache)
        if bad is None:
            log("have   %s" % e["file"])
            continue
        p = fetched_path(e, cache)
        if os.path.exists(p):
            os.remove(p)
        try:
            download(e["url"], p)
        except OSError as err:
            problems.append("%s: download of %s failed: %s" % (e["file"], e["url"], err))
            continue
        bad = check(e, cache)
        if bad:
            problems.append(bad)
            os.remove(p)
            continue
        log("fetched %s (%d bytes)" % (e["file"], e["size"]))
    return problems


def licenses(optional=False):
    """{license: [file names]} of the manifest, for the summary a fetch prints."""
    out = {}
    for e in manifest():
        if e["optional"] and not optional:
            continue
        out.setdefault(e["license"], []).append(e["file"])
    return out
