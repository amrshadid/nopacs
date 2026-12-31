# SPDX-License-Identifier: Apache-2.0
"""follow_store against a real server: the receptions of a store, followed to their ends.

Everything sent is a public corpus file or bytes made from one: no patient data.
"""

import json
import pathlib
import shutil
import tempfile
import time

import grpc
import pytest

import nopacs
from conftest import Server
from nopacs.v1 import quarantine_pb2, reception_pb2

CORPUS = pathlib.Path("/Users/amrshadid/Downloads/go-dicom/.vscode/refrance/pydicom-main/src/pydicom/data/test_files")
FILES = ["CT_small.dcm", "MR_small.dcm", "rtplan.dcm"]
RAW, HIDDEN = "following", "hidden"


def client_of(srv, key):
    return nopacs.Client(f"127.0.0.1:{srv.port}", key, tls=False)


def await_receiver(srv, key, tenant):
    """Wait until the tenant's new receiver takes the key: a body that is not DICOM stores nothing."""
    with client_of(srv, key) as probe:
        for _ in range(100):
            try:
                probe.store(tenant, [b"ready?"])
                return
            except nopacs.Error as err:
                if err.code != grpc.StatusCode.PERMISSION_DENIED:
                    raise
                time.sleep(0.1)
    raise RuntimeError("the receiver did not take the key in 10 seconds")


@pytest.fixture(scope="module")
def archive(server):
    """A tenant with an as-received STOW-RS receiver and one with a de-identifying one, each listing two writer keys."""
    if not all((CORPUS / f).exists() for f in FILES):
        pytest.skip("the public corpus files are not at " + str(CORPUS))
    work = pathlib.Path(tempfile.mkdtemp(prefix="nopacs-fs."))
    srv = Server(server.binary, work)
    try:
        roots = work / "roots"
        roots.mkdir()
        cli = srv.cli
        cli("setting", "set", "storage.directory-roots", f"fast={roots}")
        cli("setting", "set", "receiver.allow-as-received", "true")
        # The default reserve (10% free) would turn every store away as "nearly full" on a disk that is 90% used.
        cli("setting", "set", "storage.reserve", "1%")
        srv.writer, srv.other = srv.make_key("uploader"), srv.make_key("uploader2")
        srv.uploader = srv.make_key("uploader3")
        for tenant in (RAW, HIDDEN):
            cli("tenant", "create", tenant)
            cli("storage", "add", tenant, "main", "--type", "dir", "--root", "fast", "--path", tenant)
            for key in (srv.writer, srv.other):
                cli("grant", "set", key.split("_")[1], "--role", "writer", "--tenant", tenant)
        doc = work / "basic.json"
        doc.write_text(json.dumps({"bases": ["annex-e/basic:2026d"]}))
        cli("grant", "set", srv.key.split("_")[1], "--role", "admin", "--tenant", HIDDEN)
        cli("profile", "create", HIDDEN, "basic", "--document", str(doc), "--note", "the basic profile")
        cli("grant", "set", srv.uploader.split("_")[1], "--role", "uploader", "--tenant", HIDDEN)
        for tenant, how in ((RAW, ["--as-received"]), (HIDDEN, ["--profile", "basic@1", "--allow-key", srv.uploader.split("_")[1]])):
            cli("receiver", "create", tenant, "web", "--type", "stow", "--storage", "main", *how,
                "--allow-key", srv.writer.split("_")[1], "--allow-key", srv.other.split("_")[1],
                "--quiet-period", "5s", "--enabled")
            await_receiver(srv, srv.writer, tenant)
        yield srv
    finally:
        srv.stop()
        shutil.rmtree(work, ignore_errors=True)


def test_each_reception_is_followed_until_it_is_archived_and_a_second_store_counts_duplicates(archive):
    """The receptions of the three studies sent end done with their file archived; the same files again end done as duplicates, in new receptions."""
    with client_of(archive, archive.writer) as writer:
        first = writer.store(RAW, [CORPUS / f for f in FILES])
        assert first.tenant == RAW and first.key_id == archive.writer.split("_")[1]
        assert len(first.study_instance_uids) == 3 and first.since is not None
        done = writer.follow_store(first, timeout=60)
        assert len(done) == 3
        assert {r.study_instance_uid for r in done} == set(first.study_instance_uids)
        assert all(r.step == reception_pb2.RECEPTION_STEP_DONE and r.receiver == "web" and r.reason == "" for r in done)
        assert [(r.received, r.archived, r.duplicate, r.quarantined) for r in done] == [(1, 1, 0, 0)] * 3
        listed = writer.receptions.ListReceptions(
            reception_pb2.ListReceptionsRequest(tenant=RAW, key_id=first.key_id)).receptions
        assert {r.id for r in done} == {r.id for r in listed}

        again = writer.store(RAW, [CORPUS / FILES[0]])
        (dup,) = writer.follow_store(again, timeout=60)
        assert dup.id not in {r.id for r in done}
        assert (dup.step, dup.received, dup.archived, dup.duplicate) == (reception_pb2.RECEPTION_STEP_DONE, 1, 0, 1)


