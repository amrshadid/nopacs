# SPDX-License-Identifier: Apache-2.0
"""The export route: the rows of a search, streamed, with the proof that they are whole."""

import codecs
import csv
import json
import os
import socket
import ssl
import tempfile
import urllib.parse
from collections.abc import Iterator, Sequence
from dataclasses import dataclass
from typing import Any, Optional

import grpc

from nopacs.errors import Error

# The trailers that prove the end of an export: the server sends them after the
# last byte, so a stream cut anywhere else carries neither.
_ROWS_TRAILER = "nopacs-rows"
_COMPLETE_TRAILER = "nopacs-complete"
# An error answer is a short JSON object; a longer body is not one.
_MAX_ERROR_BODY = 64 * 1024


@dataclass(frozen=True)
class HttpTarget:
    """Where and how a client reaches the server's plain HTTP routes."""

    host: str
    port: int
    tls: bool
    key: Optional[str]
    root_certificates: Optional[bytes]
    timeout: Optional[float]
    client_certificate: Optional[bytes] = None
    client_private_key: Optional[bytes] = None

    @classmethod
    def of(
        cls, address: str, key, tls: bool, root_certificates, timeout, client_certificate=None, client_private_key=None
    ) -> "HttpTarget":
        """Read a client's "host:port" address; a Unix socket has no HTTP route to reach."""
        if address.startswith(("unix:", "unix-abstract:")):
            raise ValueError("the HTTP routes (export) need a host:port address, not a Unix socket")
        parts = urllib.parse.urlsplit("//" + address)
        if not parts.hostname:
            raise ValueError(f"cannot read a host from the address {address!r}")
        return cls(
            parts.hostname, parts.port or (443 if tls else 80), tls, key, root_certificates, timeout,
            client_certificate, client_private_key,
        )

    def ssl_context(self) -> ssl.SSLContext:
        """The TLS context of this target: its trusted authorities and, when it has one, its client certificate."""
        context = ssl.create_default_context()
        if self.root_certificates is not None:
            context = ssl.create_default_context(cadata=self.root_certificates.decode("ascii", "replace"))
        if self.client_certificate is not None and self.client_private_key is not None:
            # load_cert_chain reads files only; the key sits in a private
            # (0600) file for the moment it takes to load.
            with tempfile.TemporaryDirectory(prefix="nopacs-tls.") as scratch:
                cert, key = os.path.join(scratch, "cert.pem"), os.path.join(scratch, "key.pem")
                for path, data in ((cert, self.client_certificate), (key, self.client_private_key)):
                    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
                    with os.fdopen(fd, "wb") as handle:
                        handle.write(data)
                context.load_cert_chain(cert, key)
        return context

    def connect(self) -> "_Connection":
        """Open a connection to the server, over TLS when this target is."""
        sock = socket.create_connection((self.host, self.port), timeout=self.timeout)
        try:
            if self.tls:
                sock = self.ssl_context().wrap_socket(sock, server_hostname=self.host)
        except BaseException:
            sock.close()
            raise
        return _Connection(sock, self.host if ":" not in self.host else f"[{self.host}]", self.port)


class _WireError(OSError):
    """The server's answer is not well-formed HTTP/1.1 or stopped inside a part."""


class _Connection:
    """One HTTP/1.1 connection that makes one request and keeps the trailers of a chunked answer.

    The standard library's http.client reads the trailer block after the last
    chunk and discards it, and offers no public way to keep it; the export's
    proof of completeness is in it, so the answer is read here.
    """

    def __init__(self, sock: socket.socket, host: str, port: int):
        self._sock, self._host, self._port = sock, host, port

    def request(self, path: str, headers: dict) -> "_Response":
        """Send a GET and read the status line and headers of the answer."""
        lines = [f"GET {path} HTTP/1.1", f"Host: {self._host}:{self._port}", "Connection: close"]
        lines += [f"{name}: {value}" for name, value in headers.items()]
        self._sock.sendall(("\r\n".join(lines) + "\r\n\r\n").encode("ascii"))
        return _Response(self._sock.makefile("rb"))

    def close(self) -> None:
        """Close the connection."""
        self._sock.close()


