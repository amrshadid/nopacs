# SPDX-License-Identifier: Apache-2.0
"""The channel to a nopacs server and the stubs of its services."""

import ipaddress
import os
import re
import time
import urllib.parse
from collections.abc import Callable, Iterable, Iterator, Mapping, Sequence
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
    prepared_pb2_grpc,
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
from nopacs.events import FollowedEvent, follow_events
from nopacs.export import HttpTarget, export_rows
from nopacs.follow_store import DEFAULT_FOLLOW_TIMEOUT, follow_store
from nopacs.links import make_links
from nopacs.retry import Retry, may_repeat
from nopacs.store import DEFAULT_MAX_BYTES, DEFAULT_MAX_PARTS, DEFAULT_MAX_WAITS, StoreResult, store
from nopacs.thumbnail import Thumbnail, thumbnail

# A key is the visible ASCII characters, with no space: anything else cannot
# be an HTTP header value, and would be echoed back by the transport's errors.
_KEY = re.compile(r"[\x21-\x7e]+")


def _read_address(address: str, tls: Optional[bool]) -> "tuple[str, bool]":
    """Read a server's address: ``host:port``, a ``unix:`` socket, or an ``http(s)://`` URL.

    Answers the ``host:port`` (or socket) the channel dials and whether it
    speaks TLS. A URL's scheme says it (``https`` is TLS, ``http`` is not) and
    its port defaults to 443 or 80; ``tls``, when it is not None, must agree. A
    bare address is TLS unless ``tls`` says otherwise.
    """
    if address.startswith(("unix:", "unix-abstract:")) or "://" not in address:
        return address, True if tls is None else tls
    parts = urllib.parse.urlsplit(address)
    if parts.scheme not in ("http", "https"):
        raise ValueError(f"the address is host:port or an http(s):// URL, not {parts.scheme}://")
    if parts.path not in ("", "/") or parts.query or parts.fragment or parts.username is not None:
        raise ValueError("the address is a scheme, a host and a port: no path, query or credentials")
    secure = parts.scheme == "https"
    if tls is not None and tls != secure:
        raise ValueError(f"the address says {parts.scheme}, which tls={tls} contradicts")
    host = parts.hostname or ""
    if not host:
        raise ValueError("the address names no host")
    return f"[{host}]:{parts.port or (443 if secure else 80)}" if ":" in host else f"{host}:{parts.port or (443 if secure else 80)}", secure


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
    stub's own, so the API contract documents it. With a retry policy, a
    unary call the contract allows to be sent twice is sent again after the
    server could not answer it (see nopacs.Retry).
    """

    def __init__(self, stub: Any, timeout: Optional[float], retry: Optional[Retry], pb2_module: str, service: str):
        self._stub = stub
        self._timeout = timeout
        self._retry = retry
        self._pb2_module = pb2_module
        self._service = service

    def __getattr__(self, name: str) -> Callable:
        method = getattr(self._stub, name)
        if name.startswith("_") or not callable(method):
            raise AttributeError(name)
        streams = isinstance(method, grpc.UnaryStreamMultiCallable)

        def call(request, **kwargs):
            if not streams:
                kwargs.setdefault("timeout", self._timeout)
            policy = None if streams or self._retry is None else self._retry
            if policy is not None and not may_repeat(self._pb2_module, self._service, name, request):
                policy = None
            made, waited = 0, 0.0
            while True:
                made += 1
                try:
                    result = method(request, **kwargs)
                except grpc.RpcError as err:
                    error = Error.from_rpc_error(err)
                    wait = policy.wait_for(error, made, waited) if policy is not None else None
                    if wait is None:
                        raise error from None
                    time.sleep(wait)
                    waited += wait
                    continue
                return _raising(result) if streams else result

        call.__name__ = name
        return call


def _raising(stream: Iterable) -> Iterator:
    """Yield a server stream's messages, turning its failure into nopacs.Error."""
    try:
        yield from stream
    except grpc.RpcError as err:
        raise Error.from_rpc_error(err) from None
    finally:
        # A reader that stops early must not leave the stream open: the server
        # holds only a few for each key.
        cancel = getattr(stream, "cancel", None)
        if callable(cancel):
            cancel()


