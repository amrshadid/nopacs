# SPDX-License-Identifier: Apache-2.0
"""Checking that a webhook delivery came from the server (Standard Webhooks)."""

import base64
import binascii
import hashlib
import hmac
import time
from collections.abc import Mapping
from typing import Optional, Union

_SECRET_PREFIX = "whsec_"
# Five minutes either way keeps a captured delivery from being replayed later
# and still allows for clocks that differ by a little.
DEFAULT_TOLERANCE = 300.0


class WebhookVerificationError(ValueError):
    """A delivery that cannot be trusted: answer it with a 4xx and do not act on it.

    The message says which check failed and never repeats the secret or the
    signatures.
    """


def verify_webhook(
    secret: str,
    headers: Mapping[str, str],
    body: Union[bytes, str],
    *,
    tolerance: float = DEFAULT_TOLERANCE,
    now: Optional[float] = None,
) -> None:
    """Check one delivery's signature and age; return when it is good.

    The signature is ``v1,`` and the base64 of HMAC-SHA256, keyed with the
    secret's bytes, over ``<webhook-id>.<webhook-timestamp>.<body>``, with the
    body exactly as received: do not parse and re-encode it first. During a
    secret's rotation a delivery carries two signatures separated by a space,
    and either one verifies.

    Args:
        secret: the webhook's secret as the server showed it, ``whsec_`` and
            standard base64 (the prefix may be left off).
        headers: the request's headers; names are matched without regard to
            case. ``webhook-id``, ``webhook-timestamp`` and
            ``webhook-signature`` are read.
        body: the request body's bytes (a str is taken as UTF-8).
        tolerance: seconds the delivery's timestamp may differ from the clock,
            either way.
        now: the time to compare with, in Unix seconds; the clock by default.

    Raises:
        WebhookVerificationError: a header is missing or malformed, the
            timestamp is outside the tolerance, or no signature matches.
        ValueError: the secret is not ``whsec_`` and base64 (a mistake of the
            caller's, not of the delivery).
    """
    key = _secret_bytes(secret)
    lowered = {name.lower(): value for name, value in headers.items()}
    try:
        msg_id = lowered["webhook-id"]
        timestamp = lowered["webhook-timestamp"]
        signatures = lowered["webhook-signature"]
    except KeyError as missing:
        raise WebhookVerificationError(f"the delivery has no {missing.args[0]} header") from None
    if not msg_id:
        raise WebhookVerificationError("the delivery's webhook-id is empty")
    if not (timestamp.isascii() and timestamp.isdigit()) or len(timestamp) > 15:
        raise WebhookVerificationError("the delivery's webhook-timestamp is not Unix seconds")
    current = time.time() if now is None else now
    if abs(current - int(timestamp)) > tolerance:
        raise WebhookVerificationError("the delivery's timestamp is too far from the clock")
    raw = body.encode("utf-8") if isinstance(body, str) else bytes(body)
    mac = hmac.new(key, f"{msg_id}.{timestamp}.".encode() + raw, hashlib.sha256).digest()
    for candidate in signatures.split(" "):
        version, _, value = candidate.partition(",")
        if version != "v1":
            continue
        try:
            given = base64.b64decode(value, validate=True)
        except (binascii.Error, ValueError):
            continue
        if hmac.compare_digest(given, mac):
            return
    raise WebhookVerificationError("no signature of the delivery matches")


def _secret_bytes(secret: str) -> bytes:
    """Decode a secret's text to the bytes that key the HMAC."""
    text = secret[len(_SECRET_PREFIX) :] if secret.startswith(_SECRET_PREFIX) else secret
    try:
        key = base64.b64decode(text, validate=True)
    except (binascii.Error, ValueError):
        raise ValueError("a webhook secret is whsec_ and standard base64") from None
    if not key:
        raise ValueError("a webhook secret is whsec_ and standard base64")
    return key
