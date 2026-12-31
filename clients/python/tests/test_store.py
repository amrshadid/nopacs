# SPDX-License-Identifier: Apache-2.0
"""The store helper against a real server's STOW-RS receiver, and against a stand-in server for the answers a real one rarely gives."""

import hashlib
import http.server
import json
import pathlib
import shutil
import tempfile
import threading
import time

import grpc
import pytest

import nopacs
from conftest import Server
from nopacs import store as store_module
from nopacs.v1 import catalog_pb2

CORPUS = pathlib.Path("/Users/amrshadid/Downloads/go-dicom/.vscode/refrance/pydicom-main/src/pydicom/data/test_files")
FILES = ["CT_small.dcm", "MR_small.dcm", "rtplan.dcm"]
TENANT = "stowing"


@pytest.fixture(scope="module")
def archive(server):
    """An installation of its own with a tenant, a STOW-RS receiver that archives as received, and three keys."""
    if not all((CORPUS / f).exists() for f in FILES):
        pytest.skip("the public corpus files are not at " + str(CORPUS))
    work = pathlib.Path(tempfile.mkdtemp(prefix="nopacs-st."))
    srv = Server(server.binary, work)
    roots = work / "roots"
    roots.mkdir()
    cli = srv.cli
    cli("setting", "set", "storage.directory-roots", f"fast={roots}")
    cli("setting", "set", "receiver.allow-as-received", "true")
    # The default reserve (10% free) would turn every store away as "nearly full" on a disk that is 90% used, and the client would wait out the 503s.
    cli("setting", "set", "storage.reserve", "1%")
    cli("tenant", "create", TENANT)
    cli("tenant", "create", "bare")
    cli("storage", "add", TENANT, "main", "--type", "dir", "--root", "fast")
    writer = srv.make_key("uploader")
    reader = srv.make_key("viewer")
    listed_reader = srv.make_key("viewer2")
    cli("grant", "set", writer.split("_")[1], "--role", "writer", "--tenant", TENANT)
    cli("grant", "set", reader.split("_")[1], "--role", "reader", "--tenant", TENANT)
    cli("grant", "set", listed_reader.split("_")[1], "--role", "reader", "--tenant", TENANT)
    cli("grant", "set", writer.split("_")[1], "--role", "writer", "--tenant", "bare")
    cli("receiver", "create", TENANT, "web", "--type", "stow", "--storage", "main", "--as-received",
        "--allow-key", writer.split("_")[1], "--allow-key", listed_reader.split("_")[1], "--quiet-period", "5s", "--enabled")
    srv.writer, srv.reader, srv.listed_reader = writer, reader, listed_reader
    srv.roots = roots
    # The server picks up a new receiver a moment after it is created: a body that is not DICOM stores nothing and shows when the receiver takes the key.
    with client_of(srv, writer) as probe:
        for _ in range(100):
            try:
                probe.store(TENANT, [b"ready?"])
                break
            except nopacs.Error as err:
                if err.code != grpc.StatusCode.PERMISSION_DENIED:
                    raise
                time.sleep(0.1)
        else:
            raise RuntimeError("the receiver did not take the key in 10 seconds")
    try:
        yield srv
    finally:
        srv.stop()
        shutil.rmtree(work, ignore_errors=True)


def client_of(srv, key):
    return nopacs.Client(f"127.0.0.1:{srv.port}", key, tls=False)


def uids_of(names):
    pydicom = pytest.importorskip("pydicom")
    return {pydicom.dcmread(CORPUS / n, stop_before_pixels=True).SOPInstanceUID for n in names}


def test_files_are_stored_and_read_back_byte_for_byte(archive):
    """Each file sent, by path and from memory, is answered stored with its SOP Instance UID, and the archive returns the same bytes."""
    uids = uids_of(FILES)
    with client_of(archive, archive.writer) as writer:
        result = writer.store(TENANT, [CORPUS / FILES[0], str(CORPUS / FILES[1]), (CORPUS / FILES[2]).read_bytes()])
    assert result.stored_count == 3 and result.refused_count == 0 and result.unlisted == 0
    assert result.requests == 1
    assert {s.sop_instance_uid for s in result.stored} == uids
    assert all(s.sop_class_uid and s.warning_reason == 0 and s.warning == "" for s in result.stored)

    # The reception archives after its quiet period; then every file is in the catalog.
    with client_of(archive, archive.reader) as admin:
        for _ in range(300):
            patients = list(admin.pages(admin.catalog.ListPatients, catalog_pb2.ListPatientsRequest(tenant=TENANT), "patients"))
            if sum(p.instance_count for p in patients) == len(FILES):
                break
            time.sleep(0.1)
        else:
            raise AssertionError("the files were not archived in 30 seconds")
        out = pathlib.Path(tempfile.mkdtemp(prefix="nopacs-st-out."))
        try:
            got = []
            for p in patients:
                done = admin.download(TENANT, p.label, out / p.label)
                got += [f.path.read_bytes() for f in done.files]
        finally:
            shutil.rmtree(out, ignore_errors=True)
    assert sorted(hashlib.sha256(b).hexdigest() for b in got) == sorted(
        hashlib.sha256((CORPUS / f).read_bytes()).hexdigest() for f in FILES
    )


