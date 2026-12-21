# SPDX-License-Identifier: Apache-2.0
"""The channel to a nopacs server and the stubs of its services."""

import ipaddress
import re
from collections.abc import Callable, Iterable, Iterator, Sequence
from datetime import timedelta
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
    dataset_pb2_grpc,
    deid_pb2_grpc,
    download_pb2_grpc,
    job_pb2_grpc,
    metadata_pb2_grpc,
    monitor_pb2_grpc,
    node_pb2_grpc,
    profile_pb2_grpc,
    quarantine_pb2_grpc,
    receiver_pb2_grpc,
    reception_pb2_grpc,
    rejection_pb2_grpc,
    replica_pb2_grpc,
    retention_pb2_grpc,
    route_pb2_grpc,
    search_pb2_grpc,
    sender_pb2_grpc,
    settings_pb2_grpc,
    storage_pb2_grpc,
    study_link_pb2_grpc,
    tenant_pb2_grpc,
    topic_pb2_grpc,
    transfer_pb2_grpc,
    webhook_pb2_grpc,
    worklist_pb2_grpc,
)
from nopacs.download import Download, download, download_series
from nopacs.errors import Error
from nopacs.export import HttpTarget, export_rows
from nopacs.links import make_links
from nopacs.store import DEFAULT_MAX_BYTES, DEFAULT_MAX_PARTS, DEFAULT_MAX_WAITS, StoreResult, store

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
    """A connection to one nopacs server, with a stub for each service.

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
        client_certificate: PEM bytes of a TLS client certificate to present, for
            a key that works only with one (``nopacs key create --client-cert``).
            Needs client_private_key and tls=True.
        client_private_key: PEM bytes of that certificate's private key, which
            never leaves this process: the handshake proves the client holds it.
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
        client_certificate: Optional[bytes] = None,
        client_private_key: Optional[bytes] = None,
    ):
        if key is not None and not key:
            raise ValueError("the key is empty; leave it out (None) for a client that only asks health()")
        if key is not None and not _KEY.fullmatch(key):
            raise ValueError("the key has a character that is not visible ASCII (no spaces or line breaks)")
        if (client_certificate is None) != (client_private_key is None):
            raise ValueError("client_certificate and client_private_key are given together")
        if tls:
            channel = grpc.secure_channel(
                address, grpc.ssl_channel_credentials(root_certificates, client_private_key, client_certificate)
            )
        else:
            if client_certificate is not None:
                raise ValueError("a client certificate needs tls=True")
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
        # The plain HTTP routes are reached on demand: a Unix socket address has
        # none, and that must not stop a client that never uses them.
        self._http_args = (address, key, tls, root_certificates, timeout, client_certificate, client_private_key)

        def stub(module, name):
            return _Stub(getattr(module, name)(self._channel), timeout)

        self.access = stub(access_pb2_grpc, "AccessServiceStub")
        self.audit = stub(audit_pb2_grpc, "AuditServiceStub")
        self.audit_seal = stub(audit_seal_pb2_grpc, "AuditSealServiceStub")
        self.backups = stub(backup_pb2_grpc, "BackupServiceStub")
        self.catalog = stub(catalog_pb2_grpc, "CatalogServiceStub")
        self.corrections = stub(correction_pb2_grpc, "CorrectionServiceStub")
        self.data = stub(data_pb2_grpc, "DataServiceStub")
        self.datasets = stub(dataset_pb2_grpc, "DatasetServiceStub")
        self.deid = stub(deid_pb2_grpc, "DeidServiceStub")
        self.jobs = stub(job_pb2_grpc, "JobServiceStub")
        self.metadata = stub(metadata_pb2_grpc, "MetadataServiceStub")
        self.monitor = stub(monitor_pb2_grpc, "MonitorServiceStub")
        self.nodes = stub(node_pb2_grpc, "NodeServiceStub")
        self.profiles = stub(profile_pb2_grpc, "ProfileServiceStub")
        self.quarantine = stub(quarantine_pb2_grpc, "QuarantineServiceStub")
        self.receivers = stub(receiver_pb2_grpc, "ReceiverServiceStub")
        self.receptions = stub(reception_pb2_grpc, "ReceptionServiceStub")
        self.rejections = stub(rejection_pb2_grpc, "RejectionServiceStub")
        self.downloads = stub(download_pb2_grpc, "DownloadServiceStub")
        self.replicas = stub(replica_pb2_grpc, "ReplicaServiceStub")
        self.retention = stub(retention_pb2_grpc, "RetentionServiceStub")
        self.routes = stub(route_pb2_grpc, "RouteServiceStub")
        self.search = stub(search_pb2_grpc, "SearchServiceStub")
        self.senders = stub(sender_pb2_grpc, "SenderServiceStub")
        self.settings = stub(settings_pb2_grpc, "SettingsServiceStub")
        self.storages = stub(storage_pb2_grpc, "StorageServiceStub")
        self.study_links = stub(study_link_pb2_grpc, "StudyLinkServiceStub")
        self.tenants = stub(tenant_pb2_grpc, "TenantServiceStub")
        self.topics = stub(topic_pb2_grpc, "TopicServiceStub")
        self.transfers = stub(transfer_pb2_grpc, "TransferServiceStub")
        self.webhooks = stub(webhook_pb2_grpc, "WebhookServiceStub")
        self.worklist = stub(worklist_pb2_grpc, "WorklistServiceStub")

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

    def export(
        self,
        tenant: str,
        query: str = "",
        *,
        level: str = "series",
        fields: Optional[Sequence[str]] = None,
        format: str = "csv",
        spreadsheet_safe: bool = False,
        limit: Optional[int] = None,
    ) -> Iterator[dict]:
        """Stream the rows of a search over a tenant, one dict for each patient, study or series.

        This is the bulk route ``GET /tenants/<tenant>/export`` on the server's
        port, with the same key (reader role on the tenant); it reads only the
        tenant's database. The rows are the ones ``client.search.Search`` finds
        for the same query and level, without paging through the API.

        Args:
            tenant: the tenant's name.
            query: the search condition, such as ``'Modality == "MR"'``; empty
                for every row.
            level: what a row is: ``"series"`` (the default), ``"study"`` or
                ``"patient"``.
            fields: the search fields written after the level's fixed columns;
                None for every indexed attribute of the level.
            format: ``"csv"`` or ``"jsonl"``. With CSV each row is a dict of
                strings keyed by the header, a field with several values one
                string joined by a backslash. With JSON Lines it is the parsed
                object: a field with several values is a list, a number a
                number, a missing value None.
            spreadsheet_safe: CSV only: write a cell that starts like a formula
                (``=``, ``+``, ``-``, ``@``) with a leading apostrophe, for a
                file a person opens in a spreadsheet. It changes those cells,
                a negative number among them, so leave it off for a program.
            limit: the most rows to answer; the server stops there and the
                export is still proved whole. None (the default) for every
                row that matches.

        The rows come as they are read, so the iterator holds one at a time.
        The server proves the end of an export with the trailers
        ``Nopacs-Rows`` and ``Nopacs-Complete`` (and, in JSON Lines, a last
        line); the iterator checks them after the last row, and raises
        ``nopacs.Error`` with ``DATA_LOSS`` when they are missing or disagree
        with what was read, so a server that stopped mid-answer cannot pass for
        a short result. Rows already yielded then are not whole: do not keep
        them. A proxy that drops trailers makes a CSV export raise for that
        reason; JSON Lines still proves its end by its last line.

        Raises:
            nopacs.Error: the request was refused (``code`` and ``reason`` say
                why; the failure comes before the first row), the connection
                broke, or the export was not whole.
            ValueError: ``format`` is neither ``"csv"`` nor ``"jsonl"``, or the
                client's address is a Unix socket.
        """
        return export_rows(
            HttpTarget.of(*self._http_args),
            tenant,
            query,
            level=level,
            fields=fields,
            format=format,
            spreadsheet_safe=spreadsheet_safe,
            limit=limit,
        )

    def download_series(
        self,
        tenant: str,
        patient_label: str,
        study_label: str,
        series_label: str,
        directory,
        *,
        timeout: Optional[float] = None,
    ) -> Download:
        """Write one series' files into a directory, each checked against its announced SHA-256.

        See nopacs.download.download_series, which does the work: a file that
        does not match is deleted and the call raises ``nopacs.Error``
        (``DATA_LOSS``); a ``manifest-sha256.txt`` that ``sha256sum -c`` reads
        is written once every file is in.
        """
        return download_series(
            self, tenant, patient_label, study_label, series_label, directory, timeout=timeout
        )

    def download(
        self,
        tenant: str,
        patient_label: str,
        directory,
        *,
        study_label: str = "",
        series_label: str = "",
        resume: bool = True,
        timeout: Optional[float] = None,
    ) -> Download:
        """Write a patient's, a study's or a series' files under a directory, checked, resuming a cut download.

        See nopacs.download.download: each series goes into
        ``<directory>/<study>/<series>/`` with its own manifest, and a call made
        again with the same arguments fetches only what is not yet whole there.
        """
        return download(
            self, tenant, patient_label, directory,
            study_label=study_label, series_label=series_label, resume=resume, timeout=timeout,
        )

    def make_links(
        self,
        tenant: str,
        patient_label: str,
        study_label: str,
        series_label: str,
        instance_id: str = "",
        *,
        lifetime: Optional[timedelta] = None,
        base_url: Optional[str] = None,
    ) -> list:
        """Make download links: URLs any HTTP client fetches without a key, for a short time.

        ``base_url``, when given, is the address the links are joined to, its
        path kept, such as ``https://proxy.example.org/nopacs`` for a proxy
        that serves the API under a path; otherwise this client's scheme,
        host and port.

        One link for the named instance, or one for each instance of the series
        (every page is asked for). Each is the server's plain HTTP download of
        the instance with a signed token, joined to this client's address, so
        a browser, curl or a pipeline's node fetches it as is. A fetch is
        checked as this client's key: revoking the key, or removing its grant,
        ends every link it made. Links end after ``lifetime`` (at most the
        tenant's ``download.link-lifetime``, 15 minutes by default and never
        more; None for that).

        Returns:
            a list of nopacs.Link, each with its URL, length, SHA-256 and end.

        Raises:
            nopacs.Error: refused (a masked key and a series archived as
                received, a lifetime out of bounds) or not found.
            ValueError: the client's address is a Unix socket, which no
                browser reaches.
        """
        return make_links(
            self,
            HttpTarget.of(*self._http_args),
            tenant,
            patient_label,
            study_label,
            series_label,
            instance_id,
            lifetime,
            base_url,
        )

    def store(
        self,
        tenant: str,
        files,
        *,
        max_parts: int = DEFAULT_MAX_PARTS,
        max_bytes: int = DEFAULT_MAX_BYTES,
        max_waits: int = DEFAULT_MAX_WAITS,
        on_wait=None,
    ) -> StoreResult:
        """Store DICOM Part 10 files in a tenant through its STOW-RS service (PS3.18 10.5).

        This is ``POST /tenants/<tenant>/dicom-web/studies`` on the server's
        port, with this client's key and TLS settings. The tenant needs a
        STOW-RS receiver that lists the key, and the key needs the writer role
        on the tenant or more; the receiver decides what happens to the files
        (de-identified by its profile, or archived as received).

        Args:
            tenant: the tenant's name.
            files: paths (``str`` or ``os.PathLike``) of Part 10 files, or the
                bytes of one held in memory, in any iterable. A file is read
                from disk only as its request is sent, so a folder of any size
                never sits in memory.
            max_parts: most files in one request (500).
            max_bytes: most bytes of files in one request (256 MiB); a file
                larger than this goes alone.
            max_waits: how many times one request waits and tries again when
                the server answers 429 or 503 with a ``Retry-After`` (30).
            on_wait: optional ``on_wait(reason, seconds)``, called before each
                wait with the server's reason (``"rebuilding"``,
                ``"switching"``, ``"busy"`` when it named none, ...) and the
                seconds about to be waited. With none, one warning for the
                call is logged to the ``nopacs`` logger. A disk below its
                reserve is not waited out: it raises StorageFullError. An exception
                raised by the callback ends the call: the requests before it
                stay stored, and the one being waited for is not sent again.

        Returns:
            a StoreResult: for each instance the server listed, its SOP
            Instance UID and whether it was kept (``stored``) or refused
            (``refused``, with the Failure Reason and its words), and the
            counts. A refused instance is an answer, not an exception.

        A request that was answered is not sent again, so a call that raises
        may have stored the files of its earlier requests; calling again with
        the same files is safe, and the archive answers a copy it holds as a
        duplicate.

        Raises:
            nopacs.Error: the server refused a request whole (``code`` says
                why: UNAUTHENTICATED or PERMISSION_DENIED for a key the
                receiver does not list, NOT_FOUND for a tenant with no
                STOW-RS service), stayed busy past ``max_waits``, or the
                connection broke (UNAVAILABLE); a file that is empty or
                cannot be read.
            ValueError: a bound is below its minimum, or the client's address
                is a Unix socket.
        """
        return store(
            HttpTarget.of(*self._http_args),
            tenant,
            files,
            max_parts=max_parts,
            max_bytes=max_bytes,
            max_waits=max_waits,
            on_wait=on_wait,
        )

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
