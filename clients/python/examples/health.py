# SPDX-License-Identifier: Apache-2.0
"""Say whether a server is up, before anything that needs a key.

Asks the server's health service, which needs no key and is sent none, and
prints "serving" or "not serving". Exit status 0 when it serves, 1 when it
does not, 2 when it could not be reached.

    NOPACS_ADDRESS=nopacs.example.org:8443 python health.py

The client is made without a key, so it can ask the health service and nothing
else. Without TLS only an address on this machine is accepted (NOPACS_INSECURE=1 says the
server has none). NOPACS_CA_FILE names a PEM file of authorities for a server
with a private certificate.
"""

import os
import sys

import nopacs


def main() -> int:
    address = os.environ.get("NOPACS_ADDRESS", "127.0.0.1:8443")
    ca_file = os.environ.get("NOPACS_CA_FILE")
    roots = open(ca_file, "rb").read() if ca_file else None
    insecure = os.environ.get("NOPACS_INSECURE") == "1"
    with nopacs.Client(address, tls=not insecure, root_certificates=roots, timeout=5) as client:
        try:
            serving = client.health()
        except nopacs.Error as err:
            print(f"no answer from {address}: {err.message}", file=sys.stderr)
            return 2
    print("serving" if serving else "not serving")
    return 0 if serving else 1


if __name__ == "__main__":
    sys.exit(main())
