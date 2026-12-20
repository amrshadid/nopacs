# SPDX-License-Identifier: Apache-2.0
"""A platform hands its user one link; the user's tool fetches a study with it.

Two halves that never meet but through a URL:

* ``make_package`` runs on the platform's server, with the platform's own key,
  after the platform checked what its user may see. It asks nopacs for a
  package (a frozen set of instances as one tar) and returns the link to hand
  on. The key stays on the server: nobody downstream needs it.
* ``fetch_package`` runs on the user's side with the link alone. It fetches
  the archive in ranges and resumes after a break, extracts it, and checks
  every file against the SHA-256 in the archive's manifest.

    NOPACS_ADDRESS=127.0.0.1:8443 NOPACS_KEY=nopacs_... NOPACS_INSECURE=1 \\
        python download_package.py make lab1 pat-0017/stu-0001 > link.txt
    python download_package.py fetch "$(cat link.txt)" ./out

``make`` prints the link once; it is a credential until the package ends, so
keep it out of logs. The key needs the reader role on the tenant. Without TLS
only an address on this machine is accepted (NOPACS_INSECURE=1 says the server
has none). Only the plain layout is read here: its ``manifest-sha256.txt`` is
what ``sha256sum -c`` reads.
"""

import hashlib
import os
import pathlib
import posixpath
import sys
import tarfile
import urllib.error
import urllib.parse
import urllib.request
from datetime import timedelta
from typing import Callable, Optional

import nopacs
from nopacs.v1 import download_pb2

# How much one request asks for. A smaller piece loses less to a break; a
# larger one costs fewer requests.
PIECE = 4 << 20

# How many times a piece is asked again after the connection broke, before the
# error is the caller's.
ATTEMPTS = 5


def make_package(
    client: nopacs.Client,
    base: str,
    tenant: str,
    references: list,
    lifetime: timedelta = timedelta(days=1),
    description: str = "",
) -> list:
    """Make a package of the referenced instances and return one link for each part.

    ``base`` is the server's address as the user reaches it (``https://host``);
    the archive answers a path, and the platform decides what is put before it.
    A reference is ``patient``, ``patient/study``, ``patient/study/series`` or
    ``patient/study/series/instance``, by the labels the archive shows. The set
    is frozen now: the same link always serves the same files. The links are
    shown only by this call; the archive keeps a hash of the token.
    """
    made = client.downloads.CreatePackage(download_pb2.CreatePackageRequest(
        tenant=tenant,
        references=references,
        format=download_pb2.PACKAGE_FORMAT_TAR,
        layout=download_pb2.PACKAGE_LAYOUT_PLAIN,
        lifetime=lifetime,
        description=description,
    ))
    return [base.rstrip("/") + part.url for part in made.parts]


def _size_of(url: str) -> int:
    """The archive's length, by HEAD: what the ranges are cut from."""
    request = urllib.request.Request(url, method="HEAD")
    with urllib.request.urlopen(request, timeout=60) as answer:
        if answer.headers.get("Accept-Ranges") != "bytes":
            raise RuntimeError("the server does not serve ranges")
        return int(answer.headers["Content-Length"])


def fetch_archive(
    url: str,
    path: pathlib.Path,
    piece: int = PIECE,
    broken: Optional[Callable[[int], None]] = None,
) -> int:
    """Fetch the archive into ``path`` in ranges, resuming what a file already holds.

    A file left by an earlier, cut run is continued from its end (the bytes of
    a package never change, so a resumed range joins the same archive); a file
    that is longer than the archive is started again. A broken connection asks
    the piece again, up to ATTEMPTS times. ``broken`` is called with the offset
    at each retry so a caller can report it. Returns the archive's length.
    """
    total = _size_of(url)
    have = path.stat().st_size if path.exists() else 0
    if have > total:
        have = 0
    with open(path, "r+b" if have else "wb") as out:
        out.seek(have)
        while have < total:
            end = min(have + piece, total) - 1
            request = urllib.request.Request(url, headers={"Range": f"bytes={have}-{end}"})
            for attempt in range(ATTEMPTS):
                try:
                    with urllib.request.urlopen(request, timeout=60) as answer:
                        if answer.status != 206:
                            raise RuntimeError(f"a range was answered {answer.status}")
                        body = answer.read()
                    if len(body) != end - have + 1:
                        raise ConnectionError("the piece is short")
                    break
                except (ConnectionError, TimeoutError, urllib.error.URLError) as err:
                    # A 4xx is an answer, not a break: a revoked or ended link
                    # (410) is not asked again.
                    if isinstance(err, urllib.error.HTTPError) and err.code < 500:
                        raise
                    if attempt == ATTEMPTS - 1:
                        raise
                    if broken is not None:
                        broken(have)
            out.write(body)
            have += len(body)
    return total