def _read_line(fp) -> bytes:
    line = fp.readline(65537)
    if len(line) > 65536:
        raise _WireError("a line is too long")
    return line


def _read_fields(fp) -> dict:
    """Read header or trailer lines up to the empty line, as lowercase name -> value."""
    fields: dict = {}
    count = 0
    while True:
        line = _read_line(fp)
        if line in (b"\r\n", b"\n"):
            return fields
        if not line:
            raise _WireError("the answer stopped inside its header fields")
        count += 1
        if count > 100:
            raise _WireError("more than 100 header fields")
        name, sep, value = line.decode("latin-1").partition(":")
        if not sep:
            raise _WireError("a header field has no colon")
        name = name.strip().lower()
        value = value.strip()
        fields[name] = fields[name] + ", " + value if name in fields else value


class _Response:
    """The answer to a request: status, headers, a body read decoded, and the trailers once the body ended."""

    def __init__(self, fp):
        self._fp = fp
        status_line = _read_line(fp).decode("latin-1").split(None, 2)
        if len(status_line) < 2 or not status_line[0].startswith("HTTP/1.") or not status_line[1].isdigit():
            raise _WireError("the answer has no valid status line")
        self.status = int(status_line[1])
        self._headers = _read_fields(fp)
        #: The trailer fields (lowercase names) once a chunked body has ended; None when it carried none.
        self.trailers: Optional[dict] = None
        coding = self._headers.get("transfer-encoding", "").lower()
        self._chunked = coding.split(",")[-1].strip() == "chunked"
        self._left: Optional[int] = None  # bytes left in the chunk, or in a body with a length
        self._done = self.status in (204, 304) or 100 <= self.status < 200
        if not self._chunked and "content-length" in self._headers:
            length = self._headers["content-length"]
            if not length.isdigit():
                raise _WireError("the answer's Content-Length is not a number")
            self._left = int(length)

    def getheader(self, name: str) -> Optional[str]:
        """The value of a header field, or None."""
        return self._headers.get(name.lower())

    def read(self, amount: int) -> bytes:
        """Up to ``amount`` bytes of the body; empty at its end. Raises OSError when it stops short."""
        if self._done or amount <= 0:
            return b""
        if self._chunked:
            return self._read_chunked(amount)
        if self._left is None:
            return self._fp.read(amount) or self._end()
        if self._left == 0:
            return self._end()
        data = self._fp.read(min(amount, self._left))
        if not data:
            raise _WireError("the body stopped before its Content-Length")
        self._left -= len(data)
        return data

    def _end(self) -> bytes:
        self._done = True
        return b""

    def _read_chunked(self, amount: int) -> bytes:
        if not self._left:
            if self._left == 0:
                if self._fp.read(2) != b"\r\n":
                    raise _WireError("a chunk is not followed by its line break")
            line = _read_line(self._fp)
            if not line.endswith(b"\n"):
                raise _WireError("the body stopped inside a chunk header")
            try:
                size = int(line.split(b";")[0].strip(), 16)
            except ValueError:
                raise _WireError("a chunk's size is not a hexadecimal number") from None
            if size == 0:
                fields = _read_fields(self._fp)
                self.trailers = fields or None
                return self._end()
            self._left = size
        data = self._fp.read(min(amount, self._left))
        if not data:
            raise _WireError("the body stopped inside a chunk")
        self._left -= len(data)
        return data


def _lines(response: "_Response") -> Iterator[str]:
    """Yield the body's lines, each with its "\\n", split on that character alone.

    str.splitlines would also split at characters such as U+2028, which an
    unquoted CSV cell may hold.
    """
    decoder = codecs.getincrementaldecoder("utf-8")("strict")
    pending = ""
    while True:
        chunk = response.read(64 * 1024)
        if not chunk:
            break
        pending += decoder.decode(chunk)
        *lines, pending = pending.split("\n")
        for line in lines:
            yield line + "\n"
    pending += decoder.decode(b"", final=True)
    if pending:
        yield pending