def test_a_file_that_is_not_dicom_is_refused_with_its_reason_in_words(archive):
    """A body the server cannot read as Part 10 is not stored; the result carries Failure Reason C000H with its number and words."""
    with client_of(archive, archive.writer) as writer:
        result = writer.store(TENANT, [b"this is not a dicom file" * 40])
    assert result.stored_count == 0 and result.refused_count == 1 and result.unlisted == 0
    assert result.refused[0].reason == 0xC000
    assert result.refused[0].reason_text == "the server cannot understand it as a DICOM file (C000H)"


def test_a_key_the_receiver_does_not_list_is_refused_with_its_code(archive):
    """A key that holds a grant but is not on the receiver's list raises PERMISSION_DENIED, and nothing is stored."""
    with client_of(archive, archive.reader) as reader:
        with pytest.raises(nopacs.Error) as caught:
            reader.store(TENANT, [CORPUS / FILES[0]])
    assert caught.value.code == grpc.StatusCode.PERMISSION_DENIED
    assert caught.value.message
    assert archive.writer not in caught.value.message and archive.reader not in str(caught.value)


def test_a_tenant_without_a_stow_receiver_is_refused(archive):
    """A tenant with no STOW-RS receiver answers an error with the server's code, not a result."""
    with client_of(archive, archive.writer) as writer:
        with pytest.raises(nopacs.Error) as caught:
            writer.store("bare", [CORPUS / FILES[0]])
    assert caught.value.code == grpc.StatusCode.PERMISSION_DENIED
    assert "no stow receiver of the tenant takes requests from this key" in caught.value.message


def test_requests_are_split_by_the_part_bound(archive):
    """With a bound of one part, three files go in three requests; copies already archived come back refused as duplicates or stored again, never lost."""
    with client_of(archive, archive.writer) as writer:
        result = writer.store(TENANT, [CORPUS / f for f in FILES], max_parts=1)
    assert result.requests == 3
    assert result.stored_count + result.refused_count == 3 and result.unlisted == 0
    assert {x.sop_instance_uid for x in result.stored + result.refused} == uids_of(FILES)


def test_a_file_over_the_byte_bound_goes_alone(archive):
    """With a byte bound below every file's size, each file is its own request."""
    with client_of(archive, archive.writer) as writer:
        result = writer.store(TENANT, [CORPUS / f for f in FILES[:2]], max_bytes=10)
    assert result.requests == 2


def test_an_empty_or_missing_file_is_refused_before_anything_is_sent(archive):
    """The local checks raise the client's error with a code."""
    with client_of(archive, archive.writer) as writer:
        with pytest.raises(nopacs.Error) as caught:
            writer.store(TENANT, [b""])
        assert caught.value.code == grpc.StatusCode.INVALID_ARGUMENT
        with pytest.raises(nopacs.Error) as caught:
            writer.store(TENANT, ["/nonexistent/nope.dcm"])
        assert caught.value.code == grpc.StatusCode.NOT_FOUND
        with pytest.raises(ValueError):
            writer.store(TENANT, [], max_parts=0)


