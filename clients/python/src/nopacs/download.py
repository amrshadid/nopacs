# SPDX-License-Identifier: Apache-2.0
"""Downloading a series, a study or a patient: every file checked against its announced checksum as it arrives, and a download resumed where it stopped."""

import hashlib
import os
import pathlib
import re
import urllib.parse
from dataclasses import dataclass
from typing import Optional

import grpc

from nopacs.errors import Error

# An instance id is at most 64 bytes of these characters (data.proto), which is
# also what makes it safe as a file name; "." and ".." are the two such names
# that are not.
_INSTANCE_ID = re.compile(r"[A-Za-z0-9._-]{1,64}")

#: The file, beside the instances, that lists them in the format `sha256sum -c` reads.
MANIFEST_NAME = "manifest-sha256.txt"


@dataclass(frozen=True)
class DownloadedFile:
    """One instance written and checked."""

    instance_id: str
    path: pathlib.Path
    length: int
    sha256: str
    revision: int


@dataclass(frozen=True)
class Download:
    """What a call wrote and checked: ``files`` holds every instance of what was asked for."""

    #: The SHA-256 of the manifest the server read the series from, lowercase hex
    #: (of the last series when more than one was asked for).
    manifest_sha256: str
    files: list
    #: How many of ``files`` were already on disk, whole and checked, and were not fetched again.
    resumed: int = 0


def _bad(message: str) -> Error:
    return Error(grpc.StatusCode.DATA_LOSS, message)


def _folder(label: str) -> str:
    """A label as one safe directory name: characters outside ``A-Za-z0-9._-`` are percent-encoded, and a leading dot too."""
    name = urllib.parse.quote(label, safe="._-")
    return "%2E" + name[1:] if name.startswith(".") else name


def _sha256_of(path: pathlib.Path) -> str:
    digest = hashlib.sha256()
    with open(path, "rb") as handle:
        for block in iter(lambda: handle.read(1 << 20), b""):
            digest.update(block)
    return digest.hexdigest()


def download_series(
    client,
    tenant: str,
    patient_label: str,
    study_label: str,
    series_label: str,
    directory: "os.PathLike[str] | str",
    *,
    timeout: Optional[float] = None,
) -> Download:
    """Write the instances of one series into ``directory``, each checked as it arrives.

    The files come from ``DataService.ReadFiles``, which announces each with
    its length and SHA-256 before its bytes. Each is written beside its final
    name (``<instance id>.dcm.part``) while its bytes are hashed, and renamed
    only when its length and SHA-256 are the announced ones; one that differs
    is deleted and the call raises ``nopacs.Error`` with ``DATA_LOSS``, as does a
    stream that ends inside an instance or short of the series' instance
    count. Nothing is left under a name that looks whole unless it was
    checked; a file already checked stays when a later one fails, and with no
    ``manifest-sha256.txt`` beside it the series is known to be incomplete. After every file is in, ``manifest-sha256.txt`` lists them in the
    format ``sha256sum -c`` (or ``shasum -a 256 -c``) reads, which checks them
    again with a tool that is not this client.

    A series is downloaded whole each time: a call that failed is made again.
    ``download`` takes a study or a patient and resumes.

    Args:
        client: a nopacs.Client holding a key with the reader role on the tenant.
        timeout: seconds the stream may last; None for no limit.

    Raises:
        nopacs.Error: the server refused the call (the code says why), or the
            data was not whole (``DATA_LOSS``).
    """
    return _run(client, tenant, patient_label, study_label, series_label, pathlib.Path(directory), True, False, timeout)


def download(
    client,
    tenant: str,
    patient_label: str,
    directory: "os.PathLike[str] | str",
    *,
    study_label: str = "",
    series_label: str = "",
    resume: bool = True,
    timeout: Optional[float] = None,
) -> Download:
    """Write a patient's, a study's or a series' instances under ``directory``, each checked, resuming where an earlier call stopped.

    The deepest label given is what is downloaded (a series needs its study).
    Each series goes into ``<directory>/<study label>/<series label>/``, with
    the labels' unsafe characters percent-encoded, and gets its own
    ``manifest-sha256.txt`` once all its instances are in, as
    ``download_series`` writes it. Every file is checked as it arrives, exactly
    as in ``download_series``.

    With ``resume`` (the default) the call first reads what the server would
    send (the announcements alone, no bytes), checks the files already under
    ``directory`` against them by length and SHA-256, and asks the stream to
    continue after the last instance of the unbroken run of files that
    are whole, which is how a download that was cut stops: a call that
    failed, a process that was killed, is made again with the same arguments.
    A file under its name that is not the announced one is fetched again. With
    ``resume=False`` every instance is fetched.

    Returns:
        a Download whose ``files`` lists every instance asked for, those
        already on disk (counted in ``resumed``) and those fetched.

    Raises:
        nopacs.Error: refused by the server, not found, or the data was not
            whole (``DATA_LOSS``).
    """
    if series_label and not study_label:
        raise ValueError("a series needs its study_label")
    return _run(client, tenant, patient_label, study_label, series_label, pathlib.Path(directory), False, resume, timeout)