def _incomplete(why: str) -> Error:
    return Error(grpc.StatusCode.DATA_LOSS, "the export is not whole: " + why)


def export_rows(
    target: HttpTarget,
    tenant: str,
    query: str = "",
    *,
    level: str = "series",
    fields: Optional[Sequence[str]] = None,
    format: str = "csv",
    spreadsheet_safe: bool = False,
    limit: Optional[int] = None,
) -> Iterator[dict]:
    """Stream the rows of ``GET /tenants/<tenant>/export``; see Client.export."""
    if format not in ("csv", "jsonl"):
        raise ValueError("format is 'csv' or 'jsonl'")
    if limit is not None and (isinstance(limit, bool) or not isinstance(limit, int) or limit < 1):
        raise ValueError("limit is a whole number of at least 1, or None for every row")
    if target.key is None:
        raise Error(grpc.StatusCode.UNAUTHENTICATED, "this client was made without a key: only health() can be called")
    params: dict[str, str] = {"format": format, "level": level}
    if query:
        params["q"] = query
    if fields:
        params["fields"] = ",".join(fields)
    if spreadsheet_safe:
        params["spreadsheet_safe"] = "true"
    if limit is not None:
        params["limit"] = str(limit)
    path = "/tenants/" + urllib.parse.quote(tenant, safe="") + "/export?" + urllib.parse.urlencode(params)
    return _stream(target, path, format)


def _stream(target: HttpTarget, path: str, format: str) -> Iterator[dict]:
    """Make the request and yield its rows. A generator, so a request is made only once rows are asked for."""
    try:
        conn = target.connect()
    except OSError as err:
        raise Error(grpc.StatusCode.UNAVAILABLE, f"the export could not be requested: {type(err).__name__}") from None
    try:
        try:
            response = conn.request(path, {"Authorization": "Bearer " + str(target.key), "Accept-Encoding": "identity"})
        except OSError as err:
            raise Error(grpc.StatusCode.UNAVAILABLE, f"the export could not be requested: {type(err).__name__}") from None
        request_id = response.getheader("Nopacs-Request-Id") or ""
        if response.status != 200:
            try:
                body = response.read(_MAX_ERROR_BODY)
            except OSError:
                body = b""
            raise Error.from_http_response(response.status, request_id, body)
        rows = 0
        try:
            if format == "csv":
                reader = csv.reader(_lines(response))
                header = next(reader, None)
                if header is None:
                    raise _incomplete("the answer has no header line")
                for record in reader:
                    if len(record) != len(header):
                        raise _incomplete("a row has a different number of cells than the header")
                    rows += 1
                    yield dict(zip(header, record))
            else:
                end: Optional[Any] = None
                for line in _lines(response):
                    if end is not None:
                        raise _incomplete("data follows the end line")
                    row = json.loads(line)
                    if isinstance(row, dict) and row.get("_end") is True:
                        end = row
                        continue
                    rows += 1
                    yield row
                if end is None:
                    raise _incomplete("the JSON Lines answer has no end line")
                if end.get("rows") != rows:
                    raise _incomplete("the end line counts a different number of rows than were read")
        except (OSError, csv.Error, ValueError) as err:
            raise _incomplete(f"the connection broke or the data is malformed ({type(err).__name__})") from None
        trailers = response.trailers
        if trailers is None:
            # JSON Lines proves its own end; CSV has only the trailers.
            if format == "csv":
                raise _incomplete(
                    "the answer ended without its trailers (a proxy may have dropped them; format='jsonl' proves its end without them)"
                )
        else:
            if trailers.get(_COMPLETE_TRAILER) != "true":
                raise _incomplete("the answer's Nopacs-Complete trailer is not true")
            if trailers.get(_ROWS_TRAILER) != str(rows):
                raise _incomplete("the answer's Nopacs-Rows trailer counts a different number of rows than were read")
    finally:
        conn.close()