def test_a_study_is_stored_under_the_labels_given_and_never_relabeled(archive):
    """Labels given with the files of one study name it in the archive, whatever the naming rule makes; a receiver that takes none, and other
    labels for the study, refuse the request with the server's code and words, and keep none of its files."""
    tenant, file, study = "labeled", CORPUS / FILES[0], "1.3.6.1.4.1.5962.1.2.1.20040119072730.12322"
    cli, key_id = archive.cli, archive.writer.split("_")[1]
    cli("tenant", "create", tenant)
    cli("storage", "add", tenant, "main", "--type", "dir", "--root", "fast")
    cli("grant", "set", key_id, "--role", "writer", "--tenant", tenant)
    cli("receiver", "create", tenant, "web", "--type", "stow", "--storage", "main", "--as-received", "--allow-key", key_id, "--quiet-period", "5s", "--enabled")
    given = {"study_instance_uid": study, "patient_label": "P-001", "study_label": "V1"}
    with client_of(archive, archive.writer) as writer:

        def refusal(until, **labels):
            """The first refusal that is not of the wait for the receiver's change."""
            for _ in range(100):
                try:
                    result = writer.store(tenant, [file], **labels)
                except nopacs.Error as err:
                    if err.code != grpc.StatusCode.PERMISSION_DENIED and until in err.message:
                        return err
                else:
                    raise AssertionError(f"the store was not refused: {result}")
                time.sleep(0.1)
            raise AssertionError(f"no refusal says {until!r}")

        assert refusal("accept_given_labels", **given).code == grpc.StatusCode.ABORTED
        cli("receiver", "update", tenant, "web", "--accept-given-labels")
        for _ in range(100):
            try:
                result = writer.store(tenant, [file], **given)
                break
            except nopacs.Error:
                time.sleep(0.1)
        assert result.stored_count == 1 and result.refused_count == 0
        assert [r.archived for r in writer.follow_store(result, timeout=60)] == [1]
        filed = writer.catalog.ListStudies(catalog_pb2.ListStudiesRequest(tenant=tenant, patient_label="P-001")).studies
        assert [s.label for s in filed] == ["V1"]
        err = refusal("other labels", study_instance_uid=study, patient_label="P-001", study_label="V2")
        assert err.code == grpc.StatusCode.ALREADY_EXISTS and "V2" not in err.message and "V1" not in err.message
        assert writer.store(tenant, [file], study_instance_uid=study, patient_label="P-001").stored_count == 1


def test_labels_without_what_they_need_are_refused_before_anything_is_sent(stand_in):
    """A label with no study or no patient's, an empty one and a study that is no UID raise ValueError with nothing sent; given ones are percent-encoded headers of every request into the study."""
    target = nopacs.export.HttpTarget.of(f"127.0.0.1:{stand_in.server_address[1]}", "nopacs_a_b", False, None, 10.0)
    for bad in (
        {"patient_label": "P"},
        {"study_instance_uid": "1.2", "study_label": "V"},
        {"study_instance_uid": "1.2", "patient_label": ""},
        {"study_instance_uid": "1.2", "patient_label": "P", "study_label": ""},
        {"study_instance_uid": "1.2/../3"},
    ):
        with pytest.raises(ValueError):
            store_module.store(target, "t1", [b"AAAA"], **bad)
    assert _Stow.seen == []
    took = {"Nopacs-Labels": "accepted"}
    _Stow.script = [(200, took, _account(["1.2.3"], [])), (200, took, _account(["1.2.4"], []))]
    store_module.store(target, "t1", [b"AAAA", b"BBBB"], max_parts=1, study_instance_uid="1.2", patient_label="P 1/é", study_label="V1")
    assert [s[0] for s in _Stow.seen] == ["/tenants/t1/dicom-web/studies/1.2"] * 2
    assert _Stow.labels == [("P%201%2F%C3%A9", "V1")] * 2


def test_labels_the_server_did_not_take_end_the_store_at_the_first_request(stand_in):
    """An answer that stored files and does not say the labels were taken, as an older server's or one behind a proxy that drops the headers,
    raises FAILED_PRECONDITION that says where the files may be, and no second request goes; the same answer without labels, and a refusal of every file with them, are results."""
    target = nopacs.export.HttpTarget.of(f"127.0.0.1:{stand_in.server_address[1]}", "nopacs_a_b", False, None, 10.0)
    given = {"study_instance_uid": "1.2", "patient_label": "P-001"}
    for status, account in ((200, _account(["1.2.3"], [])), (202, _account(["1.2.3"], [("1.2.4", 0xA700)])), (200, b"")):
        _Stow.seen, _Stow.script = [], [(status, {}, account)] * 2
        with pytest.raises(nopacs.Error) as raised:
            store_module.store(target, "t1", [b"AAAA", b"BBBB"], max_parts=1, **given)
        assert raised.value.code == grpc.StatusCode.FAILED_PRECONDITION and "naming rule's labels" in raised.value.message
        assert "P-001" not in raised.value.message and len(_Stow.seen) == 1
    _Stow.script = [(200, {}, _account(["1.2.3"], [])), (409, {}, _account([], [("1.2.4", 0xA900)]))]
    assert store_module.store(target, "t1", [b"AAAA"]).stored_count == 1
    assert store_module.store(target, "t1", [b"AAAA"], **given).refused_count == 1


