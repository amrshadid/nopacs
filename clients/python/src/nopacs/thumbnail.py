# SPDX-License-Identifier: Apache-2.0
"""A study's or a series' DICOMweb thumbnail, fetched by its stable id."""

import urllib.parse
from dataclasses import dataclass
from typing import Optional, Tuple

import grpc

from nopacs.errors import Error
from nopacs.export import HttpTarget
from nopacs.store import _refusal
from nopacs.v1 import catalog_pb2

# A thumbnail is fitted to a viewport of at most 8192 pixels a side; an
# answer far past that is not a thumbnail, and must not fill the memory.
_MAX_BYTES = 64 * 1024 * 1024

_WITHHELD = (
    "this key is masked: the catalog withholds the DICOM UIDs and DICOMweb refuses it pictures, "
    "which may show burned-in text or a face"
)


@dataclass(frozen=True)
class Thumbnail:
    """A picture the server drew: its bytes and its media type."""

    data: bytes
    media_type: str


def _withheld() -> Error:
    return Error(grpc.StatusCode.PERMISSION_DENIED, _WITHHELD)


def _path(client, tenant: str, id: str) -> str:
    """The DICOMweb path of the study or series the id names, from the catalog."""
    if id.startswith("stu_"):
        study = client.catalog.GetStudy(catalog_pb2.GetStudyRequest(tenant=tenant, id=id)).study
        if study.values_withheld or not study.study_instance_uid:
            raise _withheld()
        return "studies/" + urllib.parse.quote(study.study_instance_uid, safe="")
    if id.startswith("ser_"):
        series = client.catalog.GetSeries(catalog_pb2.GetSeriesRequest(tenant=tenant, id=id)).series
        if series.values_withheld or not series.series_instance_uid:
            raise _withheld()
        study = client.catalog.GetStudy(
            catalog_pb2.GetStudyRequest(tenant=tenant, patient_label=series.patient_label, study_label=series.study_label)
        ).study
        if study.values_withheld or not study.study_instance_uid:
            raise _withheld()
        return "studies/{}/series/{}".format(
            urllib.parse.quote(study.study_instance_uid, safe=""), urllib.parse.quote(series.series_instance_uid, safe="")
        )
    raise ValueError(f"id {id!r} is not a study's (stu_...) or a series' (ser_...) stable id")


def thumbnail(
    client, target: HttpTarget, tenant: str, id: str, media_type: str, viewport: Optional[Tuple[int, int]]
) -> Thumbnail:
    """Fetch the thumbnail; Client.thumbnail says what it does."""
    if media_type not in ("image/jpeg", "image/png"):
        raise ValueError(f"media_type is image/jpeg or image/png, not {media_type!r}")
    path = _path(client, tenant, id)
    query = ""
    if viewport is not None:
        width, height = viewport
        if not all(isinstance(n, int) and not isinstance(n, bool) and n >= 1 for n in (width, height)):
            raise ValueError("viewport takes a width and a height of at least one whole pixel")
        query = "?" + urllib.parse.urlencode({"viewport": f"{width},{height}"})
    url = f"/tenants/{urllib.parse.quote(tenant, safe='')}/dicom-web/{path}/thumbnail{query}"
    headers = {"Accept": media_type, "Accept-Encoding": "identity"}
    if target.key:
        headers["Authorization"] = "Bearer " + target.key
    try:
        conn = target.connect()
        try:
            res = conn.request(url, headers)
            body, size = [], 0
            while True:
                chunk = res.read(65536)
                if not chunk:
                    break
                size += len(chunk)
                if size > _MAX_BYTES:
                    raise Error(grpc.StatusCode.RESOURCE_EXHAUSTED, f"the thumbnail answer is past {_MAX_BYTES} bytes")
                body.append(chunk)
        finally:
            conn.close()
    except OSError as err:
        raise Error(grpc.StatusCode.UNAVAILABLE, f"the thumbnail could not be read: {err}") from err
    data = b"".join(body)
    if res.status != 200:
        raise _refusal(res.status, res.getheader("nopacs-request-id") or "", data)
    return Thumbnail(data, res.getheader("content-type") or media_type)
