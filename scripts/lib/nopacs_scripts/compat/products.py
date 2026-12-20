# SPDX-License-Identifier: Apache-2.0
"""The other products of the check, each as it is delivered: Orthanc and
dcm4chee-arc in containers of this run's own (images named by digest, names
with the run's id, free ports of 127.0.0.1), and a small C-STORE SCP of
pynetdicom that keeps what comes byte for byte. dcmtk's programs are run
where they are used. Each product is spoken to through its own interface
(REST, DICOMweb, DIMSE); nothing here imports nopacs' code.
"""

import http.client
import json
import os
import re
import secrets
import socket
import socketserver
import subprocess
import threading
import time

from dicomweb_client.api import DICOMwebClient
from pydicom.uid import AllTransferSyntaxes
from pynetdicom import AE, AllStoragePresentationContexts, evt
from pynetdicom.sop_class import Verification

from nopacs_scripts.net import free_ports
from nopacs_scripts.report import Failure
from nopacs_scripts.send import Orthanc as OrthancRest

IMAGES = {
    "orthanc": "orthancteam/orthanc@sha256:06b8baab0c63cd58de5474a74b64096a82ea3f7eab2aa471e217cc48c9ae11bf",
    "arc": "dcm4che/dcm4chee-arc-psql@sha256:1021cf98440c72defdaf9dffde5a4e3a9a27ae58bab88fa7778b349daf494029",
    "postgres": "dcm4che/postgres-dcm4chee@sha256:1c494a4ba38635daec68a3c00457c3b50d2e9a4f34d0864a8fdcca027d098caa",
    "ldap": "dcm4che/slapd-dcm4chee@sha256:b49d1fc43d97ec3a2de3103a90fd65c75259426e114c67ef0f5b396fb72ec089",
}
HOST = "host.docker.internal"  # this machine, as the containers name it
REJECT_TO_DELETE = "113039%5EDCM"  # Data Retention Policy Expired, which dcm4chee asks for before it deletes

# How Orthanc says that it could not open a connection: dcmtk's words for DIMSE, curl's for DICOMweb.
NOT_CONNECTED = re.compile(r"TCP Initialization Error|[Cc]ouldn't connect|[Cc]ould not connect|Connection timed out|Timeout was reached")


class Containers:
    """The containers of one run, all on one network of its own."""

    def __init__(self, docker):
        self.docker, self.run_id, self.made = docker, "nopacs-compat-%d-%s" % (os.getpid(), secrets.token_hex(3)), []
        self.gateway = ""

    def do(self, *args, check=True, timeout=900):
        r = subprocess.run([self.docker, *args], capture_output=True, text=True, timeout=timeout)
        if check and r.returncode != 0:
            raise Failure("docker %s: %s" % (args[0], r.stderr.strip()))
        return r.stdout.strip()

    def start(self, name, image, *options):
        """Starts a container of the run; its alias on the run's network is name."""
        if not self.made:
            self.do("network", "create", self.run_id)
            self.made.append(("network", "rm", self.run_id))
        self.made.append(("rm", "-f", "-v", "%s-%s" % (self.run_id, name)))
        self.do("run", "-d", "--name", "%s-%s" % (self.run_id, name), "--network", self.run_id, "--network-alias", name, "--add-host", HOST + ":host-gateway", *options, image)

    def log(self, name):
        r = subprocess.run([self.docker, "logs", "--tail", "40", "%s-%s" % (self.run_id, name)], capture_output=True, text=True, timeout=60)
        return (r.stdout + r.stderr)[-3000:]

    def find_gateway(self, name):
        """The address this machine has for the containers: one of its own
        where Docker runs on it, or one a virtual machine answers to."""
        self.gateway = self.do("exec", "%s-%s" % (self.run_id, name), "getent", "hosts", HOST).split()[0]
        try:
            with socket.socket() as s:
                s.bind((self.gateway, 0))
        except OSError:
            self.gateway = "127.0.0.1"  # a virtual machine that hands the connection to the loopback address

    def close(self):
        for args in reversed(self.made):
            self.do(*args, check=False)
        self.made = []


