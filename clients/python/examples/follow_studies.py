# SPDX-License-Identifier: Apache-2.0
"""Keep a list of a tenant's studies in step with the archive, through lost events.

A platform built on nopacs keeps its own table of the studies it has seen. It
reads the catalog once, then follows the tenant's feed of settled studies to
keep the table up to date. The feed can fail the platform in two ways that
reading the catalog again answers:

* the cursor is older than the feed keeps (CURSOR_EXPIRED): events were lost;
* the feed began a new history (EVENT_HISTORY_CHANGED, after a restore or a
  rebuild of the catalog): the cursor means nothing in it.

Both reach the program as one error, EventsLostError. A stream that merely
ends (the server stopped, the connection dropped) is followed on by the
client from the last cursor: nothing is lost and nothing is read twice.

The position is taken from a status before the catalog is read, so a study
that settles while the catalog is being read is in the next event and is
counted once. It prints a line for each change of the table; with SECONDS it
stops after that long, without it it follows until interrupted.

    NOPACS_SERVER=https://nopacs.example.org:8443 NOPACS_KEY=nopacs_... \\
        python follow_studies.py lab1

The server, the key and the authorities come from the variables the command
line reads: NOPACS_SERVER is the server's URL (an http:// URL means no TLS,
which is accepted only for an address on this machine), NOPACS_KEY the API key
and NOPACS_CA_FILE a PEM file of authorities to trust, for a server with a
private certificate. The key needs the reader role on the tenant.
"""

import sys
import time
from dataclasses import dataclass, field
from typing import Dict, Iterator, Optional, Set, Tuple

import grpc

import nopacs
from nopacs.v1 import catalog_pb2, monitor_pb2, scope_pb2

# How long to wait before following on after a read of a study failed, so a
# database that is away is not asked in a tight loop.
PAUSE = 1.0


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
    is the checkpoint: call again with it to follow on. The call also returns
    when the read of a study fails because the server cannot answer: the
    event is not recorded, and following on from the mirror delivers it again.
    """
    if not mirror.cursor:
        read_catalog(client, tenant, mirror)
        yield f"read the catalog: {len(mirror.studies)} studies"
    while True:
        try:
            for followed in client.follow_events(
                tenant,
                types=[monitor_pb2.EVENT_TYPE_STUDY_SETTLED],
                cursor=mirror.cursor,
                stream_timeout=deadline,
                max_streams=streams,
            ):
                settled = followed.event.study_settled
                if settled.reception in mirror.seen or not settled.study_label:
                    mirror.cursor = followed.cursor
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
                except nopacs.Error as err:
                    if err.code in (grpc.StatusCode.UNAVAILABLE, grpc.StatusCode.DEADLINE_EXCEEDED):
                        return
                    if err.code != grpc.StatusCode.NOT_FOUND:
                        raise
                    # Deleted or rejected since it settled: the table no
                    # longer holds it, and the feed goes on.
                    mirror.studies.pop(key, None)
                    mirror.seen.add(settled.reception)
                    mirror.cursor = followed.cursor
                    yield f"gone {key[0]}/{key[1]}"
                    continue
                mirror.studies[key] = study.instance_count
                mirror.seen.add(settled.reception)
                mirror.cursor = followed.cursor
                yield f"settled {key[0]}/{key[1]}: {mirror.studies[key]} instances"
            return
        except nopacs.EventsLostError as err:
            # Events were lost, or the feed began again: only the catalog is true.
            mirror.rereads += 1
            read_catalog(client, tenant, mirror)
            yield f"{err.reason}: read the catalog again, {len(mirror.studies)} studies"


def main(argv: list, environ=None) -> int:
    """Run the example from the command line: the tenant's name, and optionally the seconds to follow."""
    if len(argv) not in (2, 3) or (len(argv) == 3 and not argv[2].isdigit()):
        print("usage: follow_studies <tenant> [<seconds>]", file=sys.stderr)
        return 2
    seconds = float(argv[2]) if len(argv) == 3 else None
    try:
        client = nopacs.Client.from_env(environ)
    except ValueError as err:
        print(err, file=sys.stderr)
        return 2
    mirror = Mirror()
    with client:
        while True:
            for line in follow_studies(client, argv[1], mirror, deadline=seconds, streams=None if seconds is None else 1):
                print(line, flush=True)
            if seconds is not None:
                return 0
            time.sleep(PAUSE)


if __name__ == "__main__":
    sys.exit(main(sys.argv))