# The answer a STOW-RS service gives (PS3.18 10.5.3): Referenced SOP Sequence for the kept instances and Failed SOP Sequence for the others.
def _account(stored, failed):
    answer = {}
    if stored:
        answer["00081199"] = {"vr": "SQ", "Value": [
            {"00081150": {"vr": "UI", "Value": ["1.2.840.10008.5.1.4.1.1.2"]}, "00081155": {"vr": "UI", "Value": [u]}} for u in stored]}
    if failed:
        answer["00081198"] = {"vr": "SQ", "Value": [
            {"00081150": {"vr": "UI", "Value": ["1.2.840.10008.5.1.4.1.1.2"]}, "00081155": {"vr": "UI", "Value": [u]},
             "00081197": {"vr": "US", "Value": [reason]}} for u, reason in failed]}
    return json.dumps(answer).encode()


class _Stow(http.server.BaseHTTPRequestHandler):
    """A stand-in service: the first requests answer 429 or 503 with a Retry-After, then the next 202 with an account."""

    seen: list = []
    script: list = []
    labels: list = []

    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        type(self).seen.append((self.path, self.headers["Content-Type"], self.headers["Authorization"], body))
        type(self).labels.append((self.headers["Nopacs-Patient-Label"], self.headers["Nopacs-Study-Label"]))
        status, headers, answer = type(self).script.pop(0)
        self.send_response(status)
        for k, v in headers.items():
            self.send_header(k, v)
        self.send_header("Content-Length", str(len(answer)))
        self.end_headers()
        self.wfile.write(answer)

    def log_message(self, *args):
        pass


@pytest.fixture
def stand_in():
    _Stow.seen, _Stow.script, _Stow.labels = [], [], []
    httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0), _Stow)
    thread = threading.Thread(target=httpd.serve_forever, daemon=True)
    thread.start()
    yield httpd
    httpd.shutdown()
    httpd.server_close()
    thread.join(timeout=10)


def test_a_busy_server_is_waited_out_by_its_retry_after_and_the_account_is_read(stand_in):
    """A 429 and a 503 with Retry-After are waited out (the waits asked for, none longer) and the same request is sent again; the 202's account gives the stored and the refused."""
    _Stow.script = [
        (429, {"Retry-After": "7"}, b"slow down"),
        (503, {"Retry-After": "0"}, b""),
        (202, {"Content-Type": "application/dicom+json"}, _account(["1.2.3"], [("1.2.4", 0xA700), ("1.2.5", 0x0111)])),
    ]
    waits = []
    target = nopacs.export.HttpTarget.of(f"127.0.0.1:{stand_in.server_address[1]}", "nopacs_a_b", False, None, 10.0)
    result = store_module.store(target, "t1", [b"AAAA", b"BBBB", b"CCCC"], sleep=waits.append)
    assert waits == [7.0, 0.0]
    assert len(_Stow.seen) == 3 and len({s[3] for s in _Stow.seen}) >= 1
    path, content_type, auth, body = _Stow.seen[-1]
    assert path == "/tenants/t1/dicom-web/studies"
    assert content_type.startswith('multipart/related; type="application/dicom"; boundary=')
    assert auth == "Bearer nopacs_a_b"
    boundary = content_type.split("boundary=")[1]
    assert body.count(b"Content-Type: application/dicom") == 3
    assert body.startswith(f"--{boundary}\r\n".encode()) and body.endswith(f"\r\n--{boundary}--\r\n".encode())
    assert [s.sop_instance_uid for s in result.stored] == ["1.2.3"]
    assert [(r.sop_instance_uid, r.reason) for r in result.refused] == [("1.2.4", 0xA700), ("1.2.5", 0x0111)]
    assert "(A700H)" in result.refused[0].reason_text and "duplicate" in result.refused[1].reason_text
    assert result.unlisted == 0 and result.stored_count == 1 and result.refused_count == 2


