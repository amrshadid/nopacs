# SPDX-License-Identifier: Apache-2.0
"""Storing DICOM files through a tenant's STOW-RS service (PS3.18 10.5), a bounded request at a time."""

import http.client
import json
import logging
import os
import re
import secrets
import time
import urllib.parse
from collections.abc import Iterable, Iterator, Mapping
from dataclasses import dataclass, field
from datetime import datetime, timedelta, timezone
from email.utils import parsedate_to_datetime
from typing import Optional, Union

import grpc

from nopacs.errors import Error
from nopacs.export import HttpTarget

#: Most files in one request, unless the call says otherwise.
DEFAULT_MAX_PARTS = 500
#: Most bytes of files in one request, unless the call says otherwise (a file larger than this is sent alone).
DEFAULT_MAX_BYTES = 256 << 20
#: How many times one request waits for a server that asked it to (429 or 503) before it gives up.
DEFAULT_MAX_WAITS = 30
# The wait of a 429 or 503 that names none, and the longest wait believed, so
# a hostile answer cannot park a client for days.
_DEFAULT_WAIT = 5.0
_MAX_WAIT = 120.0
# The account of up to 500 instances is a few hundred KiB; a longer answer is not read further.
_MAX_ANSWER = 4 << 20
_BLOCK = 1 << 20
# The Date header counts whole seconds, so the server's clock read from it may be this much early or late.
_DATE_PRECISION = timedelta(seconds=2)
# Taken off this machine's clock when no answer said the server's, for a clock that runs fast.
_CLOCK_MARGIN = timedelta(seconds=60)
# The instance's Retrieve URL (PS3.18 10.5.3) is where the answer names its study.
_STUDY_URL = re.compile(r"/studies/([0-9.]{1,64})/series/")

_UID = re.compile(r"[0-9.]{1,64}")
#: The request headers that give the labels the files of one study are archived under, each percent-encoded UTF-8.
PATIENT_LABEL_HEADER = "Nopacs-Patient-Label"
STUDY_LABEL_HEADER = "Nopacs-Study-Label"
#: The response header of a server that took the labels, always "accepted". One that does not know them, or a proxy that drops them, leaves it out.
LABELS_HEADER = "Nopacs-Labels"
_LABELS_IGNORED = (
    "the server did not say that it took the labels (its answer has no Nopacs-Labels header): it is older than given labels, "
    "or a proxy dropped the headers. The files of this request may be archived under the naming rule's labels; no further request was sent"
)

_log = logging.getLogger("nopacs")


def _wait_reason(header: Optional[str]) -> str:
    """Why the server asked for a wait: its reason token (lowercase) when it sent one, else "busy" (429 or a 503 with none)."""
    if header is not None and header.strip():
        return header.strip().lower()[:64]
    return "busy"


#: A file to store: a path, or the bytes of a Part 10 file held in memory.
File = Union[str, "os.PathLike[str]", bytes, bytearray, memoryview]


#: The Failure Reason of an instance a rule of the receiver drops, which the server's Conformance Statement defines (PS3.18 I.2.2).
DROPPED_REASON = 0xD001


def failure_words(code: int) -> str:
    """Say a Failure Reason of a refused instance (PS3.18 Table I.2-2, PS3.4 Annex B) in words, with its number."""
    if code == 0x0110:
        words = "processing failure"
    elif code == 0x0111:
        words = "duplicate SOP instance: the archive holds this instance as another file, or under another study or series"
    elif code == 0x0112:
        words = "no such object instance"
    elif code == 0x0117:
        words = "invalid object instance"
    elif code == 0x0122:
        words = "SOP class not supported"
    elif code == 0x0124:
        words = "not authorized"
    elif code == 0xC122:
        words = "transfer syntax not supported"
    elif code == DROPPED_REASON:
        words = "dropped by a rule of the receiver: not stored, and sending it again changes nothing"
    elif code & 0xFF00 == 0xA700:
        words = "refused, out of resources: the archive cannot take it now, or it is larger than the receiver takes; send it again later"
    elif code & 0xFF00 == 0xA900:
        words = "the file is not of the study the request named"
    elif code & 0xF000 == 0xC000:
        words = "the server cannot understand it as a DICOM file"
    else:
        words = "refused"
    return f"{words} ({code:04X}H)"


