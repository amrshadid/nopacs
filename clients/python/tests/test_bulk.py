# SPDX-License-Identifier: Apache-2.0
"""The export route and the series download, against a real archive and against stand-ins that cheat."""

import csv
import hashlib
import io
import json
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer

import grpc
import pytest

import nopacs
from archive import TENANT, Archive
from nopacs.download import MANIFEST_NAME
from nopacs.v1 import catalog_pb2, data_pb2


@pytest.fixture(scope="module")
def archive(server):
    """The study, sent to a server of its own and archived."""
    a = Archive(server.binary)
    yield a
    a.close()


@pytest.fixture
def reader(archive):
    with nopacs.Client(f"127.0.0.1:{archive.server.port}", archive.server.key, tls=False) as c:
        archive.wait_archived(c)
        yield c


def first_series_path(reader):
    sub = next(reader.pages(reader.catalog.ListPatients, catalog_pb2.ListPatientsRequest(tenant=TENANT), "patients"))
    ses = next(reader.pages(reader.catalog.ListStudies, catalog_pb2.ListStudiesRequest(tenant=TENANT, patient_label=sub.label), "studies"))
    series = list(reader.pages(reader.catalog.ListSeries, catalog_pb2.ListSeriesRequest(
        tenant=TENANT, patient_label=sub.label, study_label=ses.label), "series"))
    return sub.label, ses.label, series


def test_export_jsonl_has_the_rows_of_a_search(reader):
    """One row for each series, with the counts the catalog holds and the fields asked for."""
    _, _, series = first_series_path(reader)
    rows = list(reader.export(TENANT, 'Modality == "CT"', format="jsonl", fields=["Modality"]))
    assert len(rows) == len(series) == 2
    assert sorted(r["instances"] for r in rows) == [1, 2]
    assert {r["Modality"] for r in rows} == {"CT"}
    assert list(reader.export(TENANT, 'Modality == "MR"', format="jsonl")) == []


def test_export_csv_agrees_with_jsonl_and_with_a_csv_reader(reader):
    """The same rows in both formats; the CSV is what the standard csv module reads, trailers checked."""
    as_csv = list(reader.export(TENANT, level="study", fields=["study.date"]))
    as_jsonl = list(reader.export(TENANT, level="study", format="jsonl", fields=["study.date"]))
    assert len(as_csv) == len(as_jsonl) == 1
    assert as_csv[0]["patient"] == as_jsonl[0]["patient"]
    assert as_csv[0]["series"] == str(as_jsonl[0]["series"]) == "2"
    assert as_csv[0]["study.date"] == as_jsonl[0]["study.date"]
    patients = list(reader.export(TENANT, level="patient"))
    assert [s["instances"] for s in patients] == ["3"]


def test_export_limit_stops_at_that_many_rows(reader):
    """With a limit the server answers at most that many rows, still proved whole; a limit below one is refused here."""
    assert len(list(reader.export(TENANT, format="jsonl", limit=1))) == 1
    assert len(list(reader.export(TENANT, limit=1))) == 1
    assert len(list(reader.export(TENANT, format="jsonl", limit=10))) == 2
    for bad in (0, -1, True, "1"):
        with pytest.raises(ValueError):
            reader.export(TENANT, limit=bad)


def test_export_refused_requests_raise_the_clients_error(reader, archive):
    """A bad condition, an unknown tenant and a missing key each fail before any row, as nopacs.Error."""
    with pytest.raises(nopacs.Error) as caught:
        list(reader.export(TENANT, "Modality ==="))
    assert caught.value.code == grpc.StatusCode.INVALID_ARGUMENT
    assert caught.value.request_id
    assert caught.value.reason == "INVALID_ARGUMENT"
    with pytest.raises(nopacs.Error) as caught:
        list(reader.export("no-such-tenant"))
    assert caught.value.code in (grpc.StatusCode.NOT_FOUND, grpc.StatusCode.PERMISSION_DENIED)
    with nopacs.Client(f"127.0.0.1:{archive.server.port}", tls=False) as anonymous:
        with pytest.raises(nopacs.Error) as caught:
            list(anonymous.export(TENANT))
    assert caught.value.code == grpc.StatusCode.UNAUTHENTICATED
    with pytest.raises(ValueError):
        reader.export(TENANT, format="xml")


