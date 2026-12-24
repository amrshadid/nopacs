# SPDX-License-Identifier: Apache-2.0
"""The follow-the-studies example against a real server, through the feeds it loses.

A study is archived with dcmtk's storescu; the example reads the catalog and
follows the tenant's feed while two more arrive; then a study arrives while it
is not following and the catalog is rebuilt, which begins a new history of
the feed, so the cursor it holds is answered EVENT_HISTORY_CHANGED: the
example reads the catalog again and holds exactly what the catalog lists.
Everything is a public corpus file: no patient data.
"""

import sys
import time
import types

import pytest

import grpc
import nopacs
from archive import STUDY, TENANT, Archive
from conftest import REPO
from nopacs.v1 import catalog_pb2

sys.path.insert(0, str(REPO / "clients" / "python" / "examples"))
import follow_studies as example  # noqa: E402


@pytest.fixture(scope="module")
def archive(server):
    """The study, sent to a server of its own and archived."""
    a = Archive(server.binary)
    yield a
    a.close()


def catalog_of(client):
    """What the catalog lists: {(patient label, study label): instances}."""
    request = catalog_pb2.ListStudiesRequest(tenant=TENANT)
    return {(s.patient_label, s.label): s.instance_count for s in client.pages(client.catalog.ListStudies, request, "studies")}


def follow_until(client, mirror, studies, seconds=60):
    """Follow in short streams until the mirror holds `studies` studies; answer the lines it made."""
    lines, end = [], time.time() + seconds
    while len(mirror.studies) < studies:
        assert time.time() < end, f"the mirror holds {len(mirror.studies)} studies after {seconds} seconds, want {studies}"
        lines += list(example.follow_studies(client, TENANT, mirror, deadline=3, streams=1))
    return lines


def test_the_example_follows_the_feed_and_reads_the_catalog_again_when_events_are_lost(archive):
    with nopacs.Client(f"127.0.0.1:{archive.server.port}", archive.server.key, tls=False) as c:
        archive.wait_archived(c)
        mirror = example.Mirror()
        first = list(example.follow_studies(c, TENANT, mirror, deadline=1, streams=1))
        assert first[0] == "read the catalog: 1 studies"
        assert mirror.studies == catalog_of(c) and sum(mirror.studies.values()) == len(STUDY)
        assert mirror.rereads == 0

        # A study settles while the example follows, and is counted once.
        archive.send(["MR_small.dcm"])
        lines = follow_until(c, mirror, 2)
        assert [x for x in lines if x.startswith("settled")], lines
        assert mirror.studies == catalog_of(c), "the mirror holds what the catalog lists"
        assert mirror.rereads == 0, "following the feed reads no catalog again"
        # Following on from the checkpoint delivers nothing twice.
        before = dict(mirror.studies)
        list(example.follow_studies(c, TENANT, mirror, deadline=1, streams=1))
        assert mirror.studies == before

        # A study arrives while the example is not following, and the catalog
        # is rebuilt: the cursor it holds belongs to a history that is gone.
        archive.send(["CT_small.dcm"])
        for _ in range(300):
            if len(catalog_of(c)) == 3:
                break
            time.sleep(0.1)
        assert len(catalog_of(c)) == 3, "the third study was not archived in 30 seconds"
        archive.server.cli("job", "rebuild", TENANT, "--mode", "replace", "--yes", "--wait")
        lines = list(example.follow_studies(c, TENANT, mirror, deadline=2, streams=1))
        assert any(x.startswith("EVENT_HISTORY_CHANGED") for x in lines), lines
        assert mirror.rereads == 1
        assert mirror.studies == catalog_of(c) and len(mirror.studies) == 3, "the mirror holds the study it never saw an event of"


class _Fake:
    """A client made of a feed and a catalog the test writes, with the real follow_events on its feed."""

    def __init__(self, monitor, catalog):
        self.monitor, self.catalog = monitor, catalog

    def follow_events(self, *args, **kwargs):
        return nopacs.follow_events(self, *args, **kwargs)


class _Settled:
    """A feed message that tells a study settled."""

    def __init__(self, reception, patient, study):
        self.event = types.SimpleNamespace(cursor="c-" + reception, study_settled=types.SimpleNamespace(
            reception=reception, patient_label=patient, study_label=study))

    def WhichOneof(self, _):
        return "event"


def test_a_study_gone_before_it_is_read_leaves_the_table_and_the_feed_goes_on():
    """A study deleted between its settling and its read answers NOT_FOUND: it is dropped, and the next is counted."""

    class Monitor:
        def Watch(self, request, timeout=None):
            yield _Settled("r1", "p", "gone")
            yield _Settled("r2", "p", "kept")

    class Catalog:
        def GetStudy(self, request):
            if request.study_label == "gone":
                raise nopacs.Error(grpc.StatusCode.NOT_FOUND, "no such study")
            return types.SimpleNamespace(study=types.SimpleNamespace(instance_count=4))

    client = _Fake(Monitor(), Catalog())
    mirror = example.Mirror(cursor="c0", studies={("p", "gone"): 2})
    lines = list(example.follow_studies(client, TENANT, mirror, streams=1))
    assert mirror.studies == {("p", "kept"): 4}, (mirror.studies, lines)


def test_a_failed_read_of_a_study_resumes_from_the_event_before_it():
    """An UNAVAILABLE on the study's read leaves the cursor and the seen set where they were."""

    class Monitor:
        def Watch(self, request, timeout=None):
            yield _Settled("r1", "p", "s")

    class Catalog:
        def GetStudy(self, request):
            raise nopacs.Error(grpc.StatusCode.UNAVAILABLE, "the database is away")

    client = _Fake(Monitor(), Catalog())
    mirror = example.Mirror(cursor="c0")
    list(example.follow_studies(client, TENANT, mirror, streams=1))
    assert mirror.cursor == "c0" and not mirror.seen, (mirror.cursor, mirror.seen)
