# SPDX-License-Identifier: Apache-2.0
"""A Query/Retrieve caller that leaves in the middle of a C-FIND: it asks
for every study, reads three answers, and then aborts the association
(A-ABORT, as a viewer's stop button does), drops its connection without
one, reset (RST) or closed (FIN), or stops taking anything while its
connection stays open (its process stopped, as a hung viewer is).

Usage: qr-drop.py <port> abort|rst|fin|stop

It calls the AE title ARCHIVE at 127.0.0.1 as VIEWER. It prints how many
answers it read, and leaves at once, closing nothing else on its way; with
"stop" it stops its own process, which whoever started it then kills.
"""
import os
import signal
import socket
import struct

from pydicom.dataset import Dataset
from pynetdicom import AE
from pynetdicom.sop_class import StudyRootQueryRetrieveInformationModelFind as FIND

# How many answers the caller reads before it leaves.
ANSWERS = 3


def leave(assoc, mode):
    """Ends the association as mode says: an A-ABORT, or the socket closed
    under it, with a reset (SO_LINGER 0) or a FIN."""
    if mode == "abort":
        assoc.abort()
        return
    sock = assoc.dul.socket.socket
    if mode == "rst":
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
    sock.close()


def main(argv):
    port, mode = int(argv[0]), argv[1]
    if mode not in ("abort", "rst", "fin", "stop"):
        print("the mode is abort, rst, fin or stop")
        return 2
    ae = AE(ae_title="VIEWER")
    ae.add_requested_context(FIND)
    assoc = ae.associate("127.0.0.1", port, ae_title="ARCHIVE")
    if not assoc.is_established:
        print("the association was not established")
        return 1
    ds = Dataset()
    ds.QueryRetrieveLevel = "STUDY"
    ds.StudyInstanceUID = ""
    n = 0
    for _status, _ident in assoc.send_c_find(ds, FIND):
        n += 1
        if n == ANSWERS:
            break
    if mode == "stop":
        # Every thread of the process stops, its reader of the socket too,
        # so the server's answers fill the connection's buffers.
        print("stopped after", n, flush=True)
        os.kill(os.getpid(), signal.SIGSTOP)
        os._exit(0)
    leave(assoc, mode)
    print("left after", n, flush=True)
    # The process ends here, so pynetdicom's own threads close nothing more
    # that the server would see as a polite end.
    os._exit(0)
