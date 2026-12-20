# SPDX-License-Identifier: Apache-2.0
"""Every way an image goes into nopacs and out of it, each driven by the
product at the other end. A function here moves the files one by one (or study
by study, which is the same here) and returns {SOP Instance UID: path} of what
stands at the far end and {SOP Instance UID: why} of what does not; judging
them is checks.compatibility's.
"""

import os
import re
import socket
import subprocess
import time

import requests
from dicomweb_client.api import DICOMwebClient
from pydicom import dcmread
from pydicom.dataset import Dataset
from pynetdicom import AE, _config, evt
from pynetdicom.sop_class import StudyRootQueryRetrieveInformationModelGet, StudyRootQueryRetrieveInformationModelMove

from nopacs_scripts.checks.qr_scu import build_role
from nopacs_scripts.proc import store_successes
from nopacs_scripts.compat.host import MAIN
from nopacs_scripts.compat.products import retrieve_all
from nopacs_scripts.report import Failure

# A file sent from its path goes as the bytes it has, not decoded and encoded again.
_config.STORE_SEND_CHUNKED_DATASET = True

# The option of dcmtk's programs that proposes or prefers a transfer syntax;
# dcmtk has none for High-Throughput JPEG 2000.
DCMTK = {
    "1.2.840.10008.1.2": "i", "1.2.840.10008.1.2.1": "e", "1.2.840.10008.1.2.2": "b", "1.2.840.10008.1.2.1.99": "d", "1.2.840.10008.1.2.5": "r",
    "1.2.840.10008.1.2.4.50": "y", "1.2.840.10008.1.2.4.51": "x", "1.2.840.10008.1.2.4.70": "s", "1.2.840.10008.1.2.4.80": "t",
    "1.2.840.10008.1.2.4.81": "u", "1.2.840.10008.1.2.4.90": "v", "1.2.840.10008.1.2.4.91": "w",
}


def tool(args, name, *rest, timeout=170):
    """Runs one of dcmtk's programs; returns (exit status, its output)."""
    r = subprocess.run([os.path.join(args.dcmtk, name), *rest], capture_output=True, text=True, errors="replace", timeout=timeout)
    return r.returncode, r.stdout + r.stderr


def last_words(out):
    """The last error or warning a program of dcmtk printed."""
    said = [x[3:].strip() for x in out.splitlines() if x[:2] in ("E:", "F:", "W:") and x[3:].strip()]
    return said[-1][:160] if said else out.strip()[-160:]


def associate(calling, port, called, contexts, roles=(), handlers=()):
    """An association of pynetdicom with contexts of exactly the (SOP class,
    transfer syntaxes) given."""
    ae = AE(ae_title=calling)
    ae.acse_timeout, ae.dimse_timeout, ae.network_timeout = 30, 120, 120
    for cls, syntaxes in contexts:
        ae.add_requested_context(cls, syntaxes)
    return ae.associate("127.0.0.1", port, ae_title=called, ext_neg=list(roles), evt_handlers=list(handlers))


def insist(attempt, times=3):
    """Calls attempt, which returns "" or why it failed, until it succeeds,
    at most times times. Only for what a container connects to here: the
    network of a virtual machine that runs the containers now and then drops
    a connection being opened, which a product reports as a failed send. A
    refusal is answered the same every time, so it still comes out."""
    why = attempt()
    for _ in range(times - 1):
        if not why:
            break
        why = attempt()
    return why


def collect(files, attempt):
    """{SOP Instance UID: why} of the files an attempt (insist) fails for."""
    out = {f.sop: insist(lambda f=f: attempt(f)) for f in files}
    return {uid: why for uid, why in out.items() if why}


# ---- C-STORE and STOW-RS from a tool ----

def storescu(args, port, called, files):
    """dcmtk's storescu, an association for each file."""
    why = {}
    for f in files:
        if f.syntax not in DCMTK:
            why[f.sop] = "not sent: dcmtk proposes no such transfer syntax"
            continue
        _, out = tool(args, "storescu", "-v", "-R", "-x" + DCMTK[f.syntax], "-aet", "STORESCU", "-aec", called, "127.0.0.1", str(port), f.path)
        if store_successes(out) != 1:
            why[f.sop] = last_words(out)
    return why


