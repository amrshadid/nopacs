# SPDX-License-Identifier: Apache-2.0
"""The opt-in retry: which calls are sent again, after which answers, and how often.

A fake server answers the tenant service's methods with a failure a set number
of times, so each rule is read from the number of calls it received: a read is
repeated, a Create without a key is not, an error with a delay waits that long,
and a stream is never repeated by it. The set of methods the contract allows is
read from the generated descriptors, not from a list of names.
"""

import importlib
import pkgutil
from concurrent import futures

import grpc
import pytest

import nopacs
from nopacs import retry as retry_module
from nopacs.v1 import monitor_pb2, scope_pb2, tenant_pb2


def _varint(n: int) -> bytes:
    out = bytearray()
    while n >= 0x80:
        out.append(n & 0x7F | 0x80)
        n >>= 7
    out.append(n)
    return bytes(out)


def _field(number: int, data: bytes) -> bytes:
    return _varint(number << 3 | 2) + _varint(len(data)) + data


def retry_info(nanos: int, seconds: int = 0) -> bytes:
    """A google.rpc.Status holding one RetryInfo detail, as the trailer carries it."""
    duration = (b"\x08" + _varint(seconds) if seconds else b"") + (b"\x10" + _varint(nanos) if nanos else b"")
    detail = _field(1, b"type.googleapis.com/google.rpc.RetryInfo") + _field(2, _field(1, duration))
    return _field(3, detail)


class Fake:
    """A server of the tenant and monitor services that fails each call ``failures`` times first."""

    def __init__(self, failures: int, code=grpc.StatusCode.UNAVAILABLE, delay_nanos: int = 0):
        self.failures, self.code, self.delay_nanos = failures, code, delay_nanos
        self.calls = {}

        def unary(name):
            def handler(request, context):
                self.calls[name] = self.calls.get(name, 0) + 1
                if self.calls[name] <= self.failures:
                    if self.delay_nanos:
                        context.set_trailing_metadata((("grpc-status-details-bin", retry_info(self.delay_nanos)),))
                    context.abort(self.code, "the server is away")
                return b""

            return grpc.unary_unary_rpc_method_handler(handler)

        def watch(request, context):
            self.calls["Watch"] = self.calls.get("Watch", 0) + 1
            context.abort(grpc.StatusCode.UNAVAILABLE, "the stream ended")
            yield b""

        tenant = grpc.method_handlers_generic_handler(
            "nopacs.v1.TenantService", {n: unary(n) for n in ("ListTenants", "CreateTenant", "DeleteTenant")}
        )
        monitor = grpc.method_handlers_generic_handler(
            "nopacs.v1.MonitorService", {"Watch": grpc.unary_stream_rpc_method_handler(watch)}
        )
        self.server = grpc.server(futures.ThreadPoolExecutor(max_workers=4), handlers=(tenant, monitor))
        self.port = self.server.add_insecure_port("127.0.0.1:0")
        self.server.start()

    def client(self, **options):
        return nopacs.Client(f"http://127.0.0.1:{self.port}", "nopacs_" + "1" * 12 + "_" + "2" * 40, **options)

    def stop(self):
        self.server.stop(0)


@pytest.fixture
def slept(monkeypatch):
    """The waits the client would make, recorded and not made."""
    waits = []
    monkeypatch.setattr("nopacs.client.time.sleep", waits.append)
    return waits


@pytest.fixture
def fake():
    made = []

    def make(*args, **kwargs):
        f = Fake(*args, **kwargs)
        made.append(f)
        return f

    yield make
    for f in made:
        f.stop()


def test_nothing_is_repeated_unless_a_retry_is_given(fake, slept):
    """Off by default: a read that fails once raises at once."""
    f = fake(failures=1)
    with f.client() as c, pytest.raises(nopacs.Error) as caught:
        c.tenants.ListTenants(tenant_pb2.ListTenantsRequest())
    assert caught.value.code == grpc.StatusCode.UNAVAILABLE
    assert f.calls == {"ListTenants": 1} and slept == []


def test_a_read_is_sent_again_after_unavailable_with_a_growing_wait(fake, slept):
    """A method with no side effects is repeated; the wait doubles from 0.2 seconds."""
    f = fake(failures=2)
    with f.client(retry=nopacs.Retry(attempts=3, max_wait=10)) as c:
        c.tenants.ListTenants(tenant_pb2.ListTenantsRequest())
    assert f.calls == {"ListTenants": 3}
    assert slept == [0.2, 0.4]


def test_the_attempts_are_capped(fake, slept):
    """A server that stays away is asked `attempts` times, then its error is raised."""
    f = fake(failures=99)
    with f.client(retry=nopacs.Retry(attempts=3, max_wait=10)) as c, pytest.raises(nopacs.Error) as caught:
        c.tenants.ListTenants(tenant_pb2.ListTenantsRequest())
    assert caught.value.code == grpc.StatusCode.UNAVAILABLE
    assert f.calls == {"ListTenants": 3} and len(slept) == 2


