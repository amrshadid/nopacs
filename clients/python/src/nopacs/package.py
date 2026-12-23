# SPDX-License-Identifier: Apache-2.0
"""Fetching a download package by its link alone: ranged, resumed, extracted and checked."""

import hashlib
import http.client
import pathlib
import posixpath
import shutil
import ssl
import tarfile
import urllib.error
import urllib.parse
import urllib.request
from typing import Callable, Optional

import grpc

from .errors import Error

# How much one request asks for. A smaller piece loses less to a break; a
# larger one costs fewer requests.
PIECE = 4 << 20

# How many times a piece is asked again after the connection broke, before the
# error is the caller's.
ATTEMPTS = 5

#: The most bytes a package's archive may have unless the caller says more: a
#: link is input, and a server that announces more must not fill the disk.
MAX_BYTES = 64 << 30

#: The file in the package's folder that lists every file with its SHA-256.
MANIFEST_NAME = "manifest-sha256.txt"

# What ties a partial archive to the link that made it, so a cut run of one
# package is never continued with the bytes of another.
_LINK_MARK = "package.tar.link"


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    """Refuses every redirect: a link is the credential and must not be followed to another place (an https to http one included)."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def _context(root_certificates: Optional[bytes]) -> Optional[ssl.SSLContext]:
    """The TLS context that trusts the given PEM authorities instead of the system's; None for the default."""
    if root_certificates is None:
        return None
    return ssl.create_default_context(cadata=root_certificates.decode("ascii", "replace"))


def _opener(context: Optional[ssl.SSLContext]) -> urllib.request.OpenerDirector:
    handlers = [_NoRedirect()]
    if context is not None:
        handlers.append(urllib.request.HTTPSHandler(context=context))
    return urllib.request.build_opener(*handlers)


class _Broken(Exception):
    """A failure that asking again may cure: the connection broke, the piece was short, or the server answered 5xx."""


def _answered(err: urllib.error.HTTPError) -> Error:
    """The client's error for a refusal the server answered, with the code the server named; a 5xx is a break instead."""
    if err.code >= 500:
        raise _Broken(f"the server answered {err.code}")
    if 300 <= err.code < 400:
        return Error(grpc.StatusCode.UNKNOWN, f"the server answered a redirect ({err.code}), which is not followed")
    try:
        body = err.read(1 << 16)
    except OSError:
        body = b""
    return Error.from_http_response(err.code, err.headers.get("Nopacs-Request-Id", "") if err.headers else "", body)


def _send(opener, request, context) -> tuple:
    """Sends one request and answers (status, headers, body); a 4xx raises the client's Error, a break raises _Broken."""
    try:
        with opener.open(request, timeout=60) as answer:
            return answer.status, answer.headers, answer.read()
    except urllib.error.HTTPError as err:
        raise _answered(err) from None
    except (OSError, http.client.HTTPException) as err:
        raise _Broken(str(err)) from err


def _size_of(opener, url: str, context, max_bytes: int) -> int:
    """The archive's length, by HEAD: what the ranges are cut from."""
    try:
        status, headers, _ = _send(opener, urllib.request.Request(url, method="HEAD"), context)
    except _Broken as err:
        raise Error(grpc.StatusCode.UNAVAILABLE, f"the package could not be fetched: {err}") from err
    if status != 200 or headers.get("Accept-Ranges") != "bytes":
        raise Error(grpc.StatusCode.UNIMPLEMENTED, "the server does not serve ranges")
    try:
        total = int(headers["Content-Length"])
    except (KeyError, TypeError, ValueError):
        raise Error(grpc.StatusCode.DATA_LOSS, "the server did not say how long the package is") from None
    if total < 0 or total > max_bytes:
        raise Error(grpc.StatusCode.RESOURCE_EXHAUSTED, f"the package is {total} bytes, more than the {max_bytes} allowed")
    return total


def fetch_archive(
    url: str,
    path: pathlib.Path,
    piece: int = PIECE,
    broken: Optional[Callable[[int], None]] = None,
    root_certificates: Optional[bytes] = None,
    max_bytes: int = MAX_BYTES,
) -> int:
    """Fetch the archive into ``path`` in ranges, resuming what a file already holds.

    A file left by an earlier, cut run is continued from its end (the caller
    vouches that it came from the same link: ``fetch_package`` does); a file
    that is longer than the archive is started again. A broken connection asks
    the piece again, up to ATTEMPTS times. ``broken`` is called with the offset
    at each retry so a caller can report it. ``root_certificates`` (PEM bytes)
    replaces the system's authorities for an ``https`` link. No redirect is
    followed. Each answer's ``Content-Range`` must be the range asked, and an
    archive longer than ``max_bytes`` is refused before a byte is fetched.
    Returns the archive's length.

    Raises:
        nopacs.Error: ``UNAVAILABLE`` when the connection broke more often than
            a piece is asked again, ``UNIMPLEMENTED`` for a server without
            ranges, ``RESOURCE_EXHAUSTED`` past ``max_bytes``, ``DATA_LOSS`` for
            an answer that is not the range asked, and the server's own code
            for a refusal that names one (a revoked or ended link answers its first
            request with no body, so it is ``UNKNOWN`` with the HTTP status in the
            message, and is not asked again).
    """
    context = _context(root_certificates)
    opener = _opener(context)
    total = _size_of(opener, url, context, max_bytes)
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
                    status, headers, body = _send(opener, request, context)
                    if status != 206:
                        raise Error(grpc.StatusCode.UNKNOWN, f"a range was answered {status}")
                    if headers.get("Content-Range") != f"bytes {have}-{end}/{total}":
                        raise Error(grpc.StatusCode.DATA_LOSS, "a range answer is not the range asked")
                    if len(body) != end - have + 1:
                        raise _Broken("the piece is short")
                    break
                except _Broken as err:
                    if attempt == ATTEMPTS - 1:
                        raise Error(grpc.StatusCode.UNAVAILABLE, f"the package could not be fetched: {err}") from err
                    if broken is not None:
                        broken(have)
            out.write(body)
            have += len(body)
    return total


