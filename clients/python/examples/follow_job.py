# SPDX-License-Identifier: Apache-2.0
"""Create a send job and follow its events until it ends.

Sends a patient (or a study or a series of it) of a tenant to one of the
tenant's senders, then follows the tenant's event feed and prints a line for
each change of state and each report of progress of that job, until the job is
done, partial, failed or canceled. Exit status 0 when it is done, 1 when it
ended any other way, 2 for a wrong argument.

    NOPACS_SERVER=https://nopacs.example.org:8443 NOPACS_KEY=nopacs_... \\
        python follow_job.py lab1 pacs pat-0017

The server, the key and the authorities come from the variables the command
line reads: NOPACS_SERVER is the server's URL (an http:// URL means no TLS,
which is accepted only for an address on this machine), NOPACS_KEY the API key
and NOPACS_CA_FILE a PEM file of authorities to trust, for a server with a
private certificate. The key needs the operator role on the tenant.
"""

import sys
from typing import Iterator, Optional

import nopacs
from nopacs.v1 import job_pb2, monitor_pb2, scope_pb2

ENDED = (
    job_pb2.JOB_STATE_DONE,
    job_pb2.JOB_STATE_PARTIAL,
    job_pb2.JOB_STATE_FAILED,
    job_pb2.JOB_STATE_CANCELED,
)


def describe(job: job_pb2.Job) -> str:
    """Say in one line how far a job is."""
    c = job.counts
    answered = c.instances_sent + c.instances_warned + c.instances_refused
    return (
        f"{job_pb2.JobState.Name(job.state).removeprefix('JOB_STATE_').lower():8} "
        f"{answered} of {c.instances} instances answered, {c.instances_sent} sent, "
        f"{c.instances_refused} refused, {c.instances_remaining} remaining"
    )


def _position(client: nopacs.Client, tenant: str) -> str:
    """The feed's position now: what a stream started from it reads after."""
    status = client.monitor.GetStatus(monitor_pb2.GetStatusRequest(scope=scope_pb2.Scope(tenant=tenant)))
    return status.tenants[0].event_cursor if status.tenants else ""


def follow_job(
    client: nopacs.Client,
    tenant: str,
    sender: str,
    patient: str,
    study: str = "",
    series: str = "",
    deadline: Optional[float] = None,
) -> Iterator[job_pb2.Job]:
    """Make a send job and yield it as it was made, then at each event of the feed
    that concerns it, the last time as it ended.

    The feed's position is taken before the job is made, so no event of the job is
    missed; an event of another job is passed over. ``Client.follow_events``
    opens the feed again from its last cursor when the connection drops (the
    server applies no deadline to a stream), so nothing here counts streams.
    ``deadline`` bounds each stream, in seconds, for a caller that must stop
    waiting on one; the feed is then followed on from the same cursor. When the
    feed's history is lost (``EventsLostError``) the job is read again, which
    is the only source of its state then.
    """
    cursor = _position(client, tenant)
    made = client.jobs.CreateJob(job_pb2.CreateJobRequest(
        tenant=tenant,
        send=job_pb2.SendJob(sender=sender, patient_label=patient, study_label=study, series_label=series),
    )).job
    job = made
    yield job

    types = [monitor_pb2.EVENT_TYPE_JOB_STEP, monitor_pb2.EVENT_TYPE_JOB_PROGRESS]
    while job.state not in ENDED:
        try:
            for followed in client.follow_events(tenant, types=types, cursor=cursor, stream_timeout=deadline):
                event = followed.event
                cursor = followed.cursor
                payload = event.WhichOneof("payload")
                if payload == "job_step" and event.job_step.job == made.id:
                    job = job_pb2.Job(id=made.id, send=made.send, state=event.job_step.state,
                                      counts=event.job_step.counts, reason=event.job_step.reason)
                elif payload == "job_progress" and event.job_progress.job == made.id:
                    job = job_pb2.Job(id=made.id, send=made.send, state=job.state, counts=event.job_progress.counts)
                else:
                    continue
                yield job
                if job.state in ENDED:
                    return
        except nopacs.EventsLostError:
            # Events were lost: the job itself says where it is. The position
            # is taken first, so an event after the read is not missed.
            cursor = _position(client, tenant)
            job = client.jobs.GetJob(job_pb2.GetJobRequest(tenant=tenant, id=made.id)).job
            yield job


def main(argv: list, environ=None) -> int:
    """Run the example from the command line: tenant, sender, patient[/study[/series]]."""
    if len(argv) != 4:
        print("usage: follow_job <tenant> <sender> <patient>[/<study>[/<series>]]", file=sys.stderr)
        return 2
    _, tenant, sender, target = argv
    parts = target.split("/")
    if not 1 <= len(parts) <= 3 or "" in parts:
        print("usage: follow_job <tenant> <sender> <patient>[/<study>[/<series>]]", file=sys.stderr)
        return 2
    try:
        client = nopacs.Client.from_env(environ)
    except ValueError as err:
        print(err, file=sys.stderr)
        return 2
    last = None
    with client:
        for last in follow_job(client, tenant, sender, *parts):
            print(last.id, describe(last), flush=True)
    return 0 if last is not None and last.state == job_pb2.JOB_STATE_DONE else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv))
