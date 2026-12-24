# SPDX-License-Identifier: Apache-2.0
"""The opt-in retry of ordinary calls: which calls may be sent again, and when."""

import functools
import importlib
from dataclasses import dataclass
from typing import Any, Optional

import grpc

from nopacs.errors import Error

# MethodOptions.IdempotencyLevel (google/protobuf/descriptor.proto): 0 is
# IDEMPOTENCY_UNKNOWN, 1 NO_SIDE_EFFECTS, 2 IDEMPOTENT.
_NO_SIDE_EFFECTS = 1
_IDEMPOTENT = 2

# The wait before the next call of an error that names no delay, doubled at
# each retry.
_FIRST_WAIT = 0.2


@dataclass(frozen=True)
class Retry:
    """How a client sends an ordinary call again after the server could not answer it.

    Pass it as ``Client(..., retry=Retry(attempts=3, max_wait=30))``. Without
    it, no call is sent twice.

    A unary call is sent again only when sending it twice is safe: its method
    carries ``idempotency_level`` NO_SIDE_EFFECTS or IDEMPOTENT in the contract
    (every read, and every delete or set that a repeat leaves as it was), or its
    request carries a non-empty ``idempotency_key`` (a Create the server then
    answers once however often it is sent). A call that makes something with no
    key is never repeated: the first attempt may have been made when its answer
    was lost.

    The call is sent again only after UNAVAILABLE, or after any error that
    carries a ``RetryInfo`` delay (a server that is busy or being rebuilt). That
    delay is waited out; an error without one waits 0.2 seconds, doubling at
    each retry. A server stream is never repeated by this: ``Client.follow_events``
    resumes the one stream that matters, from its last cursor.

    Attributes:
        attempts: the most times one call is made, the first included; 1 is no
            retry.
        max_wait: the most seconds all the waits of one call may add up to. A
            wait that would pass it raises the error that asked for it instead.
    """

    attempts: int = 3
    max_wait: float = 30.0

    def __post_init__(self):
        if self.attempts < 1:
            raise ValueError("attempts is at least 1")
        if self.max_wait < 0:
            raise ValueError("max_wait is not negative")

    def wait_for(self, err: Error, made: int, waited: float) -> Optional[float]:
        """Seconds to wait before call number ``made + 1``, or None when the error ends the call.

        ``made`` calls were made and ``waited`` seconds spent waiting so far.
        """
        if made >= self.attempts:
            return None
        if err.retry_delay is not None:
            wait = err.retry_delay.total_seconds()
        elif err.code == grpc.StatusCode.UNAVAILABLE:
            wait = _FIRST_WAIT * 2 ** (made - 1)
        else:
            return None
        if waited + wait > self.max_wait:
            return None
        return wait


@functools.lru_cache(maxsize=None)
def _service_of(pb2_module: str, service: str) -> Any:
    """The service descriptor of a generated module, read once."""
    return importlib.import_module(pb2_module).DESCRIPTOR.services_by_name[service]


def may_repeat(pb2_module: str, service: str, method: str, request: Any) -> bool:
    """Say whether the contract allows the call to be sent twice.

    True for a method whose ``idempotency_level`` is NO_SIDE_EFFECTS or
    IDEMPOTENT, and for a request that carries a non-empty ``idempotency_key``.
    The level is read from the generated descriptor, not from a list of names.
    """
    descriptor = _service_of(pb2_module, service).methods_by_name.get(method)
    if descriptor is None:
        return False
    if descriptor.GetOptions().idempotency_level in (_NO_SIDE_EFFECTS, _IDEMPOTENT):
        return True
    return bool(getattr(request, "idempotency_key", ""))
