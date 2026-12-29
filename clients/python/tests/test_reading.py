# SPDX-License-Identifier: Apache-2.0
"""The catalog, metadata and data services against a real server holding a real study."""

import hashlib
import json

import pytest

import nopacs
from archive import STUDY, TENANT, Archive, CORPUS
from nopacs.v1 import catalog_pb2, data_pb2, metadata_pb2


@pytest.fixture(scope="module")
def archive(server):
    """The study, sent to a server of its own and archived."""
    a = Archive(server.binary)
    yield a
    a.close()


@pytest.fixture
def reader(archive):
    """A client holding the installation admin key, which may read the tenant."""
    with nopacs.Client(f"127.0.0.1:{archive.server.port}", archive.server.key, tls=False) as c:
        archive.wait_archived(c)
        yield c


def series_of(reader):
    """Walk the catalog from the patient to each series: (patient, study, series) messages."""
    out = []
    for sub in reader.pages(reader.catalog.ListPatients, catalog_pb2.ListPatientsRequest(tenant=TENANT), "patients"):
        for ses in reader.pages(reader.catalog.ListStudies, catalog_pb2.ListStudiesRequest(tenant=TENANT, patient_label=sub.label), "studies"):
            for series in reader.pages(reader.catalog.ListSeries, catalog_pb2.ListSeriesRequest(
                    tenant=TENANT, patient_label=sub.label, study_label=ses.label), "series"):
                out.append((sub, ses, series))
    return out


def test_the_catalog_lists_the_study_as_patient_study_series(reader):
    """One patient, one study, two series with the instance counts the study has."""
    walked = series_of(reader)
    assert sorted(series.instance_count for _, _, series in walked) == [1, 2]
    sub, ses, _ = walked[0]
    assert sub.study_count == 1 and sub.instance_count == 3
    assert ses.series_count == 2 and "CT" in ses.modalities
    page = reader.catalog.ListPatients(catalog_pb2.ListPatientsRequest(tenant=TENANT, page_size=1))
    assert len(page.patients) == 1 and page.next_page_token == ""
    assert not page.HasField("total_count") or page.total_count == 1
    for _, _, series in walked:
        assert series.modality == "CT" and len(series.manifest_sha256) == 64


def test_series_metadata_is_dicom_json_that_pydicom_agrees_with(reader):
    """Each instance's header names the SOP Instance UID and modality its file holds."""
    pydicom = pytest.importorskip("pydicom")
    uids = {pydicom.dcmread(CORPUS / f, stop_before_pixels=True).SOPInstanceUID for f in STUDY}
    seen = set()
    for sub, ses, series in series_of(reader):
        res = reader.metadata.GetSeriesMetadata(metadata_pb2.GetSeriesMetadataRequest(
            tenant=TENANT, patient_label=sub.label, study_label=ses.label, series_label=series.label))
        assert res.manifest_sha256 == series.manifest_sha256
        assert len(res.instances) == series.instance_count
        for inst in res.instances:
            header = json.loads(inst.dicom_json)
            assert header["00080060"]["Value"] == ["CT"]
            assert header["00080018"]["Value"][0] == inst.sop_instance_uid
            seen.add(inst.sop_instance_uid)
    assert seen == uids


def collect(stream):
    """Read a ReadFiles stream into [(announcement, bytes)] and the series markers."""
    files, markers, cur, chunks = [], [], None, []
    for msg in stream:
        part = msg.WhichOneof("part")
        if part == "series":
            markers.append(msg.series)
        elif part == "file":
            if cur is not None:
                files.append((cur, b"".join(chunks)))
            cur, chunks = msg.file, []
        else:
            assert msg.chunk.offset == sum(len(c) for c in chunks)
            chunks.append(msg.chunk.data)
    if cur is not None:
        files.append((cur, b"".join(chunks)))
    return files, markers


def test_read_files_streams_the_archived_bytes_checked_by_their_checksums(reader, archive):
    """Every file's SHA-256 is the announced one and the one of the file on the storage."""
    sub, _, _ = series_of(reader)[0]
    files, markers = collect(reader.data.ReadFiles(data_pb2.ReadFilesRequest(tenant=TENANT, patient_label=sub.label)))
    assert len(files) == len(STUDY) and len(markers) == 2
    got = []
    for ann, body in files:
        assert len(body) == ann.length
        assert hashlib.sha256(body).hexdigest() == ann.sha256
        got.append(ann.sha256)
    # What the server streamed is what lies in the directory storage.
    on_disk = sorted(hashlib.sha256(f.read_bytes()).hexdigest() for f in archive.stored.rglob("*.dcm"))
    assert sorted(got) == on_disk
    assert {m.manifest_sha256 for m in markers} == {series.manifest_sha256 for _, _, series in series_of(reader)}