class Client:
    """A connection to one nopacs server, with a stub for each service.

    A unary call returns the response message; a server-streaming call
    returns an iterator of messages. A failure of either raises nopacs.Error.
    Messages and requests are the generated classes in nopacs.v1 (for example
    nopacs.v1.tenant_pb2.ListTenantsRequest).

    Args:
        address: the server's network listener, as a URL such as
            "https://nopacs.example.org:8443" or "http://127.0.0.1:8080" (the
            scheme says whether TLS is used; the port defaults to 443 or 80),
            or as "host:port", which speaks TLS unless tls=False. This is the
            form of the ``NOPACS_SERVER`` variable the command line reads.
        key: the API key, as "nopacs_<id>_<secret>". Leave it out (None) for
            a client that only asks health(): any other call raises
            nopacs.Error (UNAUTHENTICATED) before anything is sent.
        tls: None (the default) for what the address says: TLS, unless it is
            an ``http://`` URL. True or False must agree with a URL's scheme.
            False is for a loopback server started without a certificate; the
            key then travels in clear, so any other address is refused unless
            allow_insecure is True.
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
        retry: a nopacs.Retry, to send a unary call again when the server
            could not answer it (UNAVAILABLE, or an error that names a delay).
            Only a call the contract allows to be sent twice is repeated.
            None (the default) repeats nothing.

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
        tls: Optional[bool] = None,
        root_certificates: Optional[bytes] = None,
        timeout: Optional[float] = 60.0,
        allow_insecure: bool = False,
        client_certificate: Optional[bytes] = None,
        client_private_key: Optional[bytes] = None,
        retry: Optional[Retry] = None,
    ):
        address, tls = _read_address(address, tls)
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
            return _Stub(
                getattr(module, name)(self._channel),
                timeout,
                retry,
                module.__name__.removesuffix("_grpc"),
                name.removesuffix("Stub"),
            )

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
        self.prepared = stub(prepared_pb2_grpc, "PreparedServiceStub")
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

    def thumbnail(
        self,
        tenant: str,
        id: str,
        *,
        media_type: str = "image/jpeg",
        viewport: Optional[tuple] = None,
    ) -> "Thumbnail":
        """Fetch the DICOMweb thumbnail of a study or a series by its stable id.

        The thumbnail is the one picture DICOMweb answers for the resource
        (PS3.18 10.4.1.1.6), the middle frame of its middle instance, drawn by
        the server. The id (``stu_...`` or ``ser_...``, as the catalog and the
        events give it) is turned into the DICOM UIDs by the catalog, so a
        platform that keeps only stable ids needs no UIDs of its own; the
        request goes to the tenant's DICOMweb with this client's key and TLS.

        Args:
            tenant: the tenant's name.
            id: the stable id of a study or a series.
            media_type: ``"image/jpeg"`` (the default) or ``"image/png"``.
            viewport: ``(width, height)`` in pixels the picture is fitted
                into; the server's 128 when None. It is never enlarged.

        Returns:
            a nopacs.Thumbnail with the picture's bytes and media type.

        Raises:
            nopacs.Error: ``PERMISSION_DENIED`` for a masked key, which the
                catalog gives no UIDs and DICOMweb no pictures (they may show
                burned-in text or a face); ``NOT_FOUND`` for an id the tenant
                does not hold; another code for a refusal of the server, such
                as a series with no pixels.
            ValueError: an id of another level, a media type other than JPEG
                or PNG, a viewport that is not two whole pixels, or a client
                whose address is a Unix socket.
        """
        return thumbnail(self, HttpTarget.of(*self._http_args), tenant, id, media_type, viewport)

    def store(
        self,
        tenant: str,
        files,
        *,
        max_parts: int = DEFAULT_MAX_PARTS,
        max_bytes: int = DEFAULT_MAX_BYTES,
        max_waits: int = DEFAULT_MAX_WAITS,
        on_wait=None,
        study_instance_uid: Optional[str] = None,
        patient_label: Optional[str] = None,
        study_label: Optional[str] = None,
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
            study_instance_uid: the Study Instance UID every file has, to store
                into that one study; the server refuses a file of another.
            patient_label: the patient label the study is archived under,
                instead of the one the receiver's naming rule makes. It needs
                ``study_instance_uid`` and a receiver that accepts given
                labels. Never a name, an id or a date of the patient.
            study_label: the study's label, with ``patient_label``; without it
                the naming rule makes the study's.

        Returns:
            a StoreResult: for each instance the server listed, its SOP
            Instance UID and whether it was kept (``stored``), refused
            (``refused``, with the Failure Reason and its words) or dropped by
            a rule of the receiver (``dropped``: not stored, and not to be
            sent again), and the counts. A refused instance is an answer, not an exception.

        A request that was answered is not sent again, so a call that raises
        may have stored the files of its earlier requests; calling again with
        the same files is safe, and the archive answers a copy it holds as a
        duplicate.

        Raises:
            nopacs.Error: the server refused a request whole (``code`` says
                why: UNAUTHENTICATED or PERMISSION_DENIED for a key the
                receiver does not list, NOT_FOUND for a tenant with no
                STOW-RS service, ABORTED or ALREADY_EXISTS for labels the
                receiver does not take or that the study does not have, with
                no file of the request kept, FAILED_PRECONDITION when the
                server did not say it took the labels, whose files may then be
                under the naming rule's), stayed busy past ``max_waits``, or the
                connection broke (UNAVAILABLE); a file that is empty or
                cannot be read.
            ValueError: a bound is below its minimum, a label is empty or
                given without what it needs, or the client's address is a Unix
                socket.
        """
        return store(
            HttpTarget.of(*self._http_args),
            tenant,
            files,
            max_parts=max_parts,
            max_bytes=max_bytes,
            max_waits=max_waits,
            on_wait=on_wait,
            study_instance_uid=study_instance_uid,
            patient_label=patient_label,
            study_label=study_label,
        )

    def follow_store(
        self,
        result: StoreResult,
        *,
        timeout: Optional[float] = DEFAULT_FOLLOW_TIMEOUT,
        receiver: str = "",
        study_instance_uids: Optional[Sequence[str]] = None,
    ) -> list:
        """Follow the receptions of the files a ``store`` call sent until each has ended.

        The store's answer says only that the files were taken; this says what
        became of them. It reads only the receptions of the key that stored
        (``ListReceptions`` by key id and start time, and those in progress;
        ``GetReception`` for one that left both lists or that ended with files
        held), so a key that may only
        store and read its own receptions can call it. A reception is taken
        when its study is one the answer named, and the call returns once each
        study has a reception, the receptions have received at least as many
        files as there are instances the server said it stored (a file sent
        twice is received once), and every one has ended. A study
        that was still arriving from an earlier call is one reception with this
        one's, so its counts include the earlier files.

        Args:
            result: what ``store`` answered.
            timeout: seconds to follow before giving up (15 minutes); None for
                no limit.
            receiver: only receptions of this receiver; empty for every
                receiver the key stored into.
            study_instance_uids: the Study Instance UIDs of the files sent, as
                the files hold them, instead of those the answer named. A
                receiver that de-identifies names none, so without them every
                reception the key's files arrived in since the store began is
                followed, those of another store made at the same time with
                the same key among them.

        Returns:
            a nopacs.FollowedReception for each reception, oldest first: its
            id, step (DONE, QUARANTINED or FAILED), counts of files received,
            archived, duplicate and quarantined, why in one line (``reason``)
            and the count of held files for each reason
            (``quarantine_reasons``). Empty for a result that stored nothing.

        Raises:
            nopacs.FollowTimeoutError: the time limit passed first
                (DEADLINE_EXCEEDED); it names the receptions still open.
            nopacs.Error: any other refusal; a server that cannot answer for a
                while is asked again until the limit.
            ValueError: the result is not one ``store`` answered, or the
                timeout is negative.

        Example::

            result = client.store("lab1", ["a.dcm"])
            for r in client.follow_store(result):
                print(r.id, r.step, r.archived, r.reason)
        """
        return follow_store(
            self, result, timeout=timeout, receiver=receiver, study_instance_uids=study_instance_uids
        )

    def follow_events(
        self,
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
    ) -> Iterator[FollowedEvent]:
        """Yield a tenant's events as they are committed, resuming by itself.

        See nopacs.events.follow_events, which does the work. A stream that
        ends as UNAVAILABLE or DEADLINE_EXCEEDED is opened again from the last
        cursor, an event's or a keep-alive's, after a capped, growing wait;
        each ``FollowedEvent`` carries the cursor to resume from once the event
        is handled. When the server answers CURSOR_EXPIRED or
        EVENT_HISTORY_CHANGED the iterator raises ``nopacs.EventsLostError``:
        read the catalog again and start a new feed from a fresh status.

        Example::

            for followed in client.follow_events("lab1", types=[monitor_pb2.EVENT_TYPE_STUDY_SETTLED]):
                handle(followed.event.study_settled)
                save(followed.cursor)
        """
        return follow_events(
            self,
            tenant,
            tenants=tenants,
            types=types,
            cursor=cursor,
            cursors=cursors,
            stream_timeout=stream_timeout,
            max_streams=max_streams,
            backoff=backoff,
            max_backoff=max_backoff,
        )

    @classmethod
    def from_env(
        cls,
        environ: Optional[Mapping[str, str]] = None,
        *,
        key_required: bool = True,
        **options: Any,
    ) -> "Client":
        """Make a client from the variables the command line reads.

        ``NOPACS_SERVER`` is the server's URL (``https://host:8443``, or
        ``http://127.0.0.1:8080`` for no TLS), ``NOPACS_KEY`` the API key and
        ``NOPACS_CA_FILE`` the path of a PEM file of the authorities to trust,
        for a server with a private certificate. ``environ`` is
        ``os.environ`` when not given; ``options`` are the arguments of the
        constructor (a timeout, a retry) and win over the variables.

        Args:
            key_required: when False a missing ``NOPACS_KEY`` makes a client
                that can only ask ``health()``.

        Raises:
            ValueError: a variable that is needed is not set, or
                ``NOPACS_SERVER`` is not an ``http://`` or ``https://`` URL
                (the constructor alone also takes ``host:port``).
        """
        env = os.environ if environ is None else environ
        server = env.get("NOPACS_SERVER", "")
        if not server:
            raise ValueError("NOPACS_SERVER is not set: it is the server's URL, such as https://nopacs.example.org:8443")
        # The command line takes a URL and nothing else, so a platform's
        # programs fail the same way on a bare host:port instead of
        # guessing TLS for it.
        if urllib.parse.urlsplit(server).scheme not in ("http", "https") or not urllib.parse.urlsplit(server).hostname:
            raise ValueError(
                "NOPACS_SERVER is not an http:// or https:// URL: it is the server's URL, such as https://nopacs.example.org:8443"
            )
        key = env.get("NOPACS_KEY") or None
        if key is None and key_required:
            raise ValueError("NOPACS_KEY is not set: it is the API key, nopacs_<id>_<secret>")
        ca_file = env.get("NOPACS_CA_FILE")
        if ca_file and "root_certificates" not in options:
            with open(ca_file, "rb") as handle:
                options["root_certificates"] = handle.read()
        return cls(server, key, **options)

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