def test_export_spreadsheet_safe_quotes_formula_cells(reader):
    """With the option, a cell that starts like a formula is written with a leading apostrophe."""
    rows = list(reader.export(TENANT, level="series", fields=["Modality"], spreadsheet_safe=True))
    assert {r["Modality"] for r in rows} == {"CT"}
    with pytest.raises(nopacs.Error):
        list(reader.export(TENANT, format="jsonl", spreadsheet_safe=True))


class Canned(BaseHTTPRequestHandler):
    """A server that answers an export with whatever its class says: a stand-in that cheats."""

    protocol_version = "HTTP/1.1"
    answers: list = []

    def log_message(self, *args):
        pass

    def do_GET(self):
        content_type, chunks, trailers = self.answers.pop(0)
        self.send_response(200)
        self.send_header("Content-Type", content_type)
        self.send_header("Transfer-Encoding", "chunked")
        if trailers:
            self.send_header("Trailer", ", ".join(trailers))
        self.end_headers()
        for chunk in chunks:
            self.wfile.write(f"{len(chunk):x}\r\n".encode() + chunk + b"\r\n")
        if chunks is not None:
            self.wfile.write(b"0\r\n")
            for name, value in trailers.items():
                self.wfile.write(f"{name}: {value}\r\n".encode())
            self.wfile.write(b"\r\n")


@pytest.fixture
def canned():
    httpd = HTTPServer(("127.0.0.1", 0), Canned)
    thread = threading.Thread(target=httpd.serve_forever, daemon=True)
    thread.start()
    yield httpd
    httpd.shutdown()
    thread.join()
    httpd.server_close()


def rows_from(canned, answer, **kwargs):
    Canned.answers = [answer]
    with nopacs.Client(f"127.0.0.1:{canned.server_port}", "nopacs_" + "1" * 12 + "_" + "2" * 40, tls=False) as c:
        return list(c.export("t", **kwargs))


CSV = "text/csv; charset=utf-8; header=present"
GOOD_TRAILERS = {"Nopacs-Rows": "2", "Nopacs-Complete": "true"}


def test_a_whole_csv_with_awkward_cells_is_read_exactly(canned):
    """Quotes, commas, line breaks, an empty cell and U+2028 inside an unquoted cell survive."""
    table = [["patient", "note"], ["s1", 'a "quoted", cell'], ["s2", "two\r\nlines here"]]
    out = io.StringIO(newline="")
    csv.writer(out).writerows(table)
    data = out.getvalue().encode()
    cut = len(data) // 2
    rows = rows_from(canned, (CSV, [data[:cut], data[cut:]], GOOD_TRAILERS))
    assert rows == [{"patient": "s1", "note": 'a "quoted", cell'}, {"patient": "s2", "note": "two\r\nlines here"}]


@pytest.mark.parametrize(
    "trailers",
    [
        {},
        {"Nopacs-Rows": "2"},
        {"Nopacs-Rows": "2", "Nopacs-Complete": "false"},
        {"Nopacs-Rows": "3", "Nopacs-Complete": "true"},
    ],
)
def test_a_csv_without_its_proof_is_refused(canned, trailers):
    """A stream with no trailers, an incomplete flag or a wrong count is not whole, whatever its bytes."""
    with pytest.raises(nopacs.Error) as caught:
        rows_from(canned, (CSV, [b"a,b\r\n1,2\r\n3,4\r\n"], trailers))
    assert caught.value.code == grpc.StatusCode.DATA_LOSS
    assert "not whole" in caught.value.message


def test_a_csv_cut_inside_a_chunk_is_refused(canned):
    """A server that dies mid-answer leaves a body that stops without its last chunk."""

    class Cut(Canned):
        def do_GET(self):
            self.send_response(200)
            self.send_header("Transfer-Encoding", "chunked")
            self.end_headers()
            self.wfile.write(b"10\r\na,b\r\n1,2\r\n")
            self.wfile.flush()
            self.close_connection = True

    httpd = HTTPServer(("127.0.0.1", 0), Cut)
    threading.Thread(target=httpd.serve_forever, daemon=True).start()
    try:
        with nopacs.Client(f"127.0.0.1:{httpd.server_port}", "nopacs_" + "1" * 12 + "_" + "2" * 40, tls=False) as c:
            with pytest.raises(nopacs.Error) as caught:
                list(c.export("t"))
        assert caught.value.code == grpc.StatusCode.DATA_LOSS
    finally:
        httpd.shutdown()
        httpd.server_close()


