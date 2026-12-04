# SPDX-License-Identifier: Apache-2.0
"""The health helper: what it asks, what it never sends, and how it fails."""

from concurrent import futures

import grpc
import pytest

import nopacs
from conftest import free_port
from nopacs.client import _health_request, _health_status


def test_the_health_messages_are_the_standard_wire_form():
    """HealthCheckRequest and HealthCheckResponse are encoded as grpc/health/v1/health.proto says."""
    assert _health_request("") == b""
    assert _health_request("a.B") == b"\x0a\x03a.B"
    # A name of 200 bytes needs a two-byte length.
    assert _health_request("x" * 200) == b"\x0a\xc8\x01" + b"x" * 200
    assert _health_status(b"") == 0
    assert _health_status(b"\x08\x01") == 1
    assert _health_status(b"\x08\x02") == 2
    with pytest.raises(ValueError):
        _health_status(b"\x0a\x01x")
    with pytest.raises(ValueError):
        _health_status(b"\x08")


def test_a_running_server_is_serving(client):
    """The whole server is serving, and a service the health service does not know is NOT_FOUND."""
    assert client.health() is True
    with pytest.raises(nopacs.Error) as caught:
        client.health("nopacs.v1.NoSuchService")
    assert caught.value.code == grpc.StatusCode.NOT_FOUND


def test_health_needs_no_key(server):
    """A key the server does not know changes nothing: the service is public."""
    bad = "nopacs_" + "1" * 12 + "_" + "2" * 40
    with nopacs.Client(f"127.0.0.1:{server.port}", bad, tls=False) as c:
        assert c.health() is True


class _Health:
    """A server of the health service alone, that records each call's metadata."""

    def __init__(self, status: bytes):
        self.status = status
        self.seen: list = []
        handler = grpc.unary_unary_rpc_method_handler(
            self._check, request_deserializer=lambda b: b, response_serializer=lambda b: b
        )
        generic = grpc.method_handlers_generic_handler("grpc.health.v1.Health", {"Check": handler})
        self.server = grpc.server(futures.ThreadPoolExecutor(max_workers=2), handlers=(generic,))
        self.port = self.server.add_insecure_port("127.0.0.1:0")
        self.server.start()

    def _check(self, request, context):
        self.seen.append(dict(context.invocation_metadata()))
        return self.status

    def stop(self):
        self.server.stop(0)


@pytest.mark.parametrize("status, serving", [(b"\x08\x01", True), (b"\x08\x02", False), (b"", False)])
def test_health_sends_no_key_and_tells_serving_from_not(status, serving):
    """The call carries no authorization header, whatever key the client holds, and only SERVING is True."""
    fake = _Health(status)
    try:
        key = "nopacs_" + "1" * 12 + "_" + "2" * 40
        with nopacs.Client(f"127.0.0.1:{fake.port}", key, tls=False) as c:
            assert c.health() is serving
        assert len(fake.seen) == 1
        assert "authorization" not in fake.seen[0]
    finally:
        fake.stop()


def test_an_unreachable_server_raises_the_clients_error():
    """No connection is nopacs.Error with UNAVAILABLE, not a bare grpc error or False."""
    key = "nopacs_" + "1" * 12 + "_" + "2" * 40
    with nopacs.Client(f"127.0.0.1:{free_port()}", key, tls=False, timeout=5) as c:
        with pytest.raises(nopacs.Error) as caught:
            c.health()
    assert caught.value.code == grpc.StatusCode.UNAVAILABLE


def test_a_client_made_without_a_key_asks_health_and_nothing_else(server):
    """health() works with no key; every other call raises nopacs.Error before it is sent."""
    from nopacs.v1 import access_pb2, monitor_pb2

    with nopacs.Client(f"127.0.0.1:{server.port}", tls=False) as c:
        assert c.health() is True
        with pytest.raises(nopacs.Error) as caught:
            c.access.WhoAmI(access_pb2.WhoAmIRequest())
        assert caught.value.code == grpc.StatusCode.UNAUTHENTICATED
        assert "without a key" in caught.value.message
        with pytest.raises(nopacs.Error) as streamed:
            next(iter(c.monitor.Watch(monitor_pb2.WatchRequest())))
        assert streamed.value.code == grpc.StatusCode.UNAUTHENTICATED


def test_a_client_without_a_key_sends_nothing_for_another_call():
    """The refused call never reaches the server: the recording server sees none."""
    from nopacs.v1 import access_pb2

    fake = _Health(b"\x08\x01")
    try:
        with nopacs.Client(f"127.0.0.1:{fake.port}", tls=False) as c:
            assert c.health() is True
            with pytest.raises(nopacs.Error):
                c.access.WhoAmI(access_pb2.WhoAmIRequest())
        assert len(fake.seen) == 1 and "authorization" not in fake.seen[0]
    finally:
        fake.stop()


def test_an_empty_key_is_still_refused():
    """The empty string is a mistake, not the absence of a key."""
    with pytest.raises(ValueError):
        nopacs.Client("127.0.0.1:1", "", tls=False)
