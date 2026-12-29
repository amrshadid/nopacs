# SPDX-License-Identifier: Apache-2.0
"""Following the receptions of the files a store sent, until each has ended."""

import math
import time
from collections.abc import Sequence
from dataclasses import dataclass
from typing import Any, Optional

import grpc

from nopacs.errors import Error
from nopacs.store import StoreResult
from nopacs.v1 import quarantine_pb2, reception_pb2

#: How long follow_store follows when the call does not say, in seconds.
DEFAULT_FOLLOW_TIMEOUT = 15 * 60.0

# The wait before the first reading again, doubled up to the longest: a
# reception ends only after its receiver's quiet period, which is usually many
# seconds, so reading often early and seldom later costs the server little.
_FIRST_WAIT = 0.5
_LONGEST_WAIT = 5.0
# The most receptions one page holds, and the pages read of one list: a key
# that stored into thousands of studies is followed, a list without end is not.
_PAGE_SIZE = 1000
_MAX_PAGES = 20
_ENDED = (
    reception_pb2.RECEPTION_STEP_DONE,
    reception_pb2.RECEPTION_STEP_QUARANTINED,
    reception_pb2.RECEPTION_STEP_FAILED,
)
# The answers after which the server may well answer the next reading.
_PASSING = (grpc.StatusCode.UNAVAILABLE, grpc.StatusCode.DEADLINE_EXCEEDED)


@dataclass(frozen=True)
class FollowedQuarantineReason:
    """How many of a reception's files are held in quarantine for one reason.

    Attributes:
        reason: why they are held, a ``quarantine_pb2.QuarantineReason``.
        files: how many of the files still held give this reason.
    """

    reason: int
    files: int


@dataclass(frozen=True)
class FollowedReception:
    """What became of one reception of the files a store sent.

    Attributes:
        id: the reception's id.
        receiver: the receiver it arrived at.
        study_instance_uid: its Study Instance UID as received; empty for a
            masked key.
        step: where it is, a ``reception_pb2.ReceptionStep``: DONE (archived),
            QUARANTINED or FAILED once it has ended.
        received: the files that arrived in it.
        archived: the files written to the archive.
        duplicate: the files ignored because the archive already held them.
        quarantined: the files held in quarantine, not archived.
        reason: why, in one line: the server's words for a failed reception;
            else, for one that ended with files held, a summary of
            ``quarantine_reasons``, such as
            ``2 files held: DIFFERENT_FILE 1, PROFILE_REFUSED 1``; else empty.
        quarantine_reasons: why its files are held, a
            ``FollowedQuarantineReason`` for each reason, once it has ended;
            empty when none is held. Branch on this, not on ``reason``.
    """

    id: str
    receiver: str
    study_instance_uid: str
    step: int
    received: int
    archived: int
    duplicate: int
    quarantined: int
    reason: str
    quarantine_reasons: tuple = ()


class FollowTimeoutError(Error):
    """The time limit passed before every reception ended.

    The code is DEADLINE_EXCEEDED and the message names the receptions still
    open. ``receptions`` is every reception as last read, those still in
    progress among them (empty when none was found). The files stay stored and
    the server goes on handling them, so call ``follow_store`` again with the
    same result to keep following.
    """

    def __init__(self, message: str, receptions: list):
        super().__init__(grpc.StatusCode.DEADLINE_EXCEEDED, message)
        self.receptions = receptions


def _reason_name(value: int) -> str:
    # A reason a newer server adds is written as its number.
    known = quarantine_pb2.QuarantineReason.DESCRIPTOR.values_by_number.get(value)
    return known.name.removeprefix("QUARANTINE_REASON_") if known else str(value)


def _held_summary(reasons: tuple) -> str:
    total = sum(q.files for q in reasons)
    if not total:
        return ""
    each = ", ".join(f"{_reason_name(q.reason)} {q.files}" for q in reasons)
    return f"{total} {'file' if total == 1 else 'files'} held: {each}"


def _followed(r: reception_pb2.Reception, held: tuple) -> FollowedReception:
    c = r.counts
    return FollowedReception(
        r.id, r.receiver, r.study_instance_uid, r.step,
        c.files_received, c.files_archived, c.files_duplicate, c.files_quarantined,
        r.failure or _held_summary(held), held,
    )


