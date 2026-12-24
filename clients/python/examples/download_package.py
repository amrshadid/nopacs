# SPDX-License-Identifier: Apache-2.0
"""A platform hands its user one link; the user's tool fetches a study with it.

Two halves that never meet but through a URL:

* ``make`` runs on the platform's server, with the platform's own key, after
  the platform checked what its user may see. It asks nopacs for a package (a
  frozen set of instances as one tar) and prints the link to hand on. The key
  stays on the server: nobody downstream needs it.
* ``fetch`` runs on the user's side with the link alone. It fetches the
  archive in ranges and resumes after a break, extracts it, checks every file
  against the SHA-256 in the archive's manifest and prints how many it checked.

    NOPACS_SERVER=https://nopacs.example.org:8443 NOPACS_KEY=nopacs_... \\
        python download_package.py make lab1 pat-0017/stu-0001 > link.txt
    python download_package.py fetch "$(cat link.txt)" ./out

A reference is ``patient``, ``patient/study``, ``patient/study/series`` or
``patient/study/series/instance``, by the labels the archive shows. ``make``
prints the link once; it is a credential until the package ends, so keep it
out of logs.

``make`` reads the server, the key and the authorities from the variables the
command line reads: NOPACS_SERVER is the server's URL (an http:// URL means no
TLS, which is accepted only for an address on this machine), NOPACS_KEY the
API key and NOPACS_CA_FILE a PEM file of authorities to trust, for a server
with a private certificate. The key needs the reader role on the tenant.
``fetch`` reads only NOPACS_CA_FILE: the link is the credential. Only the
plain layout is read here: its ``manifest-sha256.txt`` is what ``sha256sum -c``
reads.
"""

import os
import sys
import urllib.parse
from datetime import timedelta

import nopacs
from nopacs.v1 import download_pb2

USAGE = "usage: download_package make <tenant> <reference>... | fetch <link> <directory>"


def make_package(
    client: nopacs.Client,
    base: str,
    tenant: str,
    references: list,
    lifetime: timedelta = timedelta(days=1),
    description: str = "",
) -> list:
    """Make a package of the referenced instances and return one link for each part.

    ``base`` is the server's address as the user reaches it (``https://host``);
    the archive answers a path, and the platform decides what is put before it.
    The set is frozen now: the same link always serves the same files. The
    links are shown only by this call; the archive keeps a hash of the token.
    """
    made = client.downloads.CreatePackage(download_pb2.CreatePackageRequest(
        tenant=tenant,
        references=references,
        format=download_pb2.PACKAGE_FORMAT_TAR,
        layout=download_pb2.PACKAGE_LAYOUT_PLAIN,
        lifetime=lifetime,
        description=description,
    ))
    return [base.rstrip("/") + part.url for part in made.parts]


def main(argv: list, environ=None) -> int:
    """Run the example from the command line: ``make TENANT REFERENCE...`` or ``fetch LINK DIRECTORY``."""
    if len(argv) >= 4 and argv[1] == "make":
        try:
            client = nopacs.Client.from_env(environ)
        except ValueError as err:
            print(err, file=sys.stderr)
            return 2
        base = (os.environ if environ is None else environ)["NOPACS_SERVER"]
        with client:
            for link in make_package(client, base, argv[2], argv[3:]):
                print(link)
        return 0
    if len(argv) == 4 and argv[1] == "fetch":
        if urllib.parse.urlsplit(argv[2]).scheme not in ("http", "https"):
            print("the link is a URL", file=sys.stderr)
            return 2
        ca_file = (os.environ if environ is None else environ).get("NOPACS_CA_FILE")
        try:
            roots = open(ca_file, "rb").read() if ca_file else None
            print(nopacs.fetch_package(argv[2], argv[3], root_certificates=roots), "files checked")
        except (nopacs.Error, ValueError, OSError) as err:
            print(f"the package was not fetched whole: {err.message if isinstance(err, nopacs.Error) else err}", file=sys.stderr)
            return 1
        return 0
    print(USAGE, file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv))
