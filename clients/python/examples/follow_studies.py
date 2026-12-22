# SPDX-License-Identifier: Apache-2.0
"""Keep a list of a tenant's studies in step with the archive, through lost events.

A platform built on nopacs keeps its own table of the studies it has seen. It
reads the catalog once, then follows the tenant's feed of settled studies to
keep the table up to date. The feed can fail the platform in three ways, and
each is answered the same, by reading the catalog again:

* the stream ends (the server's deadline, a dropped connection): follow on
  from the last cursor; nothing is lost and nothing is read twice;
* the cursor is older than the feed keeps (CURSOR_EXPIRED): events were lost;
* the feed began a new history (EVENT_HISTORY_CHANGED, after a restore or a
  rebuild of the catalog): the cursor means nothing in it.

The position is taken from a status before the catalog is read, so a study
that settles while the catalog is being read is in the next event and is
counted once.

    NOPACS_ADDRESS=127.0.0.1:8443 NOPACS_KEY=nopacs_... \\
        python follow_studies.py lab1

The key needs a reader role on the tenant. Without TLS only an address on
this machine is accepted (NOPACS_INSECURE=1 says the server has none).
"""

import os
import sys
from dataclasses import dataclass, field
from typing import Dict, Iterator, Optional, Set, Tuple

import grpc

import nopacs
from nopacs import Reason
from nopacs.v1 import catalog_pb2, monitor_pb2, scope_pb2

# The two answers that say the cursor cannot be followed on.
LOST = (Reason.CURSOR_EXPIRED, Reason.EVENT_HISTORY_CHANGED)


@dataclass
class Mirror:
    """What the platform keeps between runs: its table and the feed's position.

    A real platform stores both in its own database, in one transaction, so a
    restart resumes from the cursor of the last event whose study it holds.
    """

    #: Instances held, by (patient label, study label).
    studies: Dict[Tuple[str, str], int] = field(default_factory=dict)
    #: The last cursor seen; empty before the first read of the catalog.
    cursor: str = ""
    #: Receptions already counted, so an event delivered twice is counted once.
    seen: Set[str] = field(default_factory=set)
    #: How many times the catalog was read again after the first.
    rereads: int = 0


def read_catalog(client: nopacs.Client, tenant: str, mirror: Mirror) -> None:
    """Replace the table with the catalog's studies, from a status taken first."""
    status = client.monitor.GetStatus(monitor_pb2.GetStatusRequest(scope=scope_pb2.Scope(tenant=tenant)))
    studies = {}
    request = catalog_pb2.ListStudiesRequest(tenant=tenant)
    for study in client.pages(client.catalog.ListStudies, request, "studies"):
        studies[(study.patient_label, study.label)] = study.instance_count
    mirror.studies = studies
    mirror.cursor = status.tenants[0].event_cursor if status.tenants else ""
    # Receptions of the old position are not events of the new one.
    mirror.seen.clear()


def follow_studies(
    client: nopacs.Client,
    tenant: str,
    mirror: Mirror,
    deadline: Optional[float] = None,
    streams: Optional[int] = None,
) -> Iterator[str]:
    """Follow the feed of settled studies, yielding a line for each change of the table.

    Reads the catalog first when the mirror has no position. Each stream is
    bounded by ``deadline`` seconds, and the call returns after ``streams``
    of them (forever when None), so a caller that must stop does. The mirror
    is the checkpoint: call again with it to follow on.
    """
    scope = scope_pb2.Scope(tenant=tenant)
    if not mirror.cursor:
        read_catalog(client, tenant, mirror)
        yield f"read the catalog: {len(mirror.studies)} studies"
    ended = 0
    while streams is None or ended < streams:
        request = monitor_pb2.WatchRequest(scope=scope, cursor=mirror.cursor, types=[monitor_pb2.EVENT_TYPE_STUDY_SETTLED])
        try:
            for message in client.monitor.Watch(request, timeout=deadline):
                if message.WhichOneof("kind") == "keep_alive":
                    # The position past the events the filter left out.
                    mirror.cursor = message.keep_alive.cursor or mirror.cursor
                    continue
                event = message.event
                settled = event.study_settled
                if settled.reception in mirror.seen or not settled.study_label:
                    mirror.cursor = event.cursor
                    continue
                # The cursor and the reception are recorded only once the
                # study's count is in the table: a failed read resumes from
                # this event, which is delivered again.
                key = (settled.patient_label, settled.study_label)
                # The count is the catalog's, read now: the catalog read at
                # the start may already hold this reception's files, and a
                # sum of the two would count them twice.
                try:
                    study = client.catalog.GetStudy(catalog_pb2.GetStudyRequest(
                        tenant=tenant, patient_label=key[0], study_label=key[1])).study
                except nopacs.Error as gone:
                    if gone.code != grpc.StatusCode.NOT_FOUND:
                        raise
                    # Deleted or rejected since it settled: the table no
                    # longer holds it, and the feed goes on.
                    mirror.studies.pop(key, None)
                    mirror.seen.add(settled.reception)
                    mirror.cursor = event.cursor
                    yield f"gone {key[0]}/{key[1]}"
                    continue
                mirror.studies[key] = study.instance_count
                mirror.seen.add(settled.reception)
                mirror.cursor = event.cursor
                yield f"settled {key[0]}/{key[1]}: {mirror.studies[key]} instances"
        except nopacs.Error as err:
            if err.reason in LOST:
                # Events were lost, or the feed began again: only the catalog is true.
                mirror.rereads += 1
                read_catalog(client, tenant, mirror)
                yield f"{err.reason}: read the catalog again, {len(mirror.studies)} studies"
                continue
            # A stream the server ends at its deadline answers UNAVAILABLE, as
            # does a dropped connection: follow on from the last cursor.
            if err.code != grpc.StatusCode.UNAVAILABLE and err.code != grpc.StatusCode.DEADLINE_EXCEEDED:
                raise
        ended += 1


def main(argv: list) -> int:
    """Run the example from the command line: the tenant's name."""
    if len(argv) != 2:
        print(__doc__, file=sys.stderr)
        return 2
    address, key = os.environ["NOPACS_ADDRESS"], os.environ["NOPACS_KEY"]
    mirror = Mirror()
    with nopacs.Client(address, key, tls=not os.environ.get("NOPACS_INSECURE")) as client:
        for line in follow_studies(client, argv[1], mirror):
            print(line, flush=True)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