def test_streamed_files_are_the_instances_that_were_sent(reader):
    """pydicom reads each streamed file, and its pixels are those of the file sent."""
    pydicom = pytest.importorskip("pydicom")
    import io

    sent = {}
    for f in STUDY:
        ds = pydicom.dcmread(CORPUS / f)
        sent[ds.SOPInstanceUID] = bytes(ds.PixelData)
    sub, _, _ = series_of(reader)[0]
    files, _ = collect(reader.data.ReadFiles(data_pb2.ReadFilesRequest(tenant=TENANT, patient_label=sub.label)))
    got = {}
    for _, body in files:
        ds = pydicom.dcmread(io.BytesIO(body))
        got[ds.SOPInstanceUID] = bytes(ds.PixelData)
    assert got == sent


def test_a_stream_resumes_after_the_last_whole_instance_and_announces_alone(reader):
    """start_after continues where a stream stopped; announce_only sends no bytes."""
    sub, _, _ = series_of(reader)[0]
    everything, _ = collect(reader.data.ReadFiles(data_pb2.ReadFilesRequest(tenant=TENANT, patient_label=sub.label)))
    first = everything[0][0]
    rest, _ = collect(reader.data.ReadFiles(data_pb2.ReadFilesRequest(
        tenant=TENANT, patient_label=sub.label,
        start_after=data_pb2.ReadPosition(study_label=first.study_label, series_label=first.series_label, instance_id=first.instance_id))))
    assert [a.instance_id for a, _ in rest] == [a.instance_id for a, _ in everything[1:]]
    only = list(reader.data.ReadFiles(data_pb2.ReadFilesRequest(tenant=TENANT, patient_label=sub.label, announce_only=True)))
    assert all(m.WhichOneof("part") != "chunk" for m in only)
    assert sum(m.WhichOneof("part") == "file" for m in only) == len(STUDY)


def test_a_download_link_fetches_the_instance_without_a_key(reader):
    """Each link, fetched by urllib with no key, gives the bytes of its SHA-256 as an attachment; one past its end is refused."""
    import datetime
    import time
    import urllib.error
    import urllib.request

    made = 0
    for sub, ses, series in series_of(reader):
        links = reader.make_links(TENANT, sub.label, ses.label, series.label)
        assert len(links) == series.instance_count
        for link in links:
            assert link.url.startswith(f"http://127.0.0.1:{reader._http_args[0].rsplit(':', 1)[1]}/tenants/")
            assert "redacted" in repr(link) and "link=" not in repr(link)
            with urllib.request.urlopen(link.url) as res:
                body = res.read()
                assert res.headers["Content-Disposition"] == f'attachment; filename="{link.instance_id}.dcm"'
            assert hashlib.sha256(body).hexdigest() == link.sha256 and len(body) == link.length
            made += 1
    assert made == len(STUDY)
    sub, ses, series = series_of(reader)[0]
    short = reader.make_links(TENANT, sub.label, ses.label, series.label, lifetime=datetime.timedelta(seconds=1))[0]
    time.sleep(2)
    with pytest.raises(urllib.error.HTTPError) as caught:
        urllib.request.urlopen(short.url)
    assert caught.value.code == 401


def test_a_series_that_does_not_exist_is_not_found(reader):
    """The error is a nopacs.Error with NOT_FOUND."""
    import grpc

    with pytest.raises(nopacs.Error) as caught:
        reader.catalog.GetSeries(catalog_pb2.GetSeriesRequest(tenant=TENANT, patient_label="nope", study_label="nope", series_label="nope"))
    assert caught.value.code == grpc.StatusCode.NOT_FOUND


def test_a_thumbnail_is_fetched_by_stable_id(reader):
    """A study's and a series' thumbnail by stable id, as JPEG and as PNG fitted
    into a viewport; an id of another level is a ValueError, and a series id no
    series has is NOT_FOUND."""
    import struct

    import grpc

    _, ses, series = series_of(reader)[0]
    assert ses.id.startswith("stu_") and series.id.startswith("ser_")
    jpeg = reader.thumbnail(TENANT, ses.id)
    assert jpeg.media_type == "image/jpeg" and jpeg.data[:3] == b"\xff\xd8\xff"
    png = reader.thumbnail(TENANT, series.id, media_type="image/png", viewport=(4, 4))
    assert png.media_type == "image/png" and png.data[1:4] == b"PNG"
    # The PNG header's width and height, after the IHDR tag: fitted within 4,
    # which the stored images are larger than.
    width, height = struct.unpack(">II", png.data[16:24])
    assert max(width, height) <= 4
    with pytest.raises(ValueError):
        reader.thumbnail(TENANT, "pat_aaaaaaaaaaaaaaaa")
    with pytest.raises(nopacs.Error) as caught:
        # A series id no series has: a study's id under the series prefix.
        reader.thumbnail(TENANT, "ser_" + ses.id[len("stu_"):])
    assert caught.value.code == grpc.StatusCode.NOT_FOUND