def warning_words(code: int) -> str:
    """Say a Warning Reason of a stored instance (PS3.18 Table I.2-3) in words, with its number."""
    words = {
        0xB000: "stored with attributes coerced",
        0xB006: "stored with elements discarded",
        0xB007: "stored, though it does not match its SOP class",
    }.get(code, "stored with a warning")
    return f"{words} ({code:04X}H)"


@dataclass(frozen=True)
class StoredInstance:
    """An instance the server kept."""

    sop_class_uid: str
    sop_instance_uid: str
    #: A nonzero Warning Reason (PS3.18 Table I.2-3) when the server kept the instance but changed it; 0 for none.
    warning_reason: int = 0

    @property
    def warning(self) -> str:
        """The warning in words, or an empty string."""
        return warning_words(self.warning_reason) if self.warning_reason else ""


@dataclass(frozen=True)
class RefusedInstance:
    """An instance the server did not keep, with its Failure Reason."""

    sop_class_uid: str
    sop_instance_uid: str
    #: The Failure Reason (PS3.18 Table I.2-2), for example 0x0110 or 0xA700.
    reason: int

    @property
    def reason_text(self) -> str:
        """The reason in words, with its number."""
        return failure_words(self.reason)


@dataclass(frozen=True)
class DroppedInstance:
    """An instance a rule of the receiver drops: not stored, by the choice of the receiver's admin, so it is not a failure to send again."""

    sop_class_uid: str
    sop_instance_uid: str
    #: The Failure Reason the server gave, 0xD001.
    reason: int = DROPPED_REASON

    @property
    def reason_text(self) -> str:
        """The reason in words, with its number."""
        return failure_words(self.reason)


