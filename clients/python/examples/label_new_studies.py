# SPDX-License-Identifier: Apache-2.0
"""A small application built on nopacs: look at each new study and mark it.

It follows a tenant's feed of settled studies and, for each study that did not
come from this application itself:

1. reads the study from the catalog (its UID and how many instances it holds);
2. fetches the metadata of its first series over DICOMweb, with the key as a
   Bearer header;
3. fetches one rendered frame of that series, the first, as a JPEG;
4. records that it looked at the study by adding a topic to it, which a search
   finds and an event announces.

An application that sends its own results back (a segmentation, a report)
stores them through a receiver of its own, and the study settles again through
that receiver. That event has the receiver's name (``StudySettled.receiver``),
so the application skips the studies that arrived through its own receiver and
does not follow its own work in a loop. Name that receiver with RECEIVER; a name
no receiver holds skips nothing. Topics are no study's files, so adding one does
not settle the study again.

    NOPACS_SERVER=https://nopacs.example.org:8443 NOPACS_KEY=nopacs_... \\
        python label_new_studies.py lab1 my-results

It prints a line for each step. With SECONDS it stops after that long; without
it it follows until interrupted. It starts from now, as an application that
keeps no position does; a real one stores the cursor of each event it handled
(``followed.cursor``) with its result and starts from it, and reads the catalog
again when events are lost.

The server, the key and the authorities come from the variables the command
line reads: NOPACS_SERVER is the server's URL (an http:// URL means no TLS,
which is accepted only for an address on this machine), NOPACS_KEY the API key
and NOPACS_CA_FILE a PEM file of authorities to trust, for a server with a
private certificate. The key needs the writer role on the tenant, which
reading and adding a topic need.
"""

import json
import os
import ssl
import sys
import urllib.parse
import urllib.request
from typing import Iterator, Optional

import nopacs
from nopacs.v1 import catalog_pb2, monitor_pb2, topic_pb2

# The topic the application adds to a study it looked at: 1 to 64 of a-z, 0-9,
# ".", "_" and "-".
TOPIC = "looked-at"

USAGE = "usage: label_new_studies <tenant> <receiver> [<seconds>]"

# Tags of the DICOM JSON model (PS3.18 F.2) the application reads.
MODALITY, SERIES_UID, SOP_INSTANCE_UID = "00080060", "0020000E", "00080018"


class DicomWeb:
    """The tenant's DICOMweb service, read with the application's key as a Bearer header."""

    def __init__(self, server: str, key: str, tenant: str, ca_file: Optional[str] = None):
        self._base = f"{server.rstrip('/')}/tenants/{urllib.parse.quote(tenant, safe='')}/dicom-web"
        self._key = key
        self._context = ssl.create_default_context(cafile=ca_file) if ca_file else None

    def get(self, path: str, accept: str) -> bytes:
        """Answer the body of a GET, or raise urllib.error.HTTPError for a refusal."""
        request = urllib.request.Request(self._base + path, headers={"Authorization": f"Bearer {self._key}", "Accept": accept})
        with urllib.request.urlopen(request, timeout=60, context=self._context) as answer:
            return answer.read()

    def json(self, path: str) -> list:
        """Answer the DICOM JSON array of a search or a metadata request."""
        return json.loads(self.get(path, "application/dicom+json") or "[]")


def _first(dataset: dict, tag: str) -> str:
    """The first value of an attribute in the DICOM JSON model, or an empty string."""
    values = dataset.get(tag, {}).get("Value", [])
    return str(values[0]) if values else ""


def label_new_studies(
    client: nopacs.Client,
    web: DicomWeb,
    tenant: str,
    receiver: str,
    seconds: Optional[float] = None,
) -> Iterator[str]:
    """Follow the tenant's settled studies and yield a line for each step taken."""
    yield f"following {tenant}, skipping what arrives through {receiver}"
    # The feed is followed from now; the helper resumes it after a dropped
    # connection and raises EventsLostError when it cannot.
    for followed in client.follow_events(
        tenant,
        types=[monitor_pb2.EVENT_TYPE_STUDY_SETTLED],
        stream_timeout=seconds,
        max_streams=None if seconds is None else 1,
    ):
        settled = followed.event.study_settled
        name = f"{settled.patient_label}/{settled.study_label}"
        if not settled.study_label:
            continue
        if settled.receiver == receiver:
            yield f"skipped {name}: arrived through {receiver}"
            continue
        study = client.catalog.GetStudy(catalog_pb2.GetStudyRequest(
            tenant=tenant, patient_label=settled.patient_label, study_label=settled.study_label)).study
        yield f"study {name}: {study.instance_count} instances"

        uid = urllib.parse.quote(study.study_instance_uid, safe="")
        series = web.json(f"/studies/{uid}/series")
        first = _first(series[0], SERIES_UID)
        metadata = web.json(f"/studies/{uid}/series/{first}/metadata")
        yield f"series {len(series)}: first is {_first(series[0], MODALITY)} with {len(metadata)} instances"

        picture = web.get(f"/studies/{uid}/series/{first}/instances/{_first(metadata[0], SOP_INSTANCE_UID)}/frames/1/rendered", "image/jpeg")
        yield f"rendered image/jpeg, {len(picture)} bytes"

        client.topics.AddTopics(topic_pb2.AddTopicsRequest(
            tenant=tenant,
            target=topic_pb2.TopicTarget(patient_label=settled.patient_label, study_label=settled.study_label),
            topics=[TOPIC],
        ))
        yield f"labeled {name}: {TOPIC}"


def main(argv: list, environ=None) -> int:
    """Run the example from the command line: tenant, receiver, and optionally the seconds to follow."""
    if len(argv) not in (3, 4) or (len(argv) == 4 and not argv[3].isdigit()):
        print(USAGE, file=sys.stderr)
        return 2
    env = os.environ if environ is None else environ
    try:
        client = nopacs.Client.from_env(env)
    except ValueError as err:
        print(err, file=sys.stderr)
        return 2
    web = DicomWeb(env["NOPACS_SERVER"], env["NOPACS_KEY"], argv[1], env.get("NOPACS_CA_FILE"))
    seconds = float(argv[3]) if len(argv) == 4 else None
    with client:
        try:
            for line in label_new_studies(client, web, argv[1], argv[2], seconds):
                print(line, flush=True)
        except nopacs.EventsLostError as err:
            print(f"events were lost ({err.reason}): read the catalog again, then follow on", file=sys.stderr)
            return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