def follow_store(
    client: Any,
    result: StoreResult,
    *,
    timeout: Optional[float] = DEFAULT_FOLLOW_TIMEOUT,
    receiver: str = "",
    study_instance_uids: Optional[Sequence[str]] = None,
    sleep=time.sleep,
) -> list:
    """Follow the receptions of a store's files until each has ended; see ``Client.follow_store``."""
    if timeout is not None and not timeout >= 0:
        raise ValueError("timeout is None (no limit) or 0 or more")
    if not result.stored and not result.unlisted:
        return []
    if not result.tenant or not result.key_id or result.since is None:
        raise ValueError("the result is not one store() answered: it names no tenant, key or start time")
    wanted = set(result.study_instance_uids if study_instance_uids is None else study_instance_uids)
    deadline = math.inf if timeout is None else time.monotonic() + timeout
    known: dict = {}
    # Why an ended reception holds files, read once: an ended reception takes no more.
    held: dict = {}
    # Instances, not files sent: a reception counts an identical file sent twice once.
    instances = len({s.sop_instance_uid for s in result.stored})

    def takes(r) -> bool:
        # Studies are matched here, not by the server's filter, which needs a role that may search by identifier.
        return not wanted or r.study_instance_uid == "" or r.study_instance_uid in wanted

    def listed(**filters) -> list:
        request = reception_pb2.ListReceptionsRequest(
            tenant=result.tenant, receiver=receiver, key_id=result.key_id, page_size=_PAGE_SIZE, **filters
        )
        out = []
        for _ in range(_MAX_PAGES):
            answer = client.receptions.ListReceptions(request)
            out.extend(answer.receptions)
            if not answer.next_page_token:
                break
            request.page_token = answer.next_page_token
        return out

    def read() -> list:
        # A reception still open from before the store (the same study sent
        # again within the quiet period) is only in the list of those in progress.
        found = {r.id: r for r in listed(start_time=result.since) + listed(in_progress=True) if takes(r)}
        for id in known:
            if id not in found:
                # It started before the store and has ended since: neither list holds it.
                request = reception_pb2.GetReceptionRequest(tenant=result.tenant, id=id)
                found[id] = client.receptions.GetReception(request).reception
        ordered = sorted(found.values(), key=lambda r: (r.start_time.seconds, r.start_time.nanos))
        for r in ordered:
            if r.id not in held and r.step in _ENDED and r.counts.files_quarantined:
                # Only GetReception names the reasons, and a key that may only store may call it.
                request = reception_pb2.GetReceptionRequest(tenant=result.tenant, id=r.id)
                reasons = client.receptions.GetReception(request).quarantine_reasons
                held[r.id] = tuple(FollowedQuarantineReason(q.reason, q.files) for q in reasons)
        return [_followed(r, held.get(r.id, ())) for r in ordered]

    receptions: list = []
    failure: Optional[Error] = None
    wait = _FIRST_WAIT
    while True:
        try:
            receptions = read()
            failure = None
            known.update((r.id, r) for r in receptions)
            # The server writes a reception a moment after it answers the
            # store, so one that is not there yet must not pass for one that
            # is not coming.
            studies = {r.study_instance_uid for r in receptions}
            complete = (
                bool(receptions)
                and ("" in studies or wanted <= studies)
                and sum(r.received for r in receptions) >= instances
            )
            if complete and all(r.step in _ENDED for r in receptions):
                return receptions
        except Error as err:
            if err.code not in _PASSING:
                raise
            failure = err
        left = deadline - time.monotonic()
        if left <= 0:
            break
        sleep(min(wait, left))
        wait = min(wait * 2, _LONGEST_WAIT)
    open_ids = [r.id for r in receptions if r.step not in _ENDED]
    what = "receptions still in progress: " + ", ".join(open_ids) if open_ids else "not every file sent has a reception yet"
    if failure is not None:
        what += f"; the last reading failed: {failure.message}"
    raise FollowTimeoutError("the time limit passed with " + what, receptions)
