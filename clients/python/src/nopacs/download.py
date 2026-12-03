"""Downloading one series: every file checked against its announced checksum as it arrives."""

import hashlib
import os
import pathlib
import re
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
    """A series written and checked."""

    #: The SHA-256 of the manifest the server read the series from, lowercase hex.
    manifest_sha256: str
    files: list


def _bad(message: str) -> Error:
    return Error(grpc.StatusCode.DATA_LOSS, message)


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
    Whole studies and patients, resuming, and a BagIt bag are the
    ``nopacs dataset download`` command's.

    Args:
        client: a nopacs.Client holding a key with the reader role on the tenant.
        timeout: seconds the stream may last; None for no limit.

    Raises:
        nopacs.Error: the server refused the call (the code says why), or the
            data was not whole (``DATA_LOSS``).
    """
    from nopacs.v1 import data_pb2

    root = pathlib.Path(directory)
    root.mkdir(parents=True, exist_ok=True)
    request = data_pb2.ReadFilesRequest(
        tenant=tenant, patient_label=patient_label, study_label=study_label, series_label=series_label
    )
    kwargs = {} if timeout is None else {"timeout": timeout}
    done: list = []
    manifest = ""
    expected = -1
    current = None  # (announcement, file handle, hash, bytes written, part path)

    def finish() -> None:
        nonlocal current
        if current is None:
            return
        ann, handle, digest, size, part = current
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
        done.append(DownloadedFile(ann.instance_id, final, ann.length, ann.sha256, ann.revision))

    try:
        for message in client.data.ReadFiles(request, **kwargs):
            part_kind = message.WhichOneof("part")
            if part_kind == "series":
                finish()
                manifest, expected = message.series.manifest_sha256, message.series.instance_count
            elif part_kind == "file":
                finish()
                ann = message.file
                if expected < 0:
                    raise _bad("an instance was announced before its series' marker")
                if not _INSTANCE_ID.fullmatch(ann.instance_id) or ann.instance_id in (".", ".."):
                    raise _bad("the server announced an instance id that is not a safe file name")
                if not re.fullmatch(r"[0-9a-f]{64}", ann.sha256) or ann.length < 0:
                    raise _bad("the server announced an instance without a valid length and SHA-256")
                part = root / (ann.instance_id + ".dcm.part")
                current = (ann, open(part, "wb"), hashlib.sha256(), 0, part)
            else:
                if current is None:
                    raise _bad("bytes arrived before any instance was announced")
                ann, handle, digest, size, part = current
                if message.chunk.offset != size:
                    raise _bad("a chunk does not follow the bytes before it")
                data = message.chunk.data
                if size + len(data) > ann.length:
                    raise _bad("an instance sent more bytes than it announced")
                handle.write(data)
                digest.update(data)
                current = (ann, handle, digest, size + len(data), part)
        finish()
    except BaseException:
        if current is not None:
            current[1].close()
            current[4].unlink(missing_ok=True)
        raise
    if expected < 0:
        raise _bad("the series' marker never arrived")
    if len(done) != expected:
        raise _bad(f"the series has {expected} instances and {len(done)} arrived")
    lines = "".join(f"{f.sha256}  {f.path.name}\n" for f in sorted(done, key=lambda f: f.instance_id))
    tmp = root / (MANIFEST_NAME + ".part")
    tmp.write_text(lines, encoding="utf-8")
    os.replace(tmp, root / MANIFEST_NAME)
    return Download(manifest, done)