class Relay:
    """Passes connections that reach the containers' gateway address on to a
    port of the loopback address, where a server that speaks plain HTTP
    listens. Where containers reach the loopback address itself, nothing is
    started and port is that server's own."""

    def __init__(self, gateway, port):
        self.port, self.server = port, None
        if gateway == "127.0.0.1":
            return

        class Pass(socketserver.BaseRequestHandler):
            def handle(handler):
                with socket.create_connection(("127.0.0.1", port)) as there:
                    back = threading.Thread(target=pump, args=(there, handler.request), daemon=True)
                    back.start()
                    pump(handler.request, there)
                    back.join()

        self.server = socketserver.ThreadingTCPServer((gateway, 0), Pass)
        self.server.daemon_threads = True
        self.port = self.server.server_address[1]
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def stop(self):
        if self.server:
            self.server.shutdown()
            self.server.server_close()


def pump(source, sink):
    """Copies a connection's bytes one way until it ends."""
    try:
        while True:
            data = source.recv(1 << 16)
            if not data:
                break
            sink.sendall(data)
        sink.shutdown(socket.SHUT_WR)
    except OSError:
        pass  # the other side is gone, which its own end of the pair reports


def wait_http(port, path, what, timeout=240):
    """Waits until a GET is answered 200."""
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            c = http.client.HTTPConnection("127.0.0.1", port, timeout=10)
            c.request("GET", path)
            if c.getresponse().status == 200:
                return
        except (OSError, http.client.HTTPException):
            pass
        time.sleep(1)
    raise Failure("%s did not answer within %d s" % (what, timeout))


class Orthanc(OrthancRest):
    """Orthanc with its DICOMweb plugin."""

    aet = "ORTHANC"

    def __init__(self, containers):
        self.rest, self.dimse = free_ports(2)
        super().__init__("http://127.0.0.1:%d" % self.rest, "")
        containers.start("orthanc", IMAGES["orthanc"], "-p", "127.0.0.1:%d:8042" % self.rest, "-p", "127.0.0.1:%d:4242" % self.dimse,
                         "-e", "DICOM_WEB_PLUGIN_ENABLED=true", "-e", "ORTHANC__AUTHENTICATION_ENABLED=false")
        wait_http(self.rest, "/system", "Orthanc")
        plugin = self.json("/plugins/dicom-web")
        self.version = "%s, DICOMweb plugin %s" % (self.json("/system")["Version"], plugin["Version"])

    def ask(self, method, path, body=None):
        """(True, the answer) or (False, what Orthanc says went wrong). A
        connection Orthanc could not open is tried again, twice at most: the
        virtual machine that runs the containers now and then drops one. A
        refusal of the peer is an answer and is not."""
        said = ""
        for _ in range(3):
            try:
                data = self.request(method, path, None if body is None else json.dumps(body))
                return True, json.loads(data) if data.strip() else {}
            except RuntimeError as e:
                said = str(e)
            if not NOT_CONNECTED.search(said):
                break
        return False, said

    def load(self, files):
        """Gives Orthanc the files over its own REST API; returns {SOP
        Instance UID: Orthanc's id}."""
        self.clear()
        for f in files:
            with open(f.path, "rb") as fh:
                self.request("POST", "/instances", fh.read())
        return self.instances()[0]

    def holds(self, out):
        """Writes every file Orthanc holds to out; returns {SOP Instance UID: path}."""
        os.makedirs(out, exist_ok=True)
        paths = {}
        for uid, oid in self.instances()[0].items():
            paths[uid] = os.path.join(out, uid + ".dcm")
            with open(paths[uid], "wb") as f:
                f.write(self.file(oid))
        return paths


