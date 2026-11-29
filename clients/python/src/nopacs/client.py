"""The channel to a NoPACs server and the stubs of its services."""

import ipaddress
import re
from collections.abc import Callable, Iterable, Iterator
from typing import Any, Optional

import grpc

from nopacs.v1 import (
    access_pb2_grpc,
    audit_pb2_grpc,
    audit_seal_pb2_grpc,
    backup_pb2_grpc,
    catalog_pb2_grpc,
    correction_pb2_grpc,
    data_pb2_grpc,
    deid_pb2_grpc,
    job_pb2_grpc,
    metadata_pb2_grpc,
    monitor_pb2_grpc,
    profile_pb2_grpc,
    quarantine_pb2_grpc,
    receiver_pb2_grpc,
    reception_pb2_grpc,
    replica_pb2_grpc,
    retention_pb2_grpc,
    sender_pb2_grpc,
    settings_pb2_grpc,
    storage_pb2_grpc,
    tenant_pb2_grpc,
)
from nopacs.errors import Error

# A key is the visible ASCII characters, with no space: anything else cannot
# be an HTTP header value, and would be echoed back by the transport's errors.
_KEY = re.compile(r"[\x21-\x7e]+")


def _is_local(address: str) -> bool:
    """Say whether an address names this machine: loopback or a Unix socket."""
    if address.startswith(("unix:", "unix-abstract:")):
        return True
    host = address.rsplit(":", 1)[0] if not address.endswith("]") else address
    host = host.strip("[]")
    if host == "localhost":
        return True
    try:
        return ipaddress.ip_address(host).is_loopback
    except ValueError:
        return False


# The standard gRPC health service (grpc/health/v1/health.proto), which the
# server answers without a key. Its two messages are tiny, so they are read and
# written here instead of generated: the contract the client is generated from
# is the server's own, and grpc.health.v1 is not part of it.
_HEALTH_CHECK = "/grpc.health.v1.Health/Check"
# HealthCheckResponse.ServingStatus.SERVING; 0 is UNKNOWN, 2 NOT_SERVING.
_SERVING = 1


def _health_request(service: str) -> bytes:
    """Encode HealthCheckRequest{service}: field 1, length-delimited, omitted when empty."""
    name = service.encode()
    if not name:
        return b""
    length = len(name)
    prefix = bytearray()
    while length >= 0x80:
        prefix.append(length & 0x7F | 0x80)
        length >>= 7
    prefix.append(length)
    return b"\x0a" + bytes(prefix) + name


def _health_status(data: bytes) -> int:
    """Decode HealthCheckResponse: its field 1, a varint, 0 (UNKNOWN) when absent."""
    i, status = 0, 0
    while i < len(data):
        tag = data[i]
        i += 1
        if tag & 7 != 0:
            # The response has no other kind of field; a different one is not this service.
            raise ValueError("not a health check response")
        value, shift = 0, 0
        while True:
            if i >= len(data):
                raise ValueError("not a health check response")
            byte = data[i]
            i += 1
            value |= (byte & 0x7F) << shift
            shift += 7
            if not byte & 0x80:
                break
        if tag >> 3 == 1:
            status = value
    return status


class _KeyInterceptor(
    grpc.UnaryUnaryClientInterceptor,
    grpc.UnaryStreamClientInterceptor,
    grpc.StreamUnaryClientInterceptor,
    grpc.StreamStreamClientInterceptor,
):
    """Adds the key to every call as the bearer credential the server reads.

    Call credentials of grpc are refused on a channel without TLS, and the
    server also serves loopback without it, so the header is added here.
    """

    def __init__(self, key: str):
        self._header = ("authorization", "Bearer " + key)

    def _with_key(self, details):
        metadata = list(details.metadata or ()) + [self._header]
        return details._replace(metadata=metadata)

    def intercept_unary_unary(self, continuation, details, request):
        return continuation(self._with_key(details), request)

    def intercept_unary_stream(self, continuation, details, request):
        return continuation(self._with_key(details), request)

    def intercept_stream_unary(self, continuation, details, request_iterator):
        return continuation(self._with_key(details), request_iterator)

    def intercept_stream_stream(self, continuation, details, request_iterator):
        return continuation(self._with_key(details), request_iterator)