def _run(client, tenant, patient_label, study_label, series_label, root, flat, resume, timeout) -> Download:
    from nopacs.v1 import data_pb2

    root.mkdir(parents=True, exist_ok=True)
    request = data_pb2.ReadFilesRequest(
        tenant=tenant, patient_label=patient_label, study_label=study_label, series_label=series_label
    )
    kwargs = {} if timeout is None else {"timeout": timeout}

    def series_dir(study: str, series: str) -> pathlib.Path:
        return root if flat else root / _folder(study) / _folder(series)

    # Series in the order seen: key (study, series) -> [directory, expected count, manifest sha].
    series_info: dict = {}
    # Instances whole on disk before this call, and those this call fetched.
    kept: list = []  # (study, series, DownloadedFile)
    fetched: list = []
    start_after = None

    if resume:
        listing = data_pb2.ReadFilesRequest()
        listing.CopyFrom(request)
        listing.announce_only = True
        items: list = []
        key = None
        for message in client.data.ReadFiles(listing, **kwargs):
            which = message.WhichOneof("part")
            if which == "series":
                m = message.series
                key = (m.study_label, m.series_label)
                series_info[key] = [series_dir(*key), m.instance_count, m.manifest_sha256]
            elif which == "file" and key is not None:
                items.append((key, message.file))
        whole = 0
        for key, ann in items:
            path = series_dir(*key) / (ann.instance_id + ".dcm")
            if not _INSTANCE_ID.fullmatch(ann.instance_id) or ann.instance_id in (".", ".."):
                break
            try:
                if path.stat().st_size != ann.length or _sha256_of(path) != ann.sha256:
                    break
            except OSError:
                break
            kept.append((key[0], key[1], DownloadedFile(ann.instance_id, path, ann.length, ann.sha256, ann.revision)))
            whole += 1
        if whole:
            (study, series), last = items[whole - 1]
            start_after = data_pb2.ReadPosition(study_label=study, series_label=series, instance_id=last.instance_id)
        if items and whole == len(items):
            # Everything announced is already whole: nothing to fetch.
            return _finish(root, series_info, kept, fetched, flat)
    if start_after is not None:
        request.start_after.CopyFrom(start_after)

    current = None  # (announcement, file handle, hash, bytes written, part path, key)
    key = None

    def finish() -> None:
        nonlocal current
        if current is None:
            return
        ann, handle, digest, size, part, k = current
        current = None
        handle.close()
        if size != ann.length:
            part.unlink(missing_ok=True)
            raise _bad(f"an instance ended after {size} of its {ann.length} bytes")
        if digest.hexdigest() != ann.sha256:
            part.unlink(missing_ok=True)
            raise _bad("an instance's bytes do not match the SHA-256 the server announced for it")
        final = part.with_name(part.name[: -len(".part")])
        os.replace(part, final)
        fetched.append((k[0], k[1], DownloadedFile(ann.instance_id, final, ann.length, ann.sha256, ann.revision)))

    try:
        for message in client.data.ReadFiles(request, **kwargs):
            part_kind = message.WhichOneof("part")
            if part_kind == "series":
                finish()
                m = message.series
                key = (m.study_label, m.series_label)
                directory = series_dir(*key)
                directory.mkdir(parents=True, exist_ok=True)
                series_info[key] = [directory, m.instance_count, m.manifest_sha256]
            elif part_kind == "file":
                finish()
                ann = message.file
                if key is None:
                    raise _bad("an instance was announced before its series' marker")
                if not _INSTANCE_ID.fullmatch(ann.instance_id) or ann.instance_id in (".", ".."):
                    raise _bad("the server announced an instance id that is not a safe file name")
                if not re.fullmatch(r"[0-9a-f]{64}", ann.sha256) or ann.length < 0:
                    raise _bad("the server announced an instance without a valid length and SHA-256")
                part = series_info[key][0] / (ann.instance_id + ".dcm.part")
                current = (ann, open(part, "wb"), hashlib.sha256(), 0, part, key)
            else:
                if current is None:
                    raise _bad("bytes arrived before any instance was announced")
                ann, handle, digest, size, part, k = current
                if message.chunk.offset != size:
                    raise _bad("a chunk does not follow the bytes before it")
                data = message.chunk.data
                if size + len(data) > ann.length:
                    raise _bad("an instance sent more bytes than it announced")
                handle.write(data)
                digest.update(data)
                current = (ann, handle, digest, size + len(data), part, k)
        finish()
    except BaseException:
        if current is not None:
            current[1].close()
            current[4].unlink(missing_ok=True)
        raise
    return _finish(root, series_info, kept, fetched, flat)


def _finish(root, series_info, kept, fetched, flat) -> Download:
    """Check each series is whole, write its manifest, and answer."""
    if flat and not series_info:
        raise _bad("the series' marker never arrived")
    by_series: dict = {}
    for study, series, f in kept + fetched:
        by_series.setdefault((study, series), {})[f.instance_id] = f
    for key, (directory, expected, _) in series_info.items():
        files = by_series.get(key, {})
        if len(files) != expected:
            raise _bad(f"the series has {expected} instances and {len(files)} arrived")
        lines = "".join(f"{f.sha256}  {f.path.name}\n" for f in sorted(files.values(), key=lambda f: f.instance_id))
        directory.mkdir(parents=True, exist_ok=True)
        tmp = directory / (MANIFEST_NAME + ".part")
        tmp.write_text(lines, encoding="utf-8")
        os.replace(tmp, directory / MANIFEST_NAME)
    last = list(series_info.values())[-1][2] if series_info else ""
    files = [f for _, _, f in kept] + [f for _, _, f in fetched]
    return Download(last, files, len(kept))