def test_an_instance_a_rule_drops_is_listed_apart_and_not_sent_again(stand_in):
    """D001H is neither stored, refused nor unlisted, also when every file of a request is dropped (409), and the request is sent once."""
    target = nopacs.export.HttpTarget.of(f"127.0.0.1:{stand_in.server_address[1]}", "nopacs_a_b", False, None, 10.0)
    for status, stored, failed in ((202, ["1.2.3"], [("1.2.4", 0xD001), ("1.2.5", 0xC000)]), (409, [], [("1.2.4", 0xD001)])):
        _Stow.seen, _Stow.script = [], [(status, {}, _account(stored, failed))]
        result = store_module.store(target, "t1", [b"AAAA"] * (len(stored) + len(failed)))
        assert [(d.sop_instance_uid, d.reason) for d in result.dropped] == [("1.2.4", 0xD001)] and result.dropped_count == 1
        assert result.dropped[0].reason_text.startswith("dropped by a rule of the receiver") and "(D001H)" in result.dropped[0].reason_text
        assert (result.stored_count, result.refused_count, result.unlisted) == (len(stored), len(failed) - 1, 0)
        assert len(_Stow.seen) == 1


def test_a_server_that_stays_busy_ends_the_call_with_an_error(stand_in):
    """After max_waits waits the call raises RESOURCE_EXHAUSTED instead of waiting forever."""
    _Stow.script = [(429, {"Retry-After": "1"}, b"")] * 3
    target = nopacs.export.HttpTarget.of(f"127.0.0.1:{stand_in.server_address[1]}", "nopacs_a_b", False, None, 10.0)
    waits = []
    with pytest.raises(nopacs.Error) as caught:
        store_module.store(target, "t1", [b"AAAA"], max_waits=2, sleep=waits.append)
    assert caught.value.code == grpc.StatusCode.RESOURCE_EXHAUSTED
    assert waits == [1.0, 1.0]


@pytest.mark.parametrize(
    "headers,body,token",
    [
        ({"Nopacs-Refusal-Reason": "storage_nearly_full"}, b"the archive's storage is below its free-space reserve; free space or raise the reserve, then send again\n", "storage_nearly_full"),
        ({"Nopacs-Refusal-Reason": "incoming_nearly_full"}, b"the incoming area is below its free-space reserve; free space or raise the reserve, then send again\n", "incoming_nearly_full"),
        # An older server sends no header: its words say the same.
        ({}, b"the archive's storage is below its free-space reserve; free space or raise the reserve, then send again\n", "storage_nearly_full"),
    ],
)
def test_a_disk_below_its_reserve_stops_the_call_with_a_typed_error(stand_in, headers, body, token):
    """A 503 for a disk below its reserve raises StorageFullError at once, with no wait and no second request."""
    _Stow.script = [(503, {"Retry-After": "60", **headers}, body)] * 3
    target = nopacs.export.HttpTarget.of(f"127.0.0.1:{stand_in.server_address[1]}", "nopacs_a_b", False, None, 10.0)
    waits = []
    with pytest.raises(nopacs.StorageFullError) as caught:
        store_module.store(target, "t1", [b"AAAA"], sleep=waits.append)
    assert waits == [] and len(_Stow.seen) == 1
    assert caught.value.refusal_reason == token
    assert caught.value.code == grpc.StatusCode.RESOURCE_EXHAUSTED
    assert "below its free-space reserve; free space or raise the reserve, then retry" in caught.value.message


def test_a_rebuild_or_a_switch_is_still_waited_out(stand_in):
    """A 503 for a rebuild, a switch or a limit is transient: it is waited out as before."""
    _Stow.script = [
        (503, {"Retry-After": "3", "Nopacs-Refusal-Reason": "rebuilding"}, b"the catalog is being rebuilt; send again later\n"),
        (503, {"Retry-After": "4", "Nopacs-Refusal-Reason": "switching"}, b"the storage is switching to its replica; send again later\n"),
        (202, {"Content-Type": "application/dicom+json"}, _account(["1.2.3"], [])),
    ]
    waits = []
    target = nopacs.export.HttpTarget.of(f"127.0.0.1:{stand_in.server_address[1]}", "nopacs_a_b", False, None, 10.0)
    result = store_module.store(target, "t1", [b"AAAA"], sleep=waits.append)
    assert waits == [3.0, 4.0] and result.stored_count == 1


