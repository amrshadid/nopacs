# SPDX-License-Identifier: Apache-2.0
"""Every example, run as a program against a real server, and the examples' names against the other client's.

The examples are what a developer copies, so each is run the way a developer
runs it: as a process, with the variables the command line reads, and its
lines are read. The follow-a-job example, which needs a peer, is run in its own
test file. Everything is a public corpus file: no patient data.
"""

import os
import pathlib
import subprocess
import sys
import tempfile
import time

import pytest

import nopacs
from archive import CORPUS, STUDY, TENANT, Archive
from conftest import REPO, free_port
from nopacs.v1 import catalog_pb2, topic_pb2

EXAMPLES = REPO / "clients" / "python" / "examples"


def run(name, *args, env=None, timeout=120):
    """Run an example as a process and answer it."""
    return subprocess.run(
        [sys.executable, str(EXAMPLES / name), *args],
        env=dict(os.environ, **(env or {})),
        capture_output=True,
        text=True,
        timeout=timeout,
        cwd=REPO / "clients" / "python",
    )


def environment(srv):
    """The variables of the command line that name a server and a key."""
    return {"NOPACS_SERVER": f"http://127.0.0.1:{srv.port}", "NOPACS_KEY": srv.key}


@pytest.fixture(scope="module")
def archive(server):
    """The study, sent to a server of its own and archived."""
    a = Archive(server.binary)
    with nopacs.Client(f"http://127.0.0.1:{a.server.port}", a.server.key) as c:
        a.wait_archived(c)
    yield a
    a.close()


def names(folder, suffix):
    """The example names in a folder, with `_` written as `-`."""
    return {p.stem.replace("_", "-") for p in folder.glob(f"*{suffix}")}


def test_the_two_clients_have_the_same_examples():
    """A name in one examples folder and not in the other fails: a platform picks one language."""
    python = names(EXAMPLES, ".py")
    typescript = names(REPO / "clients" / "typescript" / "examples", ".ts")
    assert python == typescript, (sorted(python - typescript), sorted(typescript - python))
    assert {"health", "follow-job", "follow-studies", "download-package", "label-new-studies"} <= python


def test_every_example_starts_with_a_docstring_and_the_spdx_line():
    for path in sorted(EXAMPLES.glob("*.py")):
        lines = path.read_text().splitlines()
        assert lines[0] == "# SPDX-License-Identifier: Apache-2.0" and lines[1].startswith('"""'), path.name


def test_no_example_reads_a_variable_the_command_line_does_not():
    for path in sorted(EXAMPLES.glob("*.py")):
        text = path.read_text()
        for old in ("NOPACS_ADDRESS", "NOPACS_URL", "NOPACS_INSECURE"):
            assert old not in text, (path.name, old)


def test_health_prints_serving_and_exits_zero(server):
    done = run("health.py", env={"NOPACS_SERVER": f"http://127.0.0.1:{server.port}"})
    assert done.returncode == 0 and done.stdout == "serving\n", done.stderr


def test_health_exits_two_for_a_server_that_does_not_answer():
    done = run("health.py", env={"NOPACS_SERVER": f"http://127.0.0.1:{free_port()}"})
    assert done.returncode == 2 and done.stdout == "" and "no answer from the server" in done.stderr


def test_health_without_a_server_named_says_which_variable(server):
    done = run("health.py", env={"NOPACS_SERVER": ""})
    assert done.returncode == 2 and "NOPACS_SERVER" in done.stderr


def test_follow_studies_reads_the_catalog_and_follows_for_the_seconds_it_is_given(archive):
    done = run("follow_studies.py", TENANT, "2", env=environment(archive.server))
    assert done.returncode == 0, done.stderr
    assert done.stdout.splitlines()[0].startswith("read the catalog: ")
    assert archive.server.key not in done.stdout + done.stderr


def test_follow_studies_and_the_others_refuse_wrong_arguments(archive):
    env = environment(archive.server)
    assert run("follow_studies.py", env=env).returncode == 2
    assert run("follow_studies.py", TENANT, "soon", env=env).returncode == 2
    assert run("label_new_studies.py", TENANT, env=env).returncode == 2
    assert run("download_package.py", env=env).returncode == 2
    done = run("download_package.py", "fetch", "not-a-url", "out", env=env)
    assert done.returncode == 2 and "the link is a URL" in done.stderr