def extract(archive: pathlib.Path, into: pathlib.Path) -> pathlib.Path:
    """Extract the tar into ``into`` and return the folder it made.

    A member whose path leaves ``into``, or that is not a plain file or
    folder, stops the extraction: an archive is input, however it was made.
    """
    into.mkdir(parents=True, exist_ok=True)
    root = into.resolve()
    with tarfile.open(archive) as tar:
        names = set()
        for member in tar.getmembers():
            target = (root / member.name).resolve()
            if not (member.isfile() or member.isdir()) or root not in target.parents:
                raise ValueError(f"refusing archive member {member.name!r}")
            names.add(member.name.split("/")[0])
        for member in tar.getmembers():
            if member.isdir():
                (root / member.name).mkdir(parents=True, exist_ok=True)
                continue
            (root / member.name).parent.mkdir(parents=True, exist_ok=True)
            source = tar.extractfile(member)
            with open(root / member.name, "wb") as out:
                while chunk := source.read(1 << 20):
                    out.write(chunk)
    if len(names) != 1:
        raise ValueError("the archive holds more than the package's one folder")
    return root / names.pop()


def verify(folder: pathlib.Path) -> int:
    """Check every file the manifest names against its SHA-256 and return how many.

    The manifest is ``manifest-sha256.txt`` in the folder: a line of the hash,
    two spaces and a path, as ``sha256sum -c`` reads it. A file the manifest
    does not name, a missing file or a different hash raises.
    """
    manifest = folder / "manifest-sha256.txt"
    listed = set()
    for line in manifest.read_text(encoding="utf-8").splitlines():
        want, _, name = line.partition("  ")
        if len(want) != 64 or not name or posixpath.normpath(name) != name or name.startswith(("/", "..")):
            raise ValueError(f"cannot read the manifest line {line!r}")
        h = hashlib.sha256()
        with open(folder / name, "rb") as f:
            while chunk := f.read(1 << 20):
                h.update(chunk)
        if h.hexdigest() != want:
            raise ValueError(f"{name} does not match its SHA-256")
        listed.add(name)
    found = {p.relative_to(folder).as_posix() for p in folder.rglob("*") if p.is_file()} - {"manifest-sha256.txt"}
    if found != listed:
        raise ValueError(f"the manifest and the files differ: {sorted(found ^ listed)[:5]}")
    return len(listed)


def fetch_package(url: str, into: pathlib.Path) -> int:
    """Fetch a package by its link alone, extract it into ``into`` and check it.

    Returns the number of files checked. Nothing here holds a key: the token in
    the link is the credential. The archive is kept as ``package.tar`` beside
    the extraction until the check passes, so a cut run resumes.
    """
    into.mkdir(parents=True, exist_ok=True)
    archive = into / "package.tar"
    fetch_archive(url, archive)
    folder = extract(archive, into / "files")
    count = verify(folder)
    archive.unlink()
    return count


def main(argv: list) -> int:
    """Run the example: ``make TENANT REF...`` or ``fetch LINK DIR``."""
    if len(argv) >= 4 and argv[1] == "make":
        address, key = os.environ["NOPACS_ADDRESS"], os.environ["NOPACS_KEY"]
        tls = not os.environ.get("NOPACS_INSECURE")
        with nopacs.Client(address, key, tls=tls) as client:
            for link in make_package(client, ("https://" if tls else "http://") + address, argv[2], argv[3:]):
                print(link)
        return 0
    if len(argv) == 4 and argv[1] == "fetch":
        parsed = urllib.parse.urlsplit(argv[2])
        if parsed.scheme not in ("http", "https"):
            print("the link is a URL", file=sys.stderr)
            return 2
        print(fetch_package(argv[2], pathlib.Path(argv[3])), "files checked")
        return 0
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv))