def test_each_wait_names_its_reason_to_the_callback(stand_in):
    """on_wait gets the reason and the seconds of every wait; a 429 and a 503 with no reason header are "busy"."""
    _Stow.script = [
        (503, {"Retry-After": "3", "Nopacs-Refusal-Reason": "rebuilding"}, b""),
        (429, {"Retry-After": "2"}, b""),
        (202, {"Content-Type": "application/dicom+json"}, _account(["1.2.3"], [])),
    ]
    told, waits = [], []
    target = nopacs.export.HttpTarget.of(f"127.0.0.1:{stand_in.server_address[1]}", "nopacs_a_b", False, None, 10.0)
    result = store_module.store(target, "t1", [b"AAAA"], sleep=waits.append, on_wait=lambda r, s: told.append((r, s)))
    assert told == [("rebuilding", 3.0), ("busy", 2.0)] and waits == [3.0, 2.0] and result.stored_count == 1


def test_with_no_callback_one_warning_per_call_names_the_reason(stand_in, caplog):
    """Without on_wait a call that waits twice logs one warning, naming the reason of the first wait; a call that never waits logs none."""
    _Stow.script = [
        (503, {"Retry-After": "0", "Nopacs-Refusal-Reason": "switching"}, b""),
        (503, {"Retry-After": "0", "Nopacs-Refusal-Reason": "switching"}, b""),
        (202, {"Content-Type": "application/dicom+json"}, _account(["1.2.3"], [])),
    ]
    target = nopacs.export.HttpTarget.of(f"127.0.0.1:{stand_in.server_address[1]}", "nopacs_a_b", False, None, 10.0)
    with caplog.at_level("WARNING", logger="nopacs"):
        store_module.store(target, "t1", [b"AAAA"], sleep=lambda s: None)
    warnings = [r.getMessage() for r in caplog.records if r.name == "nopacs"]
    assert len(warnings) == 1 and "switching" in warnings[0]


def test_a_disk_below_its_reserve_never_calls_the_wait_callback(stand_in):
    """A nearly-full 503 raises at once: nothing is waited for, so on_wait is not called."""
    _Stow.script = [(503, {"Nopacs-Refusal-Reason": "storage_nearly_full"}, b"")]
    target = nopacs.export.HttpTarget.of(f"127.0.0.1:{stand_in.server_address[1]}", "nopacs_a_b", False, None, 10.0)
    told = []
    with pytest.raises(nopacs.StorageFullError):
        store_module.store(target, "t1", [b"AAAA"], on_wait=lambda r, s: told.append(r))
    assert told == []


def test_an_exception_from_the_wait_callback_ends_the_call(stand_in):
    """What on_wait raises reaches the caller, and the request waited for is not sent again."""
    _Stow.script = [(503, {"Retry-After": "0", "Nopacs-Refusal-Reason": "rebuilding"}, b"")]
    target = nopacs.export.HttpTarget.of(f"127.0.0.1:{stand_in.server_address[1]}", "nopacs_a_b", False, None, 10.0)

    def stop(reason, seconds):
        raise RuntimeError("stop " + reason)

    with pytest.raises(RuntimeError, match="stop rebuilding"):
        store_module.store(target, "t1", [b"AAAA"], sleep=lambda s: None, on_wait=stop)
    assert len(_Stow.seen) == 1


def test_a_refusal_with_a_body_carries_the_servers_words_and_never_the_key(stand_in):
    """A 403 with a plain-text body raises PERMISSION_DENIED with the body's words, one line, and not the key."""
    _Stow.script = [(403, {}, b"the key is not\nlisted by a receiver")]
    target = nopacs.export.HttpTarget.of(f"127.0.0.1:{stand_in.server_address[1]}", "nopacs_secretid_secretvalue", False, None, 10.0)
    with pytest.raises(nopacs.Error) as caught:
        store_module.store(target, "t1", [b"AAAA"])
    assert caught.value.code == grpc.StatusCode.PERMISSION_DENIED
    assert "the key is not listed by a receiver" in caught.value.message
    assert "secretvalue" not in str(caught.value)


def test_failure_words_name_the_standard_reasons():
    """The numbers of PS3.18 Table I.2-2 come out in words with their hexadecimal form."""
    assert store_module.failure_words(0x0110) == "processing failure (0110H)"
    assert store_module.failure_words(0xC122).startswith("transfer syntax not supported")
    assert store_module.failure_words(0xA701).endswith("(A701H)") and "out of resources" in store_module.failure_words(0xA701)
    assert store_module.failure_words(0xC001).startswith("the server cannot understand")