def test_an_idempotent_method_is_repeated(fake, slept):
    """DeleteTenant is IDEMPOTENT in the contract: sending it twice leaves the same state."""
    f = fake(failures=1)
    with f.client(retry=nopacs.Retry()) as c:
        c.tenants.DeleteTenant(tenant_pb2.DeleteTenantRequest(name="t"))
    assert f.calls == {"DeleteTenant": 2}


def test_a_create_without_a_key_is_never_repeated(fake, slept):
    """The first attempt may have made the tenant: sending again could make two."""
    f = fake(failures=1)
    with f.client(retry=nopacs.Retry()) as c, pytest.raises(nopacs.Error):
        c.tenants.CreateTenant(tenant_pb2.CreateTenantRequest(name="t"))
    assert f.calls == {"CreateTenant": 1} and slept == []


def test_a_create_with_an_idempotency_key_is_repeated(fake, slept):
    """The server answers a repeated key with what the first made, so the repeat is safe."""
    f = fake(failures=1)
    with f.client(retry=nopacs.Retry()) as c:
        c.tenants.CreateTenant(tenant_pb2.CreateTenantRequest(name="t", idempotency_key="k1"))
    assert f.calls == {"CreateTenant": 2}


def test_an_error_with_a_delay_waits_that_delay_whatever_its_code(fake, slept):
    """RetryInfo names how long to wait; an error that carries it is repeated even when it is not UNAVAILABLE."""
    f = fake(failures=1, code=grpc.StatusCode.RESOURCE_EXHAUSTED, delay_nanos=250_000_000)
    with f.client(retry=nopacs.Retry()) as c:
        c.tenants.ListTenants(tenant_pb2.ListTenantsRequest())
    assert f.calls == {"ListTenants": 2} and slept == [0.25]


def test_a_delay_past_the_total_wait_is_not_waited(fake, slept):
    """The total wait is capped: an error that asks for longer is raised instead."""
    f = fake(failures=1, code=grpc.StatusCode.RESOURCE_EXHAUSTED, delay_nanos=900_000_000)
    with f.client(retry=nopacs.Retry(attempts=3, max_wait=0.5)) as c, pytest.raises(nopacs.Error) as caught:
        c.tenants.ListTenants(tenant_pb2.ListTenantsRequest())
    assert caught.value.retry_delay.total_seconds() == 0.9
    assert f.calls == {"ListTenants": 1} and slept == []


def test_another_failure_without_a_delay_is_not_repeated(fake, slept):
    """Only UNAVAILABLE and a named delay are worth waiting for."""
    f = fake(failures=1, code=grpc.StatusCode.PERMISSION_DENIED)
    with f.client(retry=nopacs.Retry()) as c, pytest.raises(nopacs.Error) as caught:
        c.tenants.ListTenants(tenant_pb2.ListTenantsRequest())
    assert caught.value.code == grpc.StatusCode.PERMISSION_DENIED
    assert f.calls == {"ListTenants": 1}


def test_a_stream_is_never_repeated_by_the_retry(fake, slept):
    """Watch is a read, but a stream resumes from a cursor: follow_events does that, not the retry."""
    f = fake(failures=0)
    request = monitor_pb2.WatchRequest(scope=scope_pb2.Scope(tenant="t"))
    with f.client(retry=nopacs.Retry()) as c, pytest.raises(nopacs.Error):
        list(c.monitor.Watch(request))
    assert f.calls == {"Watch": 1} and slept == []


def test_a_retry_needs_at_least_one_attempt():
    with pytest.raises(ValueError):
        nopacs.Retry(attempts=0)


def _services():
    """Every service descriptor of the generated code."""
    import nopacs.v1 as package

    for info in pkgutil.iter_modules(package.__path__):
        if info.name.endswith("_pb2"):
            module = importlib.import_module(f"nopacs.v1.{info.name}")
            for service in module.DESCRIPTOR.services_by_name.values():
                yield module.__name__, service


def test_the_methods_that_may_be_repeated_are_the_contracts_own():
    """The rule reads idempotency_level from the descriptors: every NO_SIDE_EFFECTS or IDEMPOTENT method
    is repeatable with an empty request, and every other one is not."""
    repeatable = other = 0
    for module, service in _services():
        for method in service.methods:
            level = method.GetOptions().idempotency_level
            want = level in (1, 2)
            assert retry_module.may_repeat(module, service.name, method.name, None) is want, (service.name, method.name)
            repeatable += want
            other += not want
    # The contract marks most reads and the deletes and sets that a repeat leaves as they were.
    assert repeatable > 100 and other > 20, (repeatable, other)
