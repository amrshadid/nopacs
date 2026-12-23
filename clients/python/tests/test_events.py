# SPDX-License-Identifier: Apache-2.0
"""follow_events: the cursor it resumes from, the waits between streams, and the two ways a feed is lost.

The feed is a fake that plays a script of streams, so each rule is read from
the requests the helper made: what it asked for after a stream ended, after a
keep-alive, after an error. The real feed, a real deadline and a real history
change are in the follow-the-studies test.
"""

import types

import grpc
import pytest

import nopacs
from nopacs import Reason
from nopacs.v1 import monitor_pb2

SETTLED = monitor_pb2.EVENT_TYPE_STUDY_SETTLED


def event(cursor, tenant="", payload=None):
    return types.SimpleNamespace(
        WhichOneof=lambda _: "event",
        event=types.SimpleNamespace(cursor=cursor, tenant=tenant, **(payload or {})),
    )


def alive(cursor="", cursors=None, full=False):
    return types.SimpleNamespace(
        WhichOneof=lambda _: "keep_alive",
        keep_alive=types.SimpleNamespace(cursor=cursor, tenant_cursors=cursors or {}, full=full),
    )


class Feed:
    """A client whose Watch plays one scripted stream for each call; an Exception in a script is raised there."""

    def __init__(self, *streams):
        self.streams = list(streams)
        self.requests = []
        self.monitor = self

    def Watch(self, request, timeout=None):
        copy = monitor_pb2.WatchRequest.FromString(request.SerializeToString())
        self.requests.append((copy, timeout))
        for item in self.streams.pop(0):
            if isinstance(item, Exception):
                raise item
            yield item

    def follow(self, *args, **kwargs):
        kwargs.setdefault("sleep", self.waits.append)
        return nopacs.follow_events(self, *args, **kwargs)

    waits: list


def feed(*streams):
    f = Feed(*streams)
    f.waits = []
    return f


def err(code, reason=""):
    return nopacs.Error(code, "no", reason=reason)


def test_each_event_comes_with_the_cursor_to_resume_from():
    f = feed([alive("k0"), event("c1"), event("c2")])
    got = list(f.follow("lab", types=[SETTLED], cursor="c0", max_streams=1))
    assert [(g.event.cursor, g.cursor) for g in got] == [("c1", "c1"), ("c2", "c2")]
    request = f.requests[0][0]
    assert request.scope.tenant == "lab" and request.cursor == "c0" and list(request.types) == [SETTLED]


def test_a_stream_that_ends_is_opened_again_from_the_last_cursor_of_an_event_or_a_keep_alive():
    f = feed(
        [alive("k0"), event("c1"), alive("k1")],
        [alive("k1"), event("c2")],
        [],
    )
    got = list(f.follow("lab", max_streams=3))
    assert [g.cursor for g in got] == ["c1", "c2"]
    # The second stream starts from the keep-alive after the event; the third from the last event.
    assert [r.cursor for r, _ in f.requests] == ["", "k1", "c2"]


@pytest.mark.parametrize("code", [grpc.StatusCode.UNAVAILABLE, grpc.StatusCode.DEADLINE_EXCEEDED])
def test_unavailable_and_a_deadline_are_resumed_alike(code):
    f = feed([event("c1"), err(code)], [event("c2")])
    got = list(f.follow("lab", max_streams=2))
    assert [g.cursor for g in got] == ["c1", "c2"]
    assert [r.cursor for r, _ in f.requests] == ["", "c1"]


def test_the_wait_between_streams_doubles_to_its_cap_and_starts_again_after_an_event():
    unavailable = err(grpc.StatusCode.UNAVAILABLE)
    f = feed([unavailable], [unavailable], [unavailable], [unavailable], [event("c1")], [unavailable], [])
    list(f.follow("lab", backoff=1.0, max_backoff=3.0, max_streams=7))
    # 1, 2, 3 (capped), 3; the stream with an event waits nothing; the next failure starts at 1.
    assert f.waits == [1.0, 2.0, 3.0, 3.0, 1.0]


def test_the_stream_timeout_is_each_streams_deadline():
    f = feed([], [])
    list(f.follow("lab", stream_timeout=7, max_streams=2))
    assert [t for _, t in f.requests] == [7, 7]


@pytest.mark.parametrize("reason", [Reason.CURSOR_EXPIRED, Reason.EVENT_HISTORY_CHANGED])
def test_a_lost_feed_raises_one_error_that_carries_the_reason(reason):
    f = feed([event("c1")], [err(grpc.StatusCode.OUT_OF_RANGE, reason)])
    seen = []
    with pytest.raises(nopacs.EventsLostError) as caught:
        for g in f.follow("lab", cursor="old"):
            seen.append(g.cursor)
    assert seen == ["c1"]
    assert caught.value.reason == reason and isinstance(caught.value, nopacs.Error)
    assert caught.value.code == grpc.StatusCode.OUT_OF_RANGE


def test_any_other_failure_is_raised_as_it_is():
    f = feed([err(grpc.StatusCode.PERMISSION_DENIED, "")])
    with pytest.raises(nopacs.Error) as caught:
        list(f.follow("lab"))
    assert caught.value.code == grpc.StatusCode.PERMISSION_DENIED
    assert not isinstance(caught.value, nopacs.EventsLostError)


def test_several_tenants_are_followed_through_the_installation_with_a_cursor_for_each():
    f = feed(
        [alive(cursors={"a": "a0", "b": "b0"}, full=True), event("a1", "a"), event("b1", "b"), event("z1", "z"), alive(cursors={"a": "a1"})],
        [event("a2", "a")],
    )
    got = list(f.follow(tenants=["a", "b"], max_streams=2))
    # The tenant not asked for is read past, never yielded.
    assert [(g.event.tenant, g.cursors["a"], g.cursors.get("b")) for g in got] == [
        ("a", "a1", "b0"),
        ("b", "a1", "b1"),
        ("a", "a2", "b1"),
    ]
    first, second = f.requests[0][0], f.requests[1][0]
    assert first.scope.HasField("installation") and not first.resume and dict(first.tenant_cursors) == {}
    # The second stream resumes: every tenant from where it stood, new ones from their first event.
    assert second.resume and dict(second.tenant_cursors) == {"a": "a1", "b": "b1", "z": "z1"}


def test_a_given_cursor_map_starts_the_stream_as_a_resume():
    f = feed([])
    list(f.follow(tenants=["a"], cursors={"a": "a7"}, max_streams=1))
    request = f.requests[0][0]
    assert request.resume and dict(request.tenant_cursors) == {"a": "a7"}


def test_the_options_that_do_not_fit_are_refused():
    f = feed()
    for kwargs in (
        {},
        {"tenant": "a", "tenants": ["b"]},
        {"tenants": []},
        {"tenants": ["a"], "cursor": "c"},
        {"tenant": "a", "cursors": {"a": "c"}},
    ):
        with pytest.raises(ValueError):
            list(f.follow(**kwargs))
