# SPDX-License-Identifier: Apache-2.0
"""Download links: URLs that fetch one archived instance without a key, for a short time."""

from dataclasses import dataclass
from datetime import datetime, timedelta
from typing import Optional

from google.protobuf import duration_pb2

from nopacs.export import HttpTarget
from nopacs.v1 import data_pb2


@dataclass(frozen=True)
class Link:
    """One instance's download link.

    Attributes:
        instance_id: the instance's id.
        url: the whole URL, joined to the server's address: anyone who holds
            it fetches the instance until ``expires``, so hand it only to whom
            the fetch is meant for, and keep it out of logs.
        length: the instance's length in bytes.
        sha256: the SHA-256 of its bytes, in lowercase hexadecimal; check a
            fetch against it, a redirected one above all.
        direct: a fetch may be redirected to the instance's storage, which
            the server then no longer checks as it sends.
        expires: when the link ends.
    """

    instance_id: str
    url: str
    length: int
    sha256: str
    direct: bool
    expires: datetime

    def __repr__(self) -> str:
        # The URL is a credential until it ends: never printed whole.
        return f"Link(instance_id={self.instance_id!r}, url=<redacted>, length={self.length}, expires={self.expires!r})"


def base_url(target: HttpTarget) -> str:
    """The scheme, host and port a link's path is joined to."""
    host = f"[{target.host}]" if ":" in target.host else target.host
    return f"{'https' if target.tls else 'http'}://{host}:{target.port}"


def make_links(
    client,
    target: HttpTarget,
    tenant: str,
    patient_label: str,
    study_label: str,
    series_label: str,
    instance_id: str = "",
    lifetime: Optional[timedelta] = None,
    base: Optional[str] = None,
) -> list:
    """Make the download links of one instance, or of every instance of a series, page after page.

    See ``Client.make_links``. ``base``, when given, is the address the
    links are joined to, its path kept (a proxy that serves the API under a
    path); otherwise the scheme, host and port of ``target``.
    """
    request = data_pb2.MakeLinksRequest(
        tenant=tenant,
        patient_label=patient_label,
        study_label=study_label,
        series_label=series_label,
        instance_id=instance_id,
        page_size=1000,
    )
    if lifetime is not None:
        request.lifetime.CopyFrom(duration_pb2.Duration(seconds=int(lifetime.total_seconds())))
    base = base.rstrip("/") if base else base_url(target)
    out = []
    while True:
        response = client.data.MakeLinks(request)
        expires = response.expire_time.ToDatetime()
        for link in response.links:
            out.append(
                Link(
                    instance_id=link.instance_id,
                    url=base + link.url,
                    length=link.length,
                    sha256=link.sha256,
                    direct=link.direct,
                    expires=expires,
                )
            )
        if not response.next_page_token:
            return out
        if response.next_page_token == request.page_token:
            raise RuntimeError("the server repeated next_page_token while making links")
        request.page_token = response.next_page_token
