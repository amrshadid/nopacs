# SPDX-License-Identifier: Apache-2.0
"""Following a tenant's event feed: one generator that resumes by itself and says when events were lost."""

import time
from collections.abc import Callable, Iterator, Mapping, Sequence
from dataclasses import dataclass, field
from typing import Any, Dict, Optional

import grpc

from nopacs.errors import Error
from nopacs.reasons import Reason
from nopacs.v1 import monitor_pb2, scope_pb2

# The two answers that say the cursor cannot be followed on: it is older than
# the feed keeps (events were lost), or it belongs to another history of the
# feed (after a restore or a rebuild of the catalog), where it means nothing.
_LOST = (Reason.CURSOR_EXPIRED, Reason.EVENT_HISTORY_CHANGED)

# The answers that end a stream without ending the feed: the server stopped or
# the connection dropped, and a deadline of the call ran out (the server sets
# none on a stream, so that one is the caller's own, or a proxy's).
_RESUMABLE = (grpc.StatusCode.UNAVAILABLE, grpc.StatusCode.DEADLINE_EXCEEDED)


class EventsLostError(Error):
    """The feed cannot be followed on from the position held: events may have been lost.

    The server answered CURSOR_EXPIRED (the cursor is older than the events it
    keeps) or EVENT_HISTORY_CHANGED (the feed began a new history, as after a
    restore). Read the catalog again, then follow from the position a status
    gives (``monitor.GetStatus``, taken before the catalog is read).

    It is a ``nopacs.Error``: ``reason`` is ``Reason.CURSOR_EXPIRED`` or
    ``Reason.EVENT_HISTORY_CHANGED``, and ``code`` and ``message`` are the
    server's.
    """

    def __init__(self, cause: Error):
        super().__init__(
            cause.code, cause.message, cause.request_id, cause.reason, cause.metadata, cause.retry_delay
        )
        self.__cause__ = cause


@dataclass(frozen=True)
class FollowedEvent:
    """One event of the feed, with the position to resume from once it is handled.

    Store ``cursor`` (one tenant) or ``cursors`` (several) in the same
    transaction as what the event changed: a restart that resumes from it is
    delivered the next event, and no event twice.

    Attributes:
        event: the ``nopacs.v1.monitor_pb2.Event``.
        cursor: for one tenant, the cursor to resume from; empty for several.
        cursors: for several tenants, every tenant's cursor to resume from, by
            tenant name; empty for one.
    """

    event: Any
    cursor: str = ""
    cursors: Mapping[str, str] = field(default_factory=dict)


def follow_events(
    client: Any,
    tenant: Optional[str] = None,
    *,
    tenants: Optional[Sequence[str]] = None,
    types: Sequence[int] = (),
    cursor: str = "",
    cursors: Optional[Mapping[str, str]] = None,
    stream_timeout: Optional[float] = None,
    max_streams: Optional[int] = None,
    backoff: float = 1.0,
    max_backoff: float = 30.0,
    sleep: Callable[[float], None] = time.sleep,
) -> Iterator[FollowedEvent]:
    """Yield the events of a tenant's feed as they are committed, following on by itself.

    This is ``Client.follow_events``. It opens ``monitor.Watch`` and, when the
    stream ends without the feed ending, opens it again from the last cursor it
    saw, an event's or a keep-alive's (a keep-alive's is the position past the
    events ``types`` left out, so they are not read again). A stream ends as
    UNAVAILABLE when the server stops or the connection drops, and as
    DEADLINE_EXCEEDED when a deadline of the call runs out; both are resumed,
    after a wait that doubles from ``backoff`` to ``max_backoff`` seconds while
    streams end without carrying an event. Any other failure is raised.

    Args:
        tenant: the tenant to follow (reader role on it), or None with
            ``tenants``.
        tenants: tenant names to follow instead of one: the installation's feed
            of every tenant is watched (operator role on the installation) and
            only these tenants' events are yielded.
        types: only events of these ``monitor_pb2.EventType`` values; empty
            for every type.
        cursor: with one tenant, where to start: the ``cursor`` of an event
            yielded earlier, or a status's ``event_cursor``. Empty starts from
            now.
        cursors: with ``tenants``, where to start in each, by tenant name, as
            ``FollowedEvent.cursors`` gave them. A tenant not listed starts
            from its first event kept when any are given, else from now.
        stream_timeout: seconds each stream may stay open before it is ended
            by a deadline and followed on; None for no deadline (the feed's
            normal state).
        max_streams: return once this many streams have ended, however they
            ended; None to follow for ever. A way to drain a feed up to a time.
        backoff: seconds waited before opening a stream again when the last one
            ended without an event; doubled each time.
        max_backoff: the longest such wait.
        sleep: how the waits are made; a test passes its own.

    Yields:
        a FollowedEvent for each event.

    Raises:
        EventsLostError: the server answered CURSOR_EXPIRED or
            EVENT_HISTORY_CHANGED. Read the catalog again and start a new
            feed from a fresh status.
        nopacs.Error: any other failure, such as PERMISSION_DENIED.
        ValueError: both or neither of ``tenant`` and ``tenants`` are given, or
            a cursor option does not match the one that was.
    """
    if (tenant is None) == (tenants is None):
        raise ValueError("give a tenant, or tenants, and not both")
    if tenants is not None and not tenants:
        raise ValueError("tenants is empty")
    if tenants is not None and cursor:
        raise ValueError("cursor is for one tenant; cursors is for tenants")
    if tenant is not None and cursors:
        raise ValueError("cursors is for tenants; cursor is for one tenant")
    wanted = frozenset(tenants) if tenants is not None else None
    scope = scope_pb2.Scope(tenant=tenant) if tenant is not None else scope_pb2.Scope(installation=scope_pb2.Installation())
    held: Dict[str, str] = dict(cursors or {})
    # Whether the map was given by the caller, or learned from a keep-alive: a
    # stream resumes the tenants it names, and new ones from their first event.
    resume = bool(held)
    ended = failures = 0
    while max_streams is None or ended < max_streams:
        request = monitor_pb2.WatchRequest(scope=scope, types=list(types))
        if tenant is not None:
            request.cursor = cursor
        else:
            request.tenant_cursors.update(held)
            request.resume = resume
        opened, carried = time.monotonic(), False
        try:
            for message in client.monitor.Watch(request, timeout=stream_timeout):
                if message.WhichOneof("kind") == "keep_alive":
                    alive = message.keep_alive
                    if tenant is not None:
                        # The position past the events the filter left out.
                        cursor = alive.cursor or cursor
                    else:
                        if alive.full:
                            held = dict(alive.tenant_cursors)
                        else:
                            held.update(alive.tenant_cursors)
                        resume = True
                    continue
                event = message.event
                carried = True
                if tenant is not None:
                    cursor = event.cursor
                    yield FollowedEvent(event, cursor=cursor)
                else:
                    held[event.tenant] = event.cursor
                    if event.tenant in wanted:
                        yield FollowedEvent(event, cursors=dict(held))
        except Error as err:
            if err.reason in _LOST:
                raise EventsLostError(err) from None
            if err.code not in _RESUMABLE:
                raise
        ended += 1
        if max_streams is not None and ended >= max_streams:
            return
        # A stream that carried an event, or lived as long as the longest wait,
        # was a healthy one: the next failure starts the waits again.
        if carried or time.monotonic() - opened >= max_backoff:
            failures = 0
            continue
        sleep(min(max_backoff, backoff * 2**failures))
        failures += 1