class _NoKeyInterceptor(
    grpc.UnaryUnaryClientInterceptor,
    grpc.UnaryStreamClientInterceptor,
    grpc.StreamUnaryClientInterceptor,
    grpc.StreamStreamClientInterceptor,
):
    """Refuses every call of a client made without a key, before anything is sent.

    The health call does not go through the intercepted channel, so it is not
    refused.
    """

    @staticmethod
    def _refuse(*_args):
        raise Error(
            grpc.StatusCode.UNAUTHENTICATED,
            "this client was made without a key: only health() can be called",
        )

    intercept_unary_unary = intercept_unary_stream = _refuse
    intercept_stream_unary = intercept_stream_stream = _refuse


class _Stub:
    """A generated stub whose methods raise nopacs.Error instead of grpc's.

    Attribute access answers the stub's method, wrapped; everything else
    (names, arguments, the request and response messages) is the generated
    stub's own, so the API contract documents it.
    """

    def __init__(self, stub: Any, timeout: Optional[float]):
        self._stub = stub
        self._timeout = timeout

    def __getattr__(self, name: str) -> Callable:
        method = getattr(self._stub, name)
        if name.startswith("_") or not callable(method):
            raise AttributeError(name)
        streams = isinstance(method, grpc.UnaryStreamMultiCallable)

        def call(request, **kwargs):
            if not streams:
                kwargs.setdefault("timeout", self._timeout)
            try:
                result = method(request, **kwargs)
            except grpc.RpcError as err:
                raise Error.from_rpc_error(err) from None
            return _raising(result) if streams else result

        call.__name__ = name
        return call


def _raising(stream: Iterable) -> Iterator:
    """Yield a server stream's messages, turning its failure into nopacs.Error."""
    try:
        yield from stream
    except grpc.RpcError as err:
        raise Error.from_rpc_error(err) from None


