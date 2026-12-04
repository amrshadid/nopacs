# SPDX-License-Identifier: Apache-2.0
"""Check NoPACs' webhook signatures with the Standard Webhooks reference
library (the standardwebhooks package), which knows nothing of NoPACs.

A signature only the code that made it can check proves nothing about the
scheme. The Go test TestWebhookSignatureInPython (internal/secret) writes a
case file and runs this with `make check-webhook-signature`:

    webhook-signature.py <case file>

The case file is JSON:

    {"fixed": {"secret": "whsec_...", "id": "...", "timestamp": <unix s>,
               "body_b64": "...", "signature": "v1,..."},
     "live":  {"secrets": ["whsec_new", "whsec_old"], "body_b64": "...",
               "headers": {"webhook-id": ..., "webhook-timestamp": ...,
                           "webhook-signature": "v1,... v1,..."}}}

For the fixed case it signs with the library and prints "fixed <signature>"
when that equals the signature Go made (the timestamp is fixed, so the
library's verify, which refuses a timestamp more than five minutes away,
cannot be used). For the live case, signed by Go a moment before, it
verifies the headers with the library under each secret alone, as a platform
holding either secret during a rotation would, and prints "verified <n>";
then it checks that a changed body, a changed id, a changed timestamp and a
secret Go did not sign with are each refused. Any disagreement exits with
status 1 and a reason on standard error.
"""

import base64
import json
import os
from datetime import datetime, timezone

from standardwebhooks.webhooks import Webhook, WebhookVerificationError

from nopacs_scripts.report import failing

fail = failing("check-webhook-signature: ")


def read_case(path):
    """The case file's two cases."""
    with open(path, "rb") as f:
        case = json.load(f)
    return case["fixed"], case["live"]


def check_fixed(fixed):
    """The library's signature of the fixed delivery, which must be Go's."""
    body = base64.b64decode(fixed["body_b64"])
    at = datetime.fromtimestamp(fixed["timestamp"], tz=timezone.utc)
    got = Webhook(fixed["secret"]).sign(fixed["id"], at, body)
    if got != fixed["signature"]:
        fail("the library signs the fixed delivery " + got + ", Go signed it " + fixed["signature"])
    return got


def refused(secret, body, headers):
    """Whether the library refuses the delivery under secret."""
    try:
        Webhook(secret).verify(body, headers, json_parse=False)
    except WebhookVerificationError:
        return True
    return False


def check_live(live):
    """How many secrets verify the live delivery; each must, and every
    change of it must be refused."""
    body = base64.b64decode(live["body_b64"])
    headers = live["headers"]
    for secret in live["secrets"]:
        if refused(secret, body, headers):
            fail("the library refuses the delivery under one of the secrets Go signed it with")
    first = live["secrets"][0]
    changes = {
        "a changed body": (body + b" ", headers),
        "a changed id": (body, dict(headers, **{"webhook-id": headers["webhook-id"] + "x"})),
        "a changed timestamp": (body, dict(headers, **{"webhook-timestamp": str(int(headers["webhook-timestamp"]) - 1)})),
    }
    for what, (b, h) in changes.items():
        if not refused(first, b, h):
            fail("the library verifies " + what)
    other = "whsec_" + base64.b64encode(os.urandom(32)).decode()
    if not refused(other, body, headers):
        fail("the library verifies the delivery under a secret Go did not sign with")
    return len(live["secrets"])


def main(argv):
    """Runs both cases on the case file argv[0]."""
    if len(argv) != 1:
        fail("usage: webhook-signature.py <case file>")
    fixed, live = read_case(argv[0])
    print("fixed " + check_fixed(fixed))
    print("verified " + str(check_live(live)))