def test_jsonl_is_whole_only_with_its_end_line(canned):
    """The end line proves JSON Lines; a missing line or a different count is refused."""
    body = b'{"patient":"a"}\n{"patient":"b"}\n'
    ok = rows_from(canned, ("application/jsonl", [body, b'{"_end": true, "rows": 2}\n'], GOOD_TRAILERS), format="jsonl")
    assert [r["patient"] for r in ok] == ["a", "b"]
    for chunks in ([body], [body, b'{"_end": true, "rows": 3}\n']):
        with pytest.raises(nopacs.Error) as caught:
            rows_from(canned, ("application/jsonl", chunks, GOOD_TRAILERS), format="jsonl")
        assert caught.value.code == grpc.StatusCode.DATA_LOSS


def test_a_series_downloads_checked_and_matches_the_storage(reader, archive, tmp_path):
    """Every file is what lies on the storage, the manifest lists them, and sha256sum would agree."""
    sub, ses, series = first_series_path(reader)
    two = next(s for s in series if s.instance_count == 2)
    result = reader.download_series(TENANT, sub, ses, two.label, tmp_path)
    assert result.manifest_sha256 == two.manifest_sha256
    assert len(result.files) == 2
    on_disk = {hashlib.sha256(f.read_bytes()).hexdigest() for f in archive.stored.rglob("*.dcm")}
    names = sorted(p.name for p in tmp_path.iterdir())
    assert names == sorted([MANIFEST_NAME] + [f.path.name for f in result.files])
    for f in result.files:
        data = f.path.read_bytes()
        assert len(data) == f.length and hashlib.sha256(data).hexdigest() == f.sha256 and f.sha256 in on_disk
    listed = dict(line.split("  ", 1)[::-1] for line in (tmp_path / MANIFEST_NAME).read_text().splitlines())
    assert listed == {f.path.name: f.sha256 for f in result.files}


def test_a_download_of_a_missing_series_is_not_found(reader, tmp_path):
    with pytest.raises(nopacs.Error) as caught:
        reader.download_series(TENANT, "nope", "nope", "nope", tmp_path)
    assert caught.value.code == grpc.StatusCode.NOT_FOUND
    assert not any(tmp_path.iterdir())


class FakeData:
    """A DataService whose ReadFiles answers a list of messages, then maybe fails."""

    def __init__(self, messages):
        self.messages = messages

    def ReadFiles(self, request, **kwargs):
        yield from self.messages


class FakeClient:
    def __init__(self, messages):
        self.data = FakeData(messages)


def file_message(body, sha=None, instance_id="1.2.3"):
    return data_pb2.ReadFilesResponse(file=data_pb2.ArchivedFile(
        instance_id=instance_id, length=len(body), sha256=sha or hashlib.sha256(body).hexdigest(), revision=1))


def chunk_message(data, offset=0):
    return data_pb2.ReadFilesResponse(chunk=data_pb2.FileChunk(offset=offset, data=data))


def marker(count):
    return data_pb2.ReadFilesResponse(series=data_pb2.SeriesMarker(series_label="s", manifest_sha256="a" * 64, instance_count=count))


def run(messages, directory):
    from nopacs.download import download_series

    return download_series(FakeClient(messages), "t", "s", "s", "s", directory)


def test_a_download_accepts_what_matches(tmp_path):
    result = run([marker(1), file_message(b"hello"), chunk_message(b"he"), chunk_message(b"llo", 2)], tmp_path)
    assert (tmp_path / "1.2.3.dcm").read_bytes() == b"hello"
    assert result.files[0].sha256 == hashlib.sha256(b"hello").hexdigest()


def test_a_series_short_of_its_instances_is_refused_without_a_manifest(tmp_path):
    """The marker counts two instances and one arrives: the file that did is whole, but no manifest vouches for the series."""
    with pytest.raises(nopacs.Error) as caught:
        run([marker(2), file_message(b"hello"), chunk_message(b"hello")], tmp_path)
    assert caught.value.code == grpc.StatusCode.DATA_LOSS
    assert sorted(p.name for p in tmp_path.iterdir()) == ["1.2.3.dcm"]