@dataclass
class StoreResult:
    """What the server said became of each file, from every request a call made."""

    stored: list = field(default_factory=list)
    refused: list = field(default_factory=list)
    #: How many requests the files went in.
    requests: int = 0
    #: Files sent that the server's account does not list, neither stored, refused nor dropped (an answer with no account lists none); check them before sending them again.
    unlisted: int = 0
    #: The tenant stored into; set by the store.
    tenant: str = ""
    #: The id (not the secret) of the key that stored, by which follow_store finds its receptions.
    key_id: str = ""
    #: A moment, on the server's clock, no later than the first file's arrival.
    since: Optional[datetime] = None
    #: The Study Instance UIDs of the stored instances, as the answer's Retrieve URLs name them; none from a receiver that de-identifies, which gives no URL.
    study_instance_uids: list = field(default_factory=list)
    #: The instances a rule of the receiver drops, as DroppedInstance: not stored, and not among ``refused``.
    dropped: list = field(default_factory=list)

    @property
    def stored_count(self) -> int:
        """How many instances the server kept."""
        return len(self.stored)

    @property
    def refused_count(self) -> int:
        """How many instances the server refused."""
        return len(self.refused)

    @property
    def dropped_count(self) -> int:
        """How many instances a rule of the receiver dropped."""
        return len(self.dropped)

    def to_dict(self) -> dict:
        """The result as plain data for ``json.dumps``, to follow later, from another process if need be.

        The names are those the TypeScript client's result is written with by
        ``JSON.stringify``, so either client can follow what the other saved.
        ``since`` is an ISO 8601 time in UTC, cut to milliseconds (never later
        than the moment held). It holds no secret: ``keyId`` is the key's id.
        """
        since = None
        if self.since is not None:
            since = self.since.astimezone(timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z")
        return {
            "stored": [
                {
                    "sopClassUid": s.sop_class_uid,
                    "sopInstanceUid": s.sop_instance_uid,
                    "warningReason": s.warning_reason,
                    "warning": s.warning,
                }
                for s in self.stored
            ],
            "refused": [
                {
                    "sopClassUid": r.sop_class_uid,
                    "sopInstanceUid": r.sop_instance_uid,
                    "reason": r.reason,
                    "reasonText": r.reason_text,
                }
                for r in self.refused
            ],
            "requests": self.requests,
            "unlisted": self.unlisted,
            "tenant": self.tenant,
            "keyId": self.key_id,
            "since": since,
            "studyInstanceUids": list(self.study_instance_uids),
            "dropped": [
                {
                    "sopClassUid": d.sop_class_uid,
                    "sopInstanceUid": d.sop_instance_uid,
                    "reason": d.reason,
                    "reasonText": d.reason_text,
                }
                for d in self.dropped
            ],
        }

    @classmethod
    def from_dict(cls, data: Mapping) -> "StoreResult":
        """Read back a result saved by ``to_dict``, or by the TypeScript client with ``JSON.stringify``.

        What a follow needs is ``tenant``, ``keyId``, ``since``,
        ``studyInstanceUids``, ``unlisted`` and each stored instance's
        ``sopInstanceUid``; anything else absent is left at its empty value.

        Raises:
            ValueError: the data is not of that shape.
        """
        try:
            since = data.get("since")
            if since is not None:
                since = datetime.fromisoformat(since.replace("Z", "+00:00"))
                if since.tzinfo is None:
                    since = since.replace(tzinfo=timezone.utc)
            return cls(
                stored=[
                    StoredInstance(s.get("sopClassUid", ""), s["sopInstanceUid"], s.get("warningReason", 0))
                    for s in data.get("stored") or []
                ],
                refused=[
                    RefusedInstance(r.get("sopClassUid", ""), r.get("sopInstanceUid", ""), r.get("reason", 0))
                    for r in data.get("refused") or []
                ],
                requests=data.get("requests", 0),
                unlisted=data.get("unlisted", 0),
                tenant=data.get("tenant") or "",
                key_id=data.get("keyId") or "",
                since=since,
                study_instance_uids=list(data.get("studyInstanceUids") or []),
                dropped=[
                    DroppedInstance(d.get("sopClassUid", ""), d.get("sopInstanceUid", ""), d.get("reason", DROPPED_REASON))
                    for d in data.get("dropped") or []
                ],
            )
        except (AttributeError, KeyError, TypeError, ValueError) as err:
            raise ValueError(f"not a saved store result: {type(err).__name__}: {err}") from None


def _size(item) -> int:
    if isinstance(item, (bytes, bytearray, memoryview)):
        return memoryview(item).nbytes
    try:
        return os.stat(item).st_size
    except OSError as err:
        raise Error(grpc.StatusCode.NOT_FOUND, f"a file to store cannot be read: {type(err).__name__}") from None


def _batches(files: Iterable, max_parts: int, max_bytes: int) -> Iterator[list]:
    """Group files, in order, into requests of at most ``max_parts`` files and ``max_bytes`` bytes (a larger file alone)."""
    batch: list = []
    total = 0
    for item in files:
        size = _size(item)
        if size == 0:
            raise Error(grpc.StatusCode.INVALID_ARGUMENT, "a file to store is empty")
        if batch and (len(batch) >= max_parts or total + size > max_bytes):
            yield batch
            batch, total = [], 0
        batch.append((item, size))
        total += size
    if batch:
        yield batch


def _parts(batch: list, boundary: str) -> tuple:
    """The body of one request: its exact length and a generator that streams it, one file at a time."""
    head = [f"--{boundary}\r\nContent-Type: application/dicom\r\n\r\n".encode("ascii") for _ in batch]
    tail = f"\r\n--{boundary}--\r\n".encode("ascii")
    length = sum(len(h) + size + 2 for h, (_, size) in zip(head, batch)) - 2 + len(tail)

    def body() -> Iterator[bytes]:
        for index, (h, (item, size)) in enumerate(zip(head, batch)):
            yield h if index == 0 else b"\r\n" + h
            sent = 0
            if isinstance(item, (bytes, bytearray, memoryview)):
                data = bytes(item)
                sent = len(data)
                yield data
            else:
                with open(item, "rb") as handle:
                    while True:
                        block = handle.read(_BLOCK)
                        if not block:
                            break
                        sent += len(block)
                        if sent > size:
                            break
                        yield block
            if sent != size:
                # The request promised its length; a file that changed cannot keep it.
                raise Error(grpc.StatusCode.ABORTED, "a file changed on this machine while it was sent")
        yield tail

    return length, body()


def _retry_after(value: Optional[str]) -> Optional[float]:
    """Read a Retry-After value (RFC 9110 10.2.3): seconds, or an HTTP date; None when it is neither."""
    if value is None:
        return None
    value = value.strip()
    if value.isdigit():
        return float(int(value))
    when = _http_date(value)
    if when is None:
        return None
    return max(0.0, (when - datetime.now(timezone.utc)).total_seconds())


def _http_date(value: Optional[str]) -> Optional[datetime]:
    """Read an HTTP date (RFC 9110 5.6.7); None when it is none."""
    if value is None:
        return None
    try:
        when = parsedate_to_datetime(value.strip())
    except (TypeError, ValueError):
        return None
    return when if when.tzinfo is not None else when.replace(tzinfo=timezone.utc)


_CODES = {
    400: grpc.StatusCode.INVALID_ARGUMENT,
    401: grpc.StatusCode.UNAUTHENTICATED,
    403: grpc.StatusCode.PERMISSION_DENIED,
    404: grpc.StatusCode.NOT_FOUND,
    409: grpc.StatusCode.ABORTED,
    413: grpc.StatusCode.RESOURCE_EXHAUSTED,
    415: grpc.StatusCode.INVALID_ARGUMENT,
    429: grpc.StatusCode.RESOURCE_EXHAUSTED,
    501: grpc.StatusCode.UNIMPLEMENTED,
    503: grpc.StatusCode.UNAVAILABLE,
}


#: The response header in which the server names why it answered 503.
REFUSAL_REASON_HEADER = "Nopacs-Refusal-Reason"
_FULL_REASONS = {
    "storage_nearly_full": "the archive's storage is below its free-space reserve; free space or raise the reserve, then retry",
    "incoming_nearly_full": "the archive's incoming area is below its free-space reserve; free space or raise the reserve, then retry",
}


class StorageFullError(Error):
    """The archive refused the files because a disk is below its free-space reserve.

    The refusal does not clear by itself, so the call stopped instead of waiting.
    The code is RESOURCE_EXHAUSTED; ``refusal_reason`` is ``"storage_nearly_full"``
    or ``"incoming_nearly_full"``. Free space or raise the reserve, then call again.
    """

    def __init__(self, refusal_reason: str, request_id: str = ""):
        super().__init__(grpc.StatusCode.RESOURCE_EXHAUSTED, _FULL_REASONS[refusal_reason], request_id)
        self.refusal_reason = refusal_reason


def _full_reason(header: Optional[str], body: bytes) -> Optional[str]:
    """The nearly-full reason of a 503, from the server's header, or from its words when an older server sent none."""
    if header is not None and header.strip():
        token = header.strip().lower()
        return token if token in _FULL_REASONS else None
    words = body.decode("utf-8", "replace").lower()
    if "below its free-space reserve" in words:
        return "incoming_nearly_full" if "incoming area" in words else "storage_nearly_full"
    return None


def _refusal(status: int, request_id: str, body: bytes) -> Error:
    """The client's error for a request the server refused whole, in the server's own words."""
    code = _CODES.get(status, grpc.StatusCode.UNKNOWN if status < 500 else grpc.StatusCode.UNAVAILABLE)
    try:
        answer = json.loads(body)
        if isinstance(answer, dict) and "code" in answer:
            return Error.from_http_response(status, request_id, body)
    except ValueError:
        pass
    message = " ".join(body.decode("utf-8", "replace").split())[:200]
    return Error(code, f"the server refused the request (HTTP {status})" + (f": {message}" if message else ""), request_id)


def _text(item: dict, tag: str) -> str:
    values = (item.get(tag) or {}).get("Value") or []
    return str(values[0]) if values else ""


def _number(item: dict, tag: str) -> int:
    values = (item.get(tag) or {}).get("Value") or []
    return int(values[0]) if values and isinstance(values[0], (int, float)) else 0


def _account(body: bytes) -> Optional[tuple]:
    """Read the server's application/dicom+json account: (stored, refused, studies, dropped), or None when the body is not one."""
    try:
        answer = json.loads(body)
    except ValueError:
        return None
    if not isinstance(answer, dict) or not ({"00081199", "00081198"} & answer.keys()):
        return None
    stored, refused, studies, dropped = [], [], [], []
    for item in (answer.get("00081199") or {}).get("Value") or []:
        stored.append(StoredInstance(_text(item, "00081150"), _text(item, "00081155"), _number(item, "00081196")))
        study = _STUDY_URL.search(_text(item, "00081190"))
        if study:
            studies.append(study.group(1))
    for item in (answer.get("00081198") or {}).get("Value") or []:
        reason = _number(item, "00081197")
        kind, into = (DroppedInstance, dropped) if reason == DROPPED_REASON else (RefusedInstance, refused)
        into.append(kind(_text(item, "00081150"), _text(item, "00081155"), reason))
    return stored, refused, studies, dropped


def _post(target: HttpTarget, path: str, boundary: str, batch: list, given: Mapping) -> tuple:
    """Send one request and answer (status, response, body); the body is at most 4 MiB."""
    length, body = _parts(batch, boundary)
    headers = {
        "Authorization": "Bearer " + str(target.key),
        "Content-Type": f'multipart/related; type="application/dicom"; boundary={boundary}',
        "Content-Length": str(length),
        "Accept": "application/dicom+json",
        "Accept-Encoding": "identity",
        "Connection": "close",
        **given,
    }
    if target.tls:
        conn: http.client.HTTPConnection = http.client.HTTPSConnection(
            target.host, target.port, timeout=target.timeout, context=target.ssl_context()
        )
    else:
        conn = http.client.HTTPConnection(target.host, target.port, timeout=target.timeout)
    try:
        try:
            conn.request("POST", path, body=body, headers=headers)
        except Error:
            raise
        except OSError:
            # A server may answer, and close, before it has read the body (a refused key, a body too large).
            pass
        try:
            response = conn.getresponse()
            data = response.read(_MAX_ANSWER + 1)[:_MAX_ANSWER]
        except (OSError, http.client.HTTPException) as err:
            raise Error(grpc.StatusCode.UNAVAILABLE, f"the files could not be stored: {type(err).__name__}") from None
        return response.status, response, data
    finally:
        conn.close()


def _into(study_instance_uid: Optional[str], patient_label: Optional[str], study_label: Optional[str]) -> tuple:
    """The path after ``/studies`` and the headers of a store into one study under given labels."""
    if study_instance_uid is not None and not _UID.fullmatch(study_instance_uid):
        raise ValueError("study_instance_uid is a UID: 1 to 64 of digits and dots")
    if patient_label is None and study_label is None:
        return "" if study_instance_uid is None else "/" + study_instance_uid, {}
    if patient_label is None:
        raise ValueError("study_label is given with patient_label: a study's label is one of its patient's")
    if study_instance_uid is None:
        raise ValueError("labels are given to the files of one study: name it with study_instance_uid")
    if patient_label == "" or study_label == "":
        raise ValueError("a label is not empty; leave it out for the receiver's naming rule to make it")
    given = {PATIENT_LABEL_HEADER: urllib.parse.quote(patient_label, safe="")}
    if study_label is not None:
        given[STUDY_LABEL_HEADER] = urllib.parse.quote(study_label, safe="")
    return "/" + study_instance_uid, given


def store(
    target: HttpTarget,
    tenant: str,
    files: Iterable,
    *,
    max_parts: int = DEFAULT_MAX_PARTS,
    max_bytes: int = DEFAULT_MAX_BYTES,
    max_waits: int = DEFAULT_MAX_WAITS,
    sleep=time.sleep,
    on_wait=None,
    study_instance_uid: Optional[str] = None,
    patient_label: Optional[str] = None,
    study_label: Optional[str] = None,
) -> StoreResult:
    """Store DICOM Part 10 files through ``POST /tenants/<tenant>/dicom-web/studies``; see ``Client.store``."""
    into, given = _into(study_instance_uid, patient_label, study_label)
    if max_parts < 1 or max_bytes < 1 or max_waits < 0:
        raise ValueError("max_parts and max_bytes are at least 1, max_waits at least 0")
    if target.key is None:
        raise Error(grpc.StatusCode.UNAUTHENTICATED, "this client was made without a key: only health() can be called")
    path = "/tenants/" + urllib.parse.quote(tenant, safe="") + "/dicom-web/studies" + into
    key_id = re.match(r"nopacs_([^_]+)_", str(target.key))
    result = StoreResult(tenant=tenant, key_id=key_id.group(1) if key_id else "")
    warned = False
    began = datetime.now(timezone.utc)
    # How far the server's clock is ahead of this one, from the first answer that carried a Date.
    ahead: Optional[timedelta] = None
    for batch in _batches(files, max_parts, max_bytes):
        waits = 0
        while True:
            boundary = "nopacs-" + secrets.token_hex(16)
            try:
                status, response, data = _post(target, path, boundary, batch, given)
            except OSError as err:
                raise Error(grpc.StatusCode.UNAVAILABLE, f"the files could not be stored: {type(err).__name__}") from None
            request_id = response.getheader("Nopacs-Request-Id") or ""
            if ahead is None:
                date = _http_date(response.getheader("Date"))
                ahead = None if date is None else date - datetime.now(timezone.utc)
            result.since = began + (-_CLOCK_MARGIN if ahead is None else ahead - _DATE_PRECISION)
            if status == 503:
                # A disk below its reserve stays so until someone frees space: waiting only hides the reason.
                full = _full_reason(response.getheader(REFUSAL_REASON_HEADER), data)
                if full is not None:
                    raise StorageFullError(full, request_id)
            if status in (429, 503):
                waits += 1
                if waits > max_waits:
                    raise Error(
                        _CODES[status], f"the server was still busy (HTTP {status}) after {max_waits} waits", request_id
                    )
                wait = _retry_after(response.getheader("Retry-After"))
                seconds = min(_DEFAULT_WAIT if wait is None else wait, _MAX_WAIT)
                reason = _wait_reason(response.getheader(REFUSAL_REASON_HEADER))
                if on_wait is not None:
                    on_wait(reason, seconds)
                elif not warned:
                    # One line for the whole call, so a long wait is not silent and a long upload is not flooded.
                    warned = True
                    _log.warning("the server asked the store to wait (%s); waiting %gs and sending again", reason, seconds)
                sleep(seconds)
                continue
            break
        if given and 200 <= status < 300 and (response.getheader(LABELS_HEADER) or "").strip().lower() != "accepted":
            raise Error(grpc.StatusCode.FAILED_PRECONDITION, _LABELS_IGNORED, request_id)
        result.requests += 1
        account = _account(data)
        if account is None or not (account[0] or account[1] or account[3]):
            if 200 <= status < 300:
                # Stored, and the server said no more: there is no per-instance account to read.
                if account is None and data.strip():
                    raise Error(grpc.StatusCode.DATA_LOSS, "the server's answer is not DICOM JSON", request_id)
                result.unlisted += len(batch)
                continue
            raise _refusal(status, request_id, data)
        result.stored.extend(account[0])
        result.study_instance_uids = list(dict.fromkeys(result.study_instance_uids + account[2]))
        result.refused.extend(account[1])
        result.dropped.extend(account[3])
        result.unlisted += max(0, len(batch) - len(account[0]) - len(account[1]) - len(account[3]))
    return result
