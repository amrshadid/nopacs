# SPDX-License-Identifier: Apache-2.0
"""Say whether a server is up, before anything that needs a key.

Asks the server's health service, which needs no key and is sent none, and
prints "serving" or "not serving". Exit status 0 when it serves, 1 when it
does not, 2 when it could not be reached.

    NOPACS_SERVER=https://nopacs.example.org:8443 python health.py

The server and the authorities come from the variables the command line
reads: NOPACS_SERVER is the server's URL (an http:// URL means no TLS, which
is accepted only for an address on this machine) and NOPACS_CA_FILE names a
PEM file of authorities to trust, for a server with a private certificate. No
key is needed: a client made without one can ask the health service and
nothing else.
"""

import sys

import nopacs


def main(argv: list, environ=None) -> int:
    """Run the example from the command line: no arguments."""
    if len(argv) != 1:
        print("usage: health", file=sys.stderr)
        return 2
    try:
        client = nopacs.Client.from_env(environ, key_required=False, timeout=5)
    except ValueError as err:
        print(err, file=sys.stderr)
        return 2
    with client:
        try:
            serving = client.health()
        except nopacs.Error as err:
            print(f"no answer from the server: {err.message}", file=sys.stderr)
            return 2
    print("serving" if serving else "not serving")
    return 0 if serving else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv))
