# SPDX-License-Identifier: Apache-2.0
"""A platform's webhook endpoint, written with the Standard Webhooks reference
library (the standardwebhooks package) and the standard library alone, for
the outside check of NoPACs' webhook delivery against a real server:

    webhook-receiver.py <port> <secret file> <count> <seconds> <out file> [--any-times]

It listens on 127.0.0.1:<port> over plain HTTP and verifies every request's
webhook-id, webhook-timestamp and webhook-signature over the exact body with
the library; a request that does not verify is answered 401 and fails the
check. It answers the first verified request 500, so the server must deliver
that event again, with the same webhook-id, before any event after it, and
every later one 204. It keeps each delivery once by its webhook-id (at least
once: a repeat is counted, not kept), checks that the events kept arrive in
the order of their times (not with --any-times, for a feed whose times are
not in its order: the caller then compares the cursors kept with the feed)
and that no event arrives after one later in the feed has been delivered,
and stops when it has kept <count> events or after <seconds>. It writes the
kept events to <out file>, one JSON line each (id, type, cursor, time, the
body's data.tenant and the event as delivered), and
prints "kept <n> repeats <r> refused <x>". Any disagreement exits with
status 1 and a reason on standard error.
"""

import json
import threading
import time
from datetime import datetime
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from standardwebhooks.webhooks import Webhook, WebhookVerificationError

from nopacs_scripts.report import failing

fail = failing("check-webhook-receiver: ")


def moment(text):
    """An event's time, RFC 3339 as protobuf's JSON writes it, as a datetime."""
    return datetime.fromisoformat(text.replace("Z", "+00:00"))


class State:
    """What the endpoint saw, shared by its request threads."""

    def __init__(self, hook, count):
        self.hook = hook
        self.count = count
        self.lock = threading.Lock()
        self.kept = []
        self.ids = set()
        self.repeats = 0
        self.refused = 0
        self.answered_500 = False
        self.failed_id = None
        self.retried = False
        self.problems = []
        self.any_times = False
        self.done = threading.Event()

    def take(self, headers, body):
        """The status to answer a request with, recording what it carried."""
        try:
            delivery = self.hook.verify(body, headers)
        except WebhookVerificationError as e:
            with self.lock:
                self.refused += 1
                self.problems.append("a request did not verify: " + str(e))
            return 401
        msg_id = headers.get("webhook-id", "")
        with self.lock:
            if not self.answered_500:
                self.answered_500 = True
                self.failed_id = msg_id
                return 500
            if msg_id == self.failed_id and not self.kept:
                self.retried = True
            if msg_id in self.ids:
                self.repeats += 1
                return 204
            event = delivery["data"]["event"]
            entry = {"id": msg_id, "type": delivery["type"], "cursor": event.get("cursor", ""), "time": event.get("time", ""),
                     "tenant": delivery["data"].get("tenant", ""), "event": event}
            if not self.any_times and self.kept and moment(entry["time"]) < moment(self.kept[-1]["time"]):
                self.problems.append("an event arrived after a later one: " + entry["time"] + " after " + self.kept[-1]["time"])
            self.ids.add(msg_id)
            self.kept.append(entry)
            if len(self.kept) >= self.count:
                self.done.set()
            return 204


def handler_for(state):
    """The request handler class over state."""

    class Handler(BaseHTTPRequestHandler):
        def do_POST(self):
            body = self.rfile.read(int(self.headers.get("Content-Length", "0")))
            status = state.take({k.lower(): v for k, v in self.headers.items()}, body)
            self.send_response(status)
            self.send_header("Content-Length", "0")
            self.end_headers()

        def log_message(self, *args):
            pass

    return Handler


def main(argv):
    """Runs the endpoint until it kept count events or the time is up."""
    if len(argv) not in (5, 6) or (len(argv) == 6 and argv[5] != "--any-times"):
        fail("usage: webhook-receiver.py <port> <secret file> <count> <seconds> <out file> [--any-times]")
    port, secret_file, count, seconds, out_file = int(argv[0]), argv[1], int(argv[2]), float(argv[3]), argv[4]
    with open(secret_file) as f:
        hook = Webhook(f.read().strip())
    state = State(hook, count)
    # The installation's feed is in commit order while each event's time is
    # its audit entry's, when the change was asked for, so two changes
    # committed close together may carry times out of that order: there
    # the caller compares the order kept with the feed's own.
    state.any_times = len(argv) == 6
    server = ThreadingHTTPServer(("127.0.0.1", port), handler_for(state))
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    state.done.wait(seconds)
    # A moment more, so a repeat in flight is counted, not lost.
    time.sleep(0.5)
    server.shutdown()
    with open(out_file, "w") as f:
        for entry in state.kept:
            f.write(json.dumps(entry) + "\n")
    print("kept " + str(len(state.kept)) + " repeats " + str(state.repeats) + " refused " + str(state.refused) +
          " retried-with-same-id " + str(state.retried))
    if state.problems:
        fail("; ".join(state.problems))
    if len(state.kept) < count:
        fail("kept " + str(len(state.kept)) + " events in " + str(seconds) + " s, want " + str(count))
    if not state.retried:
        fail("the event answered 500 was not delivered again, first, with its webhook-id")
