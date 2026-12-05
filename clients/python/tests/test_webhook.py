# SPDX-License-Identifier: Apache-2.0
"""Webhook signature checking, against the scheme's own example and the reference library."""

import base64
import hashlib
import hmac
import json
import os
import subprocess
import time

import pytest

from nopacs import WebhookVerificationError, verify_webhook

# The example of the Standard Webhooks reference libraries' own tests, which the
# server's signing code is also held to (internal/secret): a secret, an id, a
# timestamp, a body and the signature every implementation computes for them.
SECRET = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
MSG_ID = "msg_p5jXN8AQM9LWM0D4loKWxJek"
TIMESTAMP = 1614265330
BODY = b'{"test": 2432232314}'
SIGNATURE = "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="


def headers(signature=SIGNATURE, msg_id=MSG_ID, timestamp=TIMESTAMP):
    return {"webhook-id": msg_id, "webhook-timestamp": str(timestamp), "webhook-signature": signature}


def test_the_schemes_example_verifies():
    """The signature every implementation computes for the example is accepted."""
    verify_webhook(SECRET, headers(), BODY, now=TIMESTAMP)
    verify_webhook(SECRET, headers(), BODY.decode(), now=TIMESTAMP)


def test_header_names_are_matched_without_case():
    """A framework that capitalizes header names does not break the check."""
    upper = {name.title(): value for name, value in headers().items()}
    verify_webhook(SECRET, upper, BODY, now=TIMESTAMP)


def test_either_signature_of_a_rotation_verifies():
    """During a rotation a delivery carries two signatures; one good one is enough."""
    other = "v1," + base64.b64encode(b"x" * 32).decode()
    verify_webhook(SECRET, headers(other + " " + SIGNATURE), BODY, now=TIMESTAMP)
    verify_webhook(SECRET, headers(SIGNATURE + " " + other), BODY, now=TIMESTAMP)


def test_the_secret_may_be_given_without_its_prefix():
    verify_webhook(SECRET.removeprefix("whsec_"), headers(), BODY, now=TIMESTAMP)


@pytest.mark.parametrize(
    "change",
    [
        {"body": BODY + b" "},
        {"headers": headers(msg_id="msg_other")},
        {"headers": headers(timestamp=TIMESTAMP + 1)},
        {"headers": headers(signature="v1,AAAA")},
        {"headers": headers(signature="v2," + SIGNATURE.split(",")[1])},
        {"headers": headers(signature="")},
        {"headers": headers(signature=SIGNATURE.split(",")[1])},
        {"secret": "whsec_" + base64.b64encode(b"another secret of enough bytes").decode()},
    ],
)
def test_a_changed_delivery_is_refused(change):
    """A body, id, timestamp, version, secret or signature that differs by one is refused."""
    args = {"secret": SECRET, "headers": headers(), "body": BODY} | change
    with pytest.raises(WebhookVerificationError):
        verify_webhook(args["secret"], args["headers"], args["body"], now=TIMESTAMP)


@pytest.mark.parametrize("missing", ["webhook-id", "webhook-timestamp", "webhook-signature"])
def test_a_missing_header_is_refused(missing):
    h = headers()
    del h[missing]
    with pytest.raises(WebhookVerificationError, match=missing):
        verify_webhook(SECRET, h, BODY, now=TIMESTAMP)


@pytest.mark.parametrize("stamp", ["", "abc", "-1", "1.5", "1e9", "١٢٣", "9" * 40])
def test_a_timestamp_that_is_not_unix_seconds_is_refused(stamp):
    with pytest.raises(WebhookVerificationError):
        verify_webhook(SECRET, headers(timestamp=stamp), BODY, now=TIMESTAMP)


def test_the_timestamp_must_be_near_the_clock():
    """A captured delivery is not accepted later, nor one dated far ahead."""
    verify_webhook(SECRET, headers(), BODY, now=TIMESTAMP + 300)
    verify_webhook(SECRET, headers(), BODY, now=TIMESTAMP - 300)
    with pytest.raises(WebhookVerificationError, match="timestamp"):
        verify_webhook(SECRET, headers(), BODY, now=TIMESTAMP + 301)
    with pytest.raises(WebhookVerificationError, match="timestamp"):
        verify_webhook(SECRET, headers(), BODY, now=TIMESTAMP - 301)
    verify_webhook(SECRET, headers(), BODY, now=TIMESTAMP + 3600, tolerance=7200)


@pytest.mark.parametrize("secret", ["", "whsec_", "whsec_not base64!", "plain"])
def test_a_secret_that_is_not_base64_is_the_callers_mistake(secret):
    """A bad secret raises ValueError (not a verification failure), never repeating itself."""
    with pytest.raises(ValueError) as caught:
        verify_webhook(secret, headers(), BODY, now=TIMESTAMP)
    assert not isinstance(caught.value, WebhookVerificationError)
    assert "not base64" not in str(caught.value) and "plain" not in str(caught.value)


def sign(secret_bytes: bytes, msg_id: str, timestamp: int, body: bytes) -> str:
    mac = hmac.new(secret_bytes, f"{msg_id}.{timestamp}.".encode() + body, hashlib.sha256).digest()
    return "v1," + base64.b64encode(mac).decode()


# The reference library for Python signs what this must verify and verifies what
# this signs; it is the outside check and runs only when an interpreter that has
# it is named (make check-webhook-signature names one).
REFERENCE_SIGN = (
    "import sys, datetime; from standardwebhooks.webhooks import Webhook; "
    "print(Webhook(sys.argv[1]).sign('msg_x', datetime.datetime.fromtimestamp(int(sys.argv[3]), datetime.timezone.utc), sys.argv[2]))"
)
REFERENCE_VERIFY = (
    "import sys; from standardwebhooks.webhooks import Webhook; "
    "Webhook(sys.argv[1]).verify(sys.argv[2], {'webhook-id': 'msg_x', 'webhook-timestamp': sys.argv[3], 'webhook-signature': sys.argv[4]})"
)


@pytest.mark.skipif(not os.environ.get("NOPACS_CHECK_WEBHOOK_PYTHON"), reason="NOPACS_CHECK_WEBHOOK_PYTHON names no interpreter with the reference library")
def test_it_agrees_with_the_reference_library():
    """The reference library signs what this verifies, and accepts what this signs."""
    python = os.environ["NOPACS_CHECK_WEBHOOK_PYTHON"]
    now = 1_800_000_000
    for size in (24, 32, 64):
        key = os.urandom(size)
        secret = "whsec_" + base64.b64encode(key).decode()
        body = json.dumps({"k": os.urandom(25).hex()})
        done = subprocess.run([python, "-c", REFERENCE_SIGN, secret, body, str(now)], capture_output=True, text=True)
        assert done.returncode == 0, done.stderr
        theirs = done.stdout.strip()
        verify_webhook(secret, headers(theirs, "msg_x", now), body.encode(), now=now)
        assert sign(key, "msg_x", now, body.encode()) == theirs
        current = int(time.time())
        mine = sign(key, "msg_x", current, body.encode())
        done = subprocess.run([python, "-c", REFERENCE_VERIFY, secret, body, str(current), mine], capture_output=True, text=True)
        assert done.returncode == 0, done.stderr
        done = subprocess.run([python, "-c", REFERENCE_VERIFY, secret, body + " ", str(current), mine], capture_output=True, text=True)
        assert done.returncode != 0, "the reference library accepted a changed body"
