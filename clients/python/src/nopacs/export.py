"""The export route: the rows of a search, streamed, with the proof that they are whole."""

import codecs
import csv
import http.client
import json
import ssl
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

    @classmethod
    def of(cls, address: str, key, tls: bool, root_certificates, timeout) -> "HttpTarget":
        """Read a client's "host:port" address; a Unix socket has no HTTP route to reach."""
        if address.startswith(("unix:", "unix-abstract:")):
            raise ValueError("the HTTP routes (export) need a host:port address, not a Unix socket")
        parts = urllib.parse.urlsplit("//" + address)
        if not parts.hostname:
            raise ValueError(f"cannot read a host from the address {address!r}")
        return cls(parts.hostname, parts.port or (443 if tls else 80), tls, key, root_certificates, timeout)

    def connection(self) -> http.client.HTTPConnection:
        """Open a connection whose responses keep the trailers of a chunked body."""
        if self.tls:
            context = ssl.create_default_context()
            if self.root_certificates is not None:
                context = ssl.create_default_context(cadata=self.root_certificates.decode("ascii", "replace"))
            conn: http.client.HTTPConnection = http.client.HTTPSConnection(
                self.host, self.port, timeout=self.timeout, context=context
            )
        else:
            conn = http.client.HTTPConnection(self.host, self.port, timeout=self.timeout)
        conn.response_class = _TrailerResponse
        return conn


class _TrailerResponse(http.client.HTTPResponse):
    """A response that keeps the trailers of its chunked body instead of discarding them."""

    trailers: Optional[dict] = None

    def _read_and_discard_trailer(self):
        # http.client reads the trailer block after the last chunk and drops it;
        # the export's proof of completeness is in it.
        trailers = {}
        while True:
            line = self.fp.readline(65537)
            if len(line) > 65536:
                raise http.client.LineTooLong("trailer line")
            if line in (b"\r\n", b"\n", b""):
                break
            name, _, value = line.decode("latin-1").partition(":")
            trailers[name.strip().lower()] = value.strip()
            if len(trailers) > 100:
                raise http.client.HTTPException("got more than 100 trailers")
        self.trailers = trailers


def _lines(response: http.client.HTTPResponse) -> Iterator[str]:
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
    conn = target.connection()
    try:
        try:
            conn.request("GET", path, headers={"Authorization": "Bearer " + str(target.key), "Accept-Encoding": "identity"})
            response = conn.getresponse()
        except (OSError, http.client.HTTPException) as err:
            raise Error(grpc.StatusCode.UNAVAILABLE, f"the export could not be requested: {type(err).__name__}") from None
        request_id = response.getheader("Nopacs-Request-Id") or ""
        if response.status != 200:
            try:
                body = response.read(_MAX_ERROR_BODY)
            except (OSError, http.client.HTTPException):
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
        except (OSError, http.client.HTTPException, csv.Error, ValueError) as err:
            raise _incomplete(f"the connection broke or the data is malformed ({type(err).__name__})") from None
        trailers = response.trailers
        if trailers is None:
            # JSON Lines proves its own end; CSV has only the trailers.
            if format == "csv":
                raise _incomplete("the answer ended without its trailers")
        else:
            if trailers.get(_COMPLETE_TRAILER) != "true":
                raise _incomplete("the answer's Nopacs-Complete trailer is not true")
            if trailers.get(_ROWS_TRAILER) != str(rows):
                raise _incomplete("the answer's Nopacs-Rows trailer counts a different number of rows than were read")
    finally:
        conn.close()