def test_a_receiver_that_deidentifies_is_followed_by_the_keys_own_receptions_only(archive):
    """Its answer names no study, so what keeps another key's reception out is the key's id."""
    with client_of(archive, archive.other) as other, client_of(archive, archive.writer) as writer:
        theirs = other.store(HIDDEN, [CORPUS / FILES[1]])
        mine = writer.store(HIDDEN, [CORPUS / FILES[0]])
        assert mine.study_instance_uids == []
        (got,) = writer.follow_store(mine, timeout=60)
        assert got.step == reception_pb2.RECEPTION_STEP_DONE and got.archived == 1
        (their,) = other.follow_store(theirs, timeout=60)
        assert their.id != got.id


def test_files_held_by_a_reception_are_counted_as_quarantined(archive):
    """A file whose pixels may carry text is taken and then held: its reception ends quarantined,
    and a key that may only store is told the reason and its count."""
    with client_of(archive, archive.uploader) as writer:
        sent = writer.store(HIDDEN, [CORPUS / "examples_rgb_color.dcm"])
        assert sent.stored_count == 1
        (held,) = writer.follow_store(sent, timeout=60)
        assert held.step == reception_pb2.RECEPTION_STEP_QUARANTINED
        assert (held.received, held.archived, held.quarantined) == (1, 0, 1)
        (why,) = held.quarantine_reasons
        assert why.files == 1 and why.reason != quarantine_pb2.QUARANTINE_REASON_UNSPECIFIED
        name = quarantine_pb2.QuarantineReason.Name(why.reason).removeprefix("QUARANTINE_REASON_")
        assert held.reason == f"1 file held: {name} 1"


def test_a_file_sent_twice_in_one_store_does_not_hold_the_follow_open(archive):
    """The server lists both as stored and the reception receives the file once: the follow still ends."""
    with client_of(archive, archive.writer) as writer:
        sent = writer.store(RAW, [CORPUS / FILES[2]] * 2)
        assert sent.stored_count == 2
        got = writer.follow_store(sent, timeout=40)
        assert got and all(r.step == reception_pb2.RECEPTION_STEP_DONE for r in got)


def test_the_time_limit_names_the_receptions_still_open(archive):
    """A limit shorter than the quiet period raises DEADLINE_EXCEEDED with the reception's id, still receiving."""
    with client_of(archive, archive.writer) as writer:
        sent = writer.store(RAW, [CORPUS / FILES[1]])
        with pytest.raises(nopacs.FollowTimeoutError) as caught:
            writer.follow_store(sent, timeout=1.5)
        (open_one,) = caught.value.receptions
        assert caught.value.code == grpc.StatusCode.DEADLINE_EXCEEDED
        assert open_one.step == reception_pb2.RECEPTION_STEP_RECEIVING
        assert open_one.id in caught.value.message
        # The same result follows on to the end.
        assert [r.id for r in writer.follow_store(sent, timeout=60)] == [open_one.id]


def test_a_result_saved_as_json_is_followed_by_a_new_client(archive):
    """What store answered, written as JSON and read back, names the same receptions to a client made afterwards."""
    with client_of(archive, archive.writer) as writer:
        saved = json.dumps(writer.store(RAW, [CORPUS / FILES[0]]).to_dict())
    with client_of(archive, archive.writer) as later:
        (got,) = later.follow_store(nopacs.StoreResult.from_dict(json.loads(saved)), timeout=60)
    assert (got.step, got.received) == (reception_pb2.RECEPTION_STEP_DONE, 1)


def test_the_saved_form_is_the_one_the_typescript_client_writes():
    """One fixture, read by both clients' tests: the names and the time's form are kept both ways."""
    data = json.loads((pathlib.Path(__file__).parent / "saved_store_result.json").read_text())
    result = nopacs.StoreResult.from_dict(data)
    assert (result.tenant, result.key_id, result.study_instance_uids) == ("lab1", "k1", ["2.25.13"])
    assert result.since.isoformat() == "2026-03-04T05:06:07.089000+00:00"
    assert result.stored[0].sop_instance_uid == "2.25.11" and result.refused[0].reason == 0xC000
    assert [d.sop_instance_uid for d in result.dropped] == ["2.25.14"]
    assert result.to_dict() == data
    with pytest.raises(ValueError):
        nopacs.StoreResult.from_dict({"since": 5})


def test_a_result_with_nothing_stored_is_followed_without_a_call(archive):
    """A store that stored nothing has no reception to wait for; one not made by store is refused."""
    with client_of(archive, archive.writer) as writer:
        assert writer.follow_store(writer.store(RAW, [b"not dicom" * 40])) == []
        with pytest.raises(ValueError):
            writer.follow_store(nopacs.StoreResult(unlisted=1))