def test_download_package_makes_a_link_and_fetches_it_with_the_link_alone(archive):
    env = environment(archive.server)
    with nopacs.Client(env["NOPACS_SERVER"], env["NOPACS_KEY"]) as c:
        patient = next(iter(c.pages(c.catalog.ListPatients, catalog_pb2.ListPatientsRequest(tenant=TENANT), "patients"))).label
    made = run("download_package.py", "make", TENANT, patient, env=env)
    assert made.returncode == 0, made.stderr
    (link,) = made.stdout.split()
    assert link.startswith(env["NOPACS_SERVER"] + "/")
    with tempfile.TemporaryDirectory(prefix="nopacs-ex.") as out:
        # The fetch is given no key and no server: the link is the credential.
        fetched = run("download_package.py", "fetch", link, out, env={"NOPACS_SERVER": "", "NOPACS_KEY": ""})
        assert fetched.returncode == 0, fetched.stderr
        assert fetched.stdout == f"{len(STUDY)} files checked\n"
        assert (pathlib.Path(out) / "files").is_dir()


def test_label_new_studies_marks_a_new_study_and_skips_the_one_that_came_through_its_own_receiver(archive):
    """A study arrives through the scanner's receiver and is looked at and labeled; one through the
    application's own receiver is skipped, and the application does not follow its own result."""
    srv = archive.server
    cli = srv.cli
    # The application adds a topic, which needs the writer role.
    cli("grant", "set", srv.key.split("_")[1], "--role", "writer", "--tenant", TENANT)
    port = free_port()
    cli("setting", "set", "receiver.ports", f"{archive.port},{port}", "--tenant", TENANT)
    cli("receiver", "add", TENANT, "results", "--storage", "main", "--port", str(port), "--aet", "RESULTS",
        "--allow-aet", "STORESCU", "--quiet-period", "5s", "--enabled")

    proc = subprocess.Popen(
        [sys.executable, str(EXAMPLES / "label_new_studies.py"), TENANT, "results", "30"],
        env=dict(os.environ, **environment(srv)), stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
        cwd=REPO / "clients" / "python",
    )
    try:
        # Its first line says it follows; only then do the files arrive, so the events are its to read.
        assert proc.stdout.readline() == f"following {TENANT}, skipping what arrives through results\n"
        archive.send(["MR_small.dcm"])
        for _ in range(20):
            done = subprocess.run(
                [archive.storescu, "-aet", "STORESCU", "-aec", "RESULTS", "127.0.0.1", str(port), str(CORPUS / "CT_small.dcm")],
                capture_output=True, text=True, timeout=120)
            if done.returncode == 0:
                break
            time.sleep(0.5)
        assert done.returncode == 0, done.stderr
        out, errors = proc.communicate(timeout=120)
    finally:
        if proc.poll() is None:
            proc.kill()
    assert proc.returncode == 0, errors
    lines = out.splitlines()

    skipped = [x for x in lines if x.startswith("skipped ")]
    assert len(skipped) == 1 and skipped[0].endswith("arrived through results"), lines
    labeled = [x for x in lines if x.startswith("labeled ")]
    assert len(labeled) == 1 and labeled[0].endswith(": looked-at"), lines
    # The steps, in order, for the study that was looked at.
    steps = [x.split(" ")[0] for x in lines if not x.startswith("skipped ")]
    assert steps == ["study", "series", "rendered", "labeled"], lines
    assert any(x.startswith("series 1: first is MR with 1 instances") for x in lines), lines
    assert any(x.startswith("rendered image/jpeg, ") for x in lines), lines

    # The topic is on the study that was looked at and not on the skipped one.
    with nopacs.Client(f"http://127.0.0.1:{srv.port}", srv.key) as c:
        def topics(line):
            patient, study = line.split(" ")[1].rstrip(":").split("/")
            target = topic_pb2.TopicTarget(patient_label=patient, study_label=study)
            return [t.topic for t in c.topics.GetTopics(topic_pb2.GetTopicsRequest(tenant=TENANT, target=target)).row.topics]

        assert "looked-at" in topics(labeled[0])
        assert "looked-at" not in topics(skipped[0])