class Dcm4chee:
    """dcm4chee-arc-light with the LDAP and Postgres images it is delivered
    with, its configuration as shipped but for the peers it is told of."""

    aet = "DCM4CHEE"

    def __init__(self, containers):
        self.http, self.dimse = free_ports(2)
        self.base = "/dcm4chee-arc"
        password = secrets.token_hex(12)
        login = ["-e", "POSTGRES_DB=pacsdb", "-e", "POSTGRES_USER=pacs", "-e", "POSTGRES_PASSWORD=" + password]
        containers.start("ldap", IMAGES["ldap"])
        containers.start("db", IMAGES["postgres"], *login)
        containers.start("arc", IMAGES["arc"], "-p", "127.0.0.1:%d:8080" % self.http, "-p", "127.0.0.1:%d:11112" % self.dimse, *login,
                         "-e", "WILDFLY_WAIT_FOR=ldap:389 db:5432")
        wait_http(self.http, self.base + "/aets", "dcm4chee-arc")
        self.version = containers.do("exec", containers.run_id + "-arc", "printenv", "DCM4CHEE_ARC_VERSION")

    def url(self, aet=None):
        """The DICOMweb service of one of its AE titles."""
        return "http://127.0.0.1:%d%s/aets/%s/rs" % (self.http, self.base, aet or self.aet)

    def request(self, method, path, body=None, accept="*/*"):
        """(HTTP status, body) of a request to its REST services."""
        c = http.client.HTTPConnection("127.0.0.1", self.http, timeout=120)
        try:
            c.request(method, self.base + path, None if body is None else json.dumps(body), {"Content-Type": "application/json", "Accept": accept})
            r = c.getresponse()
            return r.status, r.read()
        finally:
            c.close()

    def know(self, aet, port):
        """Adds a peer to its configuration: an AE title at a port of this machine."""
        status, said = self.request("POST", "/devices/" + aet.lower(), {
            "dicomDeviceName": aet.lower(), "dicomInstalled": True,
            "dicomNetworkConnection": [{"cn": "dicom", "dicomHostname": HOST, "dicomPort": port}],
            "dicomNetworkAE": [{"dicomAETitle": aet, "dicomAssociationInitiator": True, "dicomAssociationAcceptor": True,
                                "dicomNetworkConnectionReference": ["/dicomNetworkConnection/0"]}]})
        if status not in (200, 201, 204):
            raise Failure("dcm4chee-arc does not take the peer %s: HTTP %d %s" % (aet, status, said[:200]))

    def studies(self, aet="AS_RECEIVED"):
        """The Study Instance UIDs it answers as one of its AE titles."""
        status, body = self.request("GET", "/aets/%s/rs/studies?includefield=0020000D" % aet, accept="application/dicom+json")
        return [r["0020000D"]["Value"][0] for r in json.loads(body)] if status == 200 else []

    def clear(self):
        """Deletes every study for good, as its own pages do: rejected first."""
        for study in self.studies():
            path = "/aets/%s/rs/studies/%s" % (self.aet, study)
            self.request("POST", "%s/reject/%s" % (path, REJECT_TO_DELETE))
            status, said = self.request("DELETE", path)
            if status != 204:
                raise Failure("dcm4chee-arc does not delete a study: HTTP %d %s" % (status, said[:200]))

    def client(self, aet=None):
        return DICOMwebClient(url=self.url(aet))

    def holds(self, out):
        """Writes every file it holds, in the syntax it is stored in, to out;
        returns {SOP Instance UID: path}."""
        return retrieve_all(self.client("AS_RECEIVED"), self.studies(), out)


def retrieve_all(client, studies, out):
    """WADO-RS of whole studies by dicomweb-client, each instance in the
    syntax it is stored in (PS3.18 8.7.3.5.2); returns {SOP Instance UID: path}."""
    os.makedirs(out, exist_ok=True)
    paths = {}
    for study in studies:
        for ds in client.retrieve_study(study, media_types=(("application/dicom", "*"),)):
            uid = str(ds.SOPInstanceUID)
            paths[uid] = os.path.join(out, uid + ".dcm")
            ds.save_as(paths[uid], enforce_file_format=True)
    return paths


class Scp:
    """A C-STORE SCP of pynetdicom that takes every storage class in every
    transfer syntax and keeps each instance as it came."""

    def __init__(self, port, aet):
        self.port, self.aet, self.out, self.lock = port, aet, "", threading.Lock()
        ae = AE(ae_title=aet)
        ae.add_supported_context(Verification)
        for cx in AllStoragePresentationContexts:
            ae.add_supported_context(cx.abstract_syntax, AllTransferSyntaxes)
        self.server = ae.start_server(("127.0.0.1", port), block=False, evt_handlers=[(evt.EVT_C_STORE, self._store), (evt.EVT_C_ECHO, lambda e: 0x0000)])

    def keep_in(self, out):
        """From now on what comes is kept in out, a new directory."""
        os.makedirs(out)
        with self.lock:
            self.out, self.paths = out, {}

    def _store(self, event):
        uid = str(event.request.AffectedSOPInstanceUID)
        with self.lock:
            self.paths[uid] = os.path.join(self.out, uid + ".dcm")
            with open(self.paths[uid], "wb") as f:
                f.write(event.encoded_dataset())
        return 0x0000

    def stop(self):
        self.server.shutdown()