def pynetdicom_store(port, called, files):
    """pynetdicom, an association for each file with its own class and
    syntax, the data set sent as it is in the file."""
    why = {}
    for f in files:
        assoc = associate("PYNET", port, called, [(f.cls, [f.syntax])])
        if not assoc.is_established:
            # Nothing else was proposed, so the peer aborts or rejects when it takes no context.
            why[f.sop] = "presentation context not accepted"
            continue
        status = assoc.send_c_store(f.path)
        assoc.release()
        if status.get("Status") != 0x0000:
            why[f.sop] = "C-STORE status %04XH" % status.Status if "Status" in status else "no C-STORE status"
    return why


def web_client(url, key, files):
    """dicomweb-client's STOW-RS, a request for each file."""
    client, why = DICOMwebClient(url=url, headers={"Authorization": "Bearer " + key}), {}
    for f in files:
        try:
            client.store_instances([dcmread(f.path)])
        except requests.HTTPError as e:
            why[f.sop] = "HTTP %d" % e.response.status_code
    return why


# ---- from the archives ----

def orthanc_sends(orthanc, files, port, host):
    """Orthanc's C-STORE to nopacs, asked of its REST API."""
    ids = orthanc.instances()[0]
    orthanc.ask("PUT", "/modalities/nopacs", {"AET": "NOPACS", "Host": host, "Port": port})

    def send(f):
        ok, said = orthanc.ask("POST", "/modalities/nopacs/store", {"Resources": [ids[f.sop]], "Synchronous": True})
        return "" if ok and not said.get("FailedInstancesCount") else str(said)[:200]
    return collect(files, send)


def orthanc_web_server(orthanc, url, key):
    """Tells Orthanc's DICOMweb plugin of nopacs, with a key to send."""
    return orthanc.ask("PUT", "/dicom-web/servers/nopacs", {"Url": url, "HttpHeaders": {"Authorization": "Bearer " + key}})


def orthanc_stows(orthanc, files):
    """STOW-RS by Orthanc's DICOMweb plugin."""
    ids = orthanc.instances()[0]

    def send(f):
        ok, said = orthanc.ask("POST", "/dicom-web/servers/nopacs/stow", {"Resources": [ids[f.sop]], "Synchronous": True})
        return "" if ok else str(said)[:200]
    return collect(files, send)


def dcm4chee_sends(args, dcm4chee, files):
    """dcm4chee-arc's C-STORE to nopacs, the sub-operations of a C-MOVE that
    dcmtk's movescu asks it for."""
    def send(f):
        code, out = tool(args, "movescu", "-v", "-S", "-aet", "STORESCU", "-aec", dcm4chee.aet, "-aem", "NOPACS", "-k", "QueryRetrieveLevel=STUDY",
                         "-k", "StudyInstanceUID=" + f.study, "127.0.0.1", str(dcm4chee.dimse))
        return last_words(out) if code or "Received Final Move Response (Success)" not in out else ""
    return collect(files, send)


# ---- retrieves from nopacs ----

def files_in(folder):
    """{SOP Instance UID: path} of the DICOM files of a directory."""
    paths = (os.path.join(folder, n) for n in os.listdir(folder))
    return {str(dcmread(p, stop_before_pixels=True).SOPInstanceUID): p for p in paths}


def movescu(args, p, files, out):
    """dcmtk's movescu, which is the destination too."""
    os.makedirs(out)
    why = {}
    for f in files:
        code, said = tool(args, "movescu", "-v", "-S", "+B", "-aet", "STORESCU", "-aec", "NOPACS", "-aem", "MOVESCU", "+P", str(p.move_port), "-od", out,
                          "-k", "QueryRetrieveLevel=STUDY", "-k", "StudyInstanceUID=" + f.study, "127.0.0.1", str(p.ports[MAIN]))
        if code:
            why[f.sop] = last_words(said)
    return files_in(out), why


def getscu(args, p, files, out):
    """dcmtk's getscu, with the context sets it proposes by itself."""
    os.makedirs(out)
    why = {}
    for f in files:
        code, said = tool(args, "getscu", "-v", "-S", "+B", "-aet", "STORESCU", "-aec", "NOPACS", "-od", out, "-k", "QueryRetrieveLevel=STUDY",
                          "-k", "StudyInstanceUID=" + f.study, "127.0.0.1", str(p.ports[MAIN]))
        if code or not re.search(r"Final.*Success|Success", said):
            why[f.sop] = last_words(said)
    return files_in(out), why