def extract(archive: pathlib.Path, into: pathlib.Path) -> pathlib.Path:
    """Extract the tar into ``into`` and return the folder it made.

    A member whose path leaves ``into``, or that is not a plain file or
    folder (a link, a device), and an archive with more than one top folder,
    are refused before any file is written: an archive is input, however it
    was made.
    """
    into.mkdir(parents=True, exist_ok=True)
    root = into.resolve()
    with tarfile.open(archive) as tar:
        members = tar.getmembers()
        tops = set()
        names = {}
        for member in members:
            name = posixpath.normpath(member.name.rstrip("/")) if member.name.rstrip("/") else ""
            target = (root / name).resolve()
            if (
                not (member.isfile() or member.isdir())
                or "\0" in member.name
                or "\\" in member.name
                or not name
                or name.startswith("/")
                or name == ".."
                or name.startswith("../")
                or root not in target.parents
            ):
                raise ValueError(f"refusing archive member {member.name!r}")
            tops.add(name.split("/")[0])
            names[member.name] = name
        if len(tops) != 1:
            raise ValueError("the archive holds more than the package's one folder")
        for member in members:
            target = root / names[member.name]
            if member.isdir():
                target.mkdir(parents=True, exist_ok=True)
                continue
            target.parent.mkdir(parents=True, exist_ok=True)
            source = tar.extractfile(member)
            with open(target, "wb") as out:
                while chunk := source.read(1 << 20):
                    out.write(chunk)
    return root / tops.pop()


def verify(folder: pathlib.Path) -> int:
    """Check every file the manifest names against its SHA-256 and return how many.

    The manifest is ``manifest-sha256.txt`` in the folder: a line of the hash,
    two spaces and a path, as ``sha256sum -c`` reads it. A file the manifest
    does not name, a missing file or a different hash raises.
    """
    manifest = folder / MANIFEST_NAME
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
    found = {p.relative_to(folder).as_posix() for p in folder.rglob("*") if p.is_file()} - {MANIFEST_NAME}
    if found != listed:
        raise ValueError(f"the manifest and the files differ: {sorted(found ^ listed)[:5]}")
    return len(listed)


def fetch_package(
    link: str,
    dest,
    *,
    root_certificates: Optional[bytes] = None,
    max_bytes: int = MAX_BYTES,
    piece: int = PIECE,
) -> int:
    """Fetch a package by its link alone, extract it into ``dest`` and check it.

    The link is one a platform got from ``downloads.CreatePackage`` (its part's
    ``url`` joined to the server's address). It is the credential: nothing
    here holds a key. The archive is fetched in ranges and kept as
    ``package.tar`` in ``dest`` after a broken connection, with a note of the
    link it came from, so a call made again with the same link resumes it; a
    different link starts again. When the extraction or the check fails the
    archive is deleted, so the next call fetches afresh instead of failing
    the same way. The files are extracted into ``dest/files`` (emptied first)
    and each is checked against the SHA-256 in the package's manifest
    (``manifest-sha256.txt``, as ``sha256sum -c`` reads it); a member that
    leaves the folder, a link, a second top folder, a file the manifest does
    not list and a file that does not match are refused. Only the plain layout
    is read. ``root_certificates`` (PEM bytes) is for a server with a private
    certificate: it replaces the system's authorities for an ``https`` link.
    ``max_bytes`` (64 GiB by default) bounds the archive; ``piece`` is how many
    bytes one request asks for (4 MiB by default).

    Returns:
        the number of files checked.

    Raises:
        ValueError: the link is not an ``http`` or ``https`` URL.
        nopacs.Error: the same codes as TypeScript's ``fetchPackage``:
            ``DATA_LOSS`` when the archive or its manifest is not as
            described, ``UNAVAILABLE`` when the connection broke more often
            than a piece is asked again, ``UNIMPLEMENTED`` for a server
            without ranges, ``RESOURCE_EXHAUSTED`` past ``max_bytes``, and the
            server's own code for a refusal (a revoked or ended link is
            ``UNKNOWN`` with the HTTP status when the refusal has no body, as a revoked
            link's has, and is not asked again). No redirect is followed.
    """
    if urllib.parse.urlsplit(link).scheme not in ("http", "https"):
        raise ValueError("the link is a URL")
    dest = pathlib.Path(dest)
    dest.mkdir(parents=True, exist_ok=True)
    archive = dest / "package.tar"
    mark = dest / _LINK_MARK
    digest = hashlib.sha256(link.encode("utf-8")).hexdigest()
    if archive.exists() and (not mark.exists() or mark.read_text() != digest):
        archive.unlink()
    mark.write_text(digest)
    fetch_archive(link, archive, piece=piece, root_certificates=root_certificates, max_bytes=max_bytes)
    files = dest / "files"
    try:
        shutil.rmtree(files, ignore_errors=True)
        count = verify(extract(archive, files))
    except (ValueError, tarfile.TarError, EOFError, UnicodeError, FileNotFoundError, NotADirectoryError, IsADirectoryError) as err:
        archive.unlink(missing_ok=True)
        mark.unlink(missing_ok=True)
        raise Error(grpc.StatusCode.DATA_LOSS, f"the package is not whole: {err}") from err
    except BaseException:
        archive.unlink(missing_ok=True)
        mark.unlink(missing_ok=True)
        raise
    archive.unlink()
    mark.unlink(missing_ok=True)
    return count
