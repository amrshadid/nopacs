# SPDX-License-Identifier: Apache-2.0
"""The download-package example against a real server holding a real archived study.

A package is made with the key (the platform's side) and fetched with the link
alone (the user's side): cut half-way, resumed by range, extracted and checked
against the manifest. Everything is a public corpus file: no patient data.
"""

import pathlib
import sys
import tempfile
import urllib.error

import pytest

import nopacs
from archive import STUDY, TENANT, Archive
from conftest import REPO
from nopacs.v1 import catalog_pb2, download_pb2

sys.path.insert(0, str(REPO / "clients" / "python" / "examples"))
import download_package as example  # noqa: E402


@pytest.fixture(scope="module")
def archive(server):
    """The study, sent to a server of its own and archived."""
    a = Archive(server.binary)
    yield a
    a.close()


@pytest.fixture
def platform(archive):
    """The platform's client, holding the key that makes packages, and the server's base URL."""
    with nopacs.Client(f"127.0.0.1:{archive.server.port}", archive.server.key, tls=False) as c:
        archive.wait_archived(c)
        yield c, f"http://127.0.0.1:{archive.server.port}"


def patient_of(client) -> str:
    """The label of the patient the study belongs to."""
    patients = list(client.pages(client.catalog.ListPatients, catalog_pb2.ListPatientsRequest(tenant=TENANT), "patients"))
    return patients[0].label


def test_a_package_is_fetched_cut_resumed_extracted_and_checked(platform):
    """The link alone fetches the whole set; a cut file resumes from its end; every file matches the manifest."""
    client, base = platform
    (link,) = example.make_package(client, base, TENANT, [patient_of(client)], description="example")
    with tempfile.TemporaryDirectory(prefix="nopacs-pk.") as scratch:
        out = pathlib.Path(scratch)
        whole = out / "whole.tar"
        total = example.fetch_archive(link, whole)
        assert total == whole.stat().st_size

        # A run cut half-way leaves half the bytes; the next run continues them.
        cut = out / "cut.tar"
        cut.write_bytes(whole.read_bytes()[: total // 2])
        asked = []
        assert example.fetch_archive(link, cut, piece=64 * 1024, broken=asked.append) == total
        assert cut.read_bytes() == whole.read_bytes()

        # The checked count is the instances of the study.
        assert example.fetch_package(link, out / "fetched") == len(STUDY)
        assert not (out / "fetched" / "package.tar").exists()


def test_a_revoked_link_is_refused_and_not_asked_again(platform):
    """A revoked package answers 410, and the fetch raises it at once instead of retrying."""
    client, base = platform
    made = client.downloads.CreatePackage(download_pb2.CreatePackageRequest(
        tenant=TENANT, references=[patient_of(client)]))
    link = base + made.parts[0].url
    client.downloads.RevokePackage(download_pb2.RevokePackageRequest(tenant=TENANT, id=made.package.id))
    with tempfile.TemporaryDirectory(prefix="nopacs-pk.") as scratch:
        with pytest.raises(urllib.error.HTTPError) as err:
            example.fetch_archive(link, pathlib.Path(scratch) / "x.tar")
        assert err.value.code == 410


def test_a_tampered_file_fails_the_check(platform):
    """A file changed after the extraction no longer matches its manifest line."""
    client, base = platform
    (link,) = example.make_package(client, base, TENANT, [patient_of(client)])
    with tempfile.TemporaryDirectory(prefix="nopacs-pk.") as scratch:
        out = pathlib.Path(scratch)
        archive_path = out / "p.tar"
        example.fetch_archive(link, archive_path)
        folder = example.extract(archive_path, out / "files")
        victim = next(p for p in folder.rglob("*.dcm"))
        victim.write_bytes(victim.read_bytes() + b"x")
        with pytest.raises(ValueError, match="SHA-256"):
            example.verify(folder)