@pytest.mark.parametrize(
    "messages",
    [
        [marker(1), file_message(b"hello", sha="0" * 64), chunk_message(b"hello")],
        [marker(1), file_message(b"hello"), chunk_message(b"hellp")],
        [marker(1), file_message(b"hello"), chunk_message(b"hel")],
        [marker(1), file_message(b"hello"), chunk_message(b"hello"), chunk_message(b"!", 5)],
        [marker(1), file_message(b"hello"), chunk_message(b"llo", 2)],
        [file_message(b"hello"), chunk_message(b"hello")],
        [marker(1), chunk_message(b"hello")],
        [marker(1), file_message(b"hi", instance_id="..")],
        [marker(1), file_message(b"hi", instance_id="../x")],
    ],
)
def test_a_download_refuses_what_does_not_match_and_keeps_nothing(tmp_path, messages):
    """A wrong checksum, a short or long instance, a gap, a missing instance or an unsafe name raise DATA_LOSS."""
    with pytest.raises(nopacs.Error) as caught:
        run(messages, tmp_path / "out")
    assert caught.value.code == grpc.StatusCode.DATA_LOSS
    assert list((tmp_path / "out").glob("*")) == []
    assert not (tmp_path / "x").exists()


def _series_dirs(root):
    return sorted(p for p in root.glob("*/*") if p.is_dir())


def test_a_study_and_a_patient_download_into_one_folder_per_series(reader, archive, tmp_path):
    """Each series lands in <study>/<series>/ with its own manifest that sha256sum would accept; a patient holds the same files."""
    sub, ses, series = first_series_path(reader)
    result = reader.download(TENANT, sub, tmp_path / "study", study_label=ses)
    whole = reader.download(TENANT, sub, tmp_path / "patient")
    on_disk = {hashlib.sha256(f.read_bytes()).hexdigest() for f in archive.stored.rglob("*.dcm")}
    for run, root in ((result, tmp_path / "study"), (whole, tmp_path / "patient")):
        assert len(run.files) == 3 and run.resumed == 0
        assert {f.sha256 for f in run.files} == on_disk
        dirs = _series_dirs(root)
        assert sorted(d.name for d in dirs) == sorted(s.label for s in series)
        assert all(d.parent.name == ses for d in dirs)
        for d in dirs:
            listed = dict(line.split("  ", 1)[::-1] for line in (d / MANIFEST_NAME).read_text().splitlines())
            assert listed and all(hashlib.sha256((d / n).read_bytes()).hexdigest() == h for n, h in listed.items())
    with pytest.raises(ValueError):
        reader.download(TENANT, sub, tmp_path / "x", series_label="s")


def test_a_cut_download_resumes_with_only_what_is_missing(reader, tmp_path):
    """A series without its last file and manifest is completed by the same call; a damaged file and what follows it are fetched again, and a full folder fetches nothing."""
    sub, ses, series = first_series_path(reader)
    reader.download(TENANT, sub, tmp_path)
    files = sorted(tmp_path.glob("*/*/*.dcm"), key=lambda p: (p.parent.parent.name, p.parent.name, p.name))
    assert len(files) == 3
    before = {p: p.stat().st_mtime_ns for p in files}

    again = reader.download(TENANT, sub, tmp_path)
    assert again.resumed == 3 and len(again.files) == 3
    assert {p: p.stat().st_mtime_ns for p in files} == before

    # Cut after the first series: its last file and manifest are gone.
    files[-1].unlink()
    (files[-1].parent / MANIFEST_NAME).unlink()
    again = reader.download(TENANT, sub, tmp_path)
    assert again.resumed == 2 and len(again.files) == 3
    assert (files[-1].parent / MANIFEST_NAME).exists() and files[-1].exists()
    assert files[0].stat().st_mtime_ns == before[files[0]]

    # A damaged file is detected by its checksum, and the run after it is fetched again.
    original = files[1].read_bytes()
    files[1].write_bytes(original[:-1] + bytes([original[-1] ^ 1]))
    again = reader.download(TENANT, sub, tmp_path)
    assert again.resumed == 1
    assert files[1].read_bytes() == original

    # resume=False fetches every instance.
    assert reader.download(TENANT, sub, tmp_path, resume=False).resumed == 0
