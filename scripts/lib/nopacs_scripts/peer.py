# SPDX-License-Identifier: Apache-2.0
"""A DICOM peer made with pynetdicom, for checks that need another node to talk to.

It answers Verification, answers Study Root C-FIND from a list of datasets it
is given, and stores every instance sent to it (C-STORE) in a directory. It
records each request's identifier (as pydicom reads it) and each file it
received, so a check can say exactly what NoPACs asked or sent. It runs on its
own thread inside this process; stop() ends it.
"""

import os
import threading

from pydicom.dataset import Dataset
from pydicom.uid import AllTransferSyntaxes
from pynetdicom import AE, AllStoragePresentationContexts, evt
from pynetdicom.sop_class import StudyRootQueryRetrieveInformationModelFind, Verification


def identifier_keys(ds):
    """An identifier as {keyword: value as text}; an empty value is ''."""
    return {el.keyword or str(el.tag): ("" if el.value is None else str(el.value)) for el in ds}


class Peer:
    """A listening DICOM node on 127.0.0.1.

    matches is the list of datasets a C-FIND is answered with (every request is
    answered with all of them; the checks that use it send a query that
    matches). echoes, finds and stores record what arrived.
    """

    def __init__(self, port, aet="PEER", store_dir=None, matches=()):
        self.port, self.aet = port, aet
        self.store_dir = store_dir
        self.matches = list(matches)
        self.echoes = []   # the calling AE title of each C-ECHO
        self.finds = []    # {"caller": AE title, "keys": identifier_keys(identifier)} of each C-FIND
        self.stores = []   # paths of the files stored, in arrival order
        self.lock = threading.Lock()
        self.server = None

    def start(self):
        """Starts listening; returns when the port is bound."""
        ae = AE(ae_title=self.aet)
        ae.add_supported_context(Verification)
        ae.add_supported_context(StudyRootQueryRetrieveInformationModelFind)
        for cx in AllStoragePresentationContexts:
            ae.add_supported_context(cx.abstract_syntax, AllTransferSyntaxes)
        handlers = [(evt.EVT_C_ECHO, self._echo), (evt.EVT_C_FIND, self._find)]
        if self.store_dir:
            os.makedirs(self.store_dir, exist_ok=True)
            handlers.append((evt.EVT_C_STORE, self._store))
        self.server = ae.start_server(("127.0.0.1", self.port), block=False, evt_handlers=handlers)

    def stop(self):
        """Stops listening and closes its associations."""
        if self.server is not None:
            self.server.shutdown()
            self.server = None

    def _echo(self, event):
        with self.lock:
            self.echoes.append(event.assoc.requestor.ae_title.strip())
        return 0x0000

    def _find(self, event):
        with self.lock:
            self.finds.append({"caller": event.assoc.requestor.ae_title.strip(), "keys": identifier_keys(event.identifier)})
        for ds in self.matches:
            yield 0xFF00, ds
        yield 0x0000, None

    def _store(self, event):
        ds = event.dataset
        ds.file_meta = event.file_meta
        path = os.path.join(self.store_dir, "%s.dcm" % ds.SOPInstanceUID)
        ds.save_as(path, enforce_file_format=True)
        with self.lock:
            self.stores.append(path)
        return 0x0000


def study_match(patient_id="", patient_name="", study_uid="1.2.3"):
    """A dataset a peer may answer a study-level C-FIND with."""
    ds = Dataset()
    ds.QueryRetrieveLevel = "STUDY"
    ds.PatientID, ds.PatientName, ds.StudyInstanceUID = patient_id, patient_name, study_uid
    return ds