class Client:
    """A connection to one NoPACs server, with a stub for each service.

    A unary call returns the response message; a server-streaming call
    returns an iterator of messages. A failure of either raises nopacs.Error.
    Messages and requests are the generated classes in nopacs.v1 (for example
    nopacs.v1.tenant_pb2.ListTenantsRequest).

    Args:
        address: "host:port" of the server's network listener.
        key: the API key, as "nopacs_<id>_<secret>". Leave it out (None) for
            a client that only asks health(): any other call raises
            nopacs.Error (UNAUTHENTICATED) before anything is sent.
        tls: speak TLS (the default). False is for a loopback server started
            without a certificate; the key then travels in clear, so any other
            address is refused unless allow_insecure is True.
        root_certificates: PEM bytes of the authorities to trust instead of
            grpcio's bundled roots (not the operating system's store), for a
            server with a private certificate.
        timeout: seconds a unary call may take; None for no limit. A server
            stream has no deadline unless you pass timeout= to its call.
        allow_insecure: send the key in clear to a server that is not on this
            machine (tls=False). Off by default; use it only on a network
            you trust.

    Raises:
        ValueError: the key is an empty string (None is no key) or has a
            character a header cannot carry (the message never repeats the
            key), or tls=False for an address that is not this machine
            without allow_insecure.
    """

    def __init__(
        self,
        address: str,
        key: Optional[str] = None,
        tls: bool = True,
        root_certificates: Optional[bytes] = None,
        timeout: Optional[float] = 60.0,
        allow_insecure: bool = False,
    ):
        if key is not None and not key:
            raise ValueError("the key is empty; leave it out (None) for a client that only asks health()")
        if key is not None and not _KEY.fullmatch(key):
            raise ValueError("the key has a character that is not visible ASCII (no spaces or line breaks)")
        if tls:
            channel = grpc.secure_channel(address, grpc.ssl_channel_credentials(root_certificates))
        else:
            if root_certificates is not None:
                raise ValueError("root_certificates need tls=True")
            if not allow_insecure and not _is_local(address):
                raise ValueError(
                    f"tls=False would send the key in clear to {address}, which is not this machine; "
                    "use TLS, or pass allow_insecure=True"
                )
            channel = grpc.insecure_channel(address)
        self._channel = grpc.intercept_channel(channel, _NoKeyInterceptor() if key is None else _KeyInterceptor(key))
        self._raw_channel = channel
        self._timeout = timeout

        def stub(module, name):
            return _Stub(getattr(module, name)(self._channel), timeout)

        self.access = stub(access_pb2_grpc, "AccessServiceStub")
        self.audit = stub(audit_pb2_grpc, "AuditServiceStub")
        self.audit_seal = stub(audit_seal_pb2_grpc, "AuditSealServiceStub")
        self.backups = stub(backup_pb2_grpc, "BackupServiceStub")
        self.catalog = stub(catalog_pb2_grpc, "CatalogServiceStub")
        self.corrections = stub(correction_pb2_grpc, "CorrectionServiceStub")
        self.data = stub(data_pb2_grpc, "DataServiceStub")
        self.deid = stub(deid_pb2_grpc, "DeidServiceStub")
        self.jobs = stub(job_pb2_grpc, "JobServiceStub")
        self.metadata = stub(metadata_pb2_grpc, "MetadataServiceStub")
        self.monitor = stub(monitor_pb2_grpc, "MonitorServiceStub")
        self.profiles = stub(profile_pb2_grpc, "ProfileServiceStub")
        self.quarantine = stub(quarantine_pb2_grpc, "QuarantineServiceStub")
        self.receivers = stub(receiver_pb2_grpc, "ReceiverServiceStub")
        self.receptions = stub(reception_pb2_grpc, "ReceptionServiceStub")
        self.replicas = stub(replica_pb2_grpc, "ReplicaServiceStub")
        self.retention = stub(retention_pb2_grpc, "RetentionServiceStub")
        self.senders = stub(sender_pb2_grpc, "SenderServiceStub")
        self.settings = stub(settings_pb2_grpc, "SettingsServiceStub")
        self.storages = stub(storage_pb2_grpc, "StorageServiceStub")
        self.tenants = stub(tenant_pb2_grpc, "TenantServiceStub")

    def health(self, service: str = "") -> bool:
        """Ask the server's health service whether it is serving.

        The service needs no key and this call sends none, so it answers
        before it matters whether the key works. An empty service names the
        whole server.

        Returns:
            True when the server says SERVING; False when it says NOT_SERVING
            (it is stopping) or anything else.

        Raises:
            nopacs.Error: there was no answer (UNAVAILABLE for a refused
                connection or a certificate that is not trusted,
                DEADLINE_EXCEEDED when the timeout passed), or the server does
                not know the service (NOT_FOUND).
        """
        call = self._raw_channel.unary_unary(
            _HEALTH_CHECK, request_serializer=_health_request, response_deserializer=_health_status
        )
        try:
            return call(service, timeout=self._timeout) == _SERVING
        except grpc.RpcError as err:
            raise Error.from_rpc_error(err) from None

    def close(self) -> None:
        """Close the connection."""
        self._raw_channel.close()

    def __enter__(self) -> "Client":
        return self

    def __exit__(self, *exc) -> None:
        self.close()

    @staticmethod
    def pages(call: Callable, request, field: str) -> Iterator[Any]:
        """Yield every item of a list call, page after page.

        Calls `call(request)`, yields the items of the response's repeated
        field `field`, and calls again with the response's next_page_token
        until the server answers an empty one; a token equal to the one just sent
        raises RuntimeError rather than looping. Set page_size on the request
        to choose the page. The request is not changed.

        Example: client.pages(client.tenants.ListTenants, ListTenantsRequest(), "tenants")
        """
        request = type(request).FromString(request.SerializeToString())
        while True:
            response = call(request)
            yield from getattr(response, field)
            if not response.next_page_token:
                return
            if response.next_page_token == request.page_token:
                raise RuntimeError(f"the server repeated next_page_token while listing {field}")
            request.page_token = response.next_page_token