def storescp(args, p, rows, out):
    """nopacs sends every study to dcmtk's storescp, which takes every
    transfer syntax it knows and keeps the bytes as they come."""
    os.makedirs(out)
    server = subprocess.Popen([os.path.join(args.dcmtk, "storescp"), "+xa", "-pm", "+B", "-aet", "STORESCP", "-od", out, str(p.storescp_port)],
                              stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        if not waits_on(p.storescp_port):
            raise Failure("storescp does not listen")
        why = p.send_all("storescp", rows)
    finally:
        server.terminate()
        server.wait(30)
    return files_in(out), why


def waits_on(port, timeout=20):
    """Whether something listens on a port of this machine within a time."""
    deadline = time.time() + timeout
    while time.time() < deadline:
        with socket.socket() as s:
            if s.connect_ex(("127.0.0.1", port)) == 0:
                return True
        time.sleep(0.2)
    return False


def study_identifier(study):
    """The identifier of a retrieve of one study."""
    ds = Dataset()
    ds.QueryRetrieveLevel, ds.StudyInstanceUID = "STUDY", study
    return ds


def final_status(answers):
    """The last status of a retrieve, or None when none came."""
    statuses = [s.Status for s, _ in answers if "Status" in s]
    return statuses[-1] if statuses else None


def pynetdicom_move(p, scp, files, out):
    """pynetdicom's C-MOVE, to its own C-STORE SCP."""
    scp.keep_in(out)
    why, model = {}, StudyRootQueryRetrieveInformationModelMove
    assoc = associate("PYNET", p.ports[MAIN], "NOPACS", [(model, ["1.2.840.10008.1.2.1"])])
    for f in files:
        status = final_status(assoc.send_c_move(study_identifier(f.study), scp.aet, model))
        if status != 0x0000:
            why[f.sop] = "C-MOVE ended %s" % (None if status is None else "%04XH" % status)
    assoc.release()
    return dict(scp.paths), why


def pynetdicom_get(p, files, out):
    """pynetdicom's C-GET, proposing each file's own class and syntax."""
    os.makedirs(out)
    paths, why, model = {}, {}, StudyRootQueryRetrieveInformationModelGet

    def on_store(event):
        uid = str(event.request.AffectedSOPInstanceUID)
        paths[uid] = os.path.join(out, uid + ".dcm")
        with open(paths[uid], "wb") as fh:
            fh.write(event.encoded_dataset())
        return 0x0000

    for f in files:
        assoc = associate("PYNET", p.ports[MAIN], "NOPACS", [(model, ["1.2.840.10008.1.2.1"]), (f.cls, [f.syntax])], [build_role(f.cls)], [(evt.EVT_C_STORE, on_store)])
        status = final_status(assoc.send_c_get(study_identifier(f.study), model)) if assoc.is_established else None
        if status != 0x0000:
            why[f.sop] = "C-GET ended %s" % (None if status is None else "%04XH" % status)
        if assoc.is_established:
            assoc.release()
    return paths, why


def orthanc_retrieves(orthanc, files, port, host, method, out):
    """Orthanc finds each study in nopacs and retrieves it, by C-MOVE or C-GET."""
    orthanc.clear()
    orthanc.ask("PUT", "/modalities/nopacs", {"AET": "NOPACS", "Host": host, "Port": port, "RetrieveMethod": method})

    def retrieve(f):
        ok, query = orthanc.ask("POST", "/modalities/nopacs/query", {"Level": "Study", "Query": {"StudyInstanceUID": f.study}})
        if ok:
            ok, query = orthanc.ask("POST", "/queries/%s/retrieve" % query["ID"], {"TargetAet": orthanc.aet, "Synchronous": True})
        if ok:
            return ""
        status = re.search(r"DIMSE status 0x([0-9A-F]{4})", str(query))
        return "%s status %sH" % (method, status.group(1)) if status else str(query)[:200]
    why = collect(files, retrieve)
    return orthanc.holds(out), why


def orthanc_wado(orthanc, files, out):
    """Orthanc's DICOMweb plugin retrieves each study by WADO-RS."""
    orthanc.clear()

    def retrieve(f):
        ok, said = orthanc.ask("POST", "/dicom-web/servers/nopacs/retrieve", {"Resources": [{"Study": f.study}], "Synchronous": True})
        return "" if ok else str(said)[:200]
    why = collect(files, retrieve)
    return orthanc.holds(out), why


def web_client_retrieve(url, key, files, out):
    """dicomweb-client's WADO-RS, each instance in the syntax it is stored in."""
    return retrieve_all(DICOMwebClient(url=url, headers={"Authorization": "Bearer " + key}), [f.study for f in files], out), {}
