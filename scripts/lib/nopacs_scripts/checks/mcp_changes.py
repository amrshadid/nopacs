# SPDX-License-Identifier: Apache-2.0
"""The changing tools of "nopacs mcp" against a real server, with a masked
admin key, spoken to as an assistant's host speaks: one JSON-RPC message a
line on the program's standard input and output.

Usage: mcp-changes.py GO DCMTK_DIR [PYDICOM_TEST_FILES]

It builds both programs, starts a server of its own on loopback, and as the
local operator makes a tenant with a directory storage, a DIMSE receiver, a
sender, a held file (a synthetic file with no Patient ID, sent by dcmtk's
storescu, which de-identification cannot name a patient for) and a masked key
that is admin on the tenant. Then, through "nopacs mcp" with that key:

  - a setting changed (and delete.grace refused to the masked key): the preview shows the value before and after and
    changes nothing; the token changes it; the same token again, a token for
    other arguments and a made-up token are refused;
  - a storage tested (a command that reads runs at once; adding one chooses
    where the archive's bytes go, so the local operator added it);
  - a receiver's quiet period changed, previewed with the value held now;
  - a forward to the sender, which chooses where data goes, refused by the
    server with its reason after the confirm;
  - a retention rule added;
  - a profile version stored from the document argument;
  - the held file rejected, previewed with its record.

Then, through a second "nopacs mcp --folder" of the same key, the reading and
file tools (search, download_data, upload_files, dicomdir_tree,
upload_selection, command_help) are compared with the command line and with
pydicom and dcmtk, as nopacs_scripts.checks.mcp_flows says; they need
PYDICOM_TEST_FILES (or NOPACS_PYDICOM_CORPUS), pydicom's test_files directory.

Last, as the local operator, the audit log must hold each change as the
masked key's, marked masked, and the refused forward as refused. A token
past its five minutes is refused too; that is proved by the command line's
own test with a clock it moves, as this check does not wait five minutes.

It prints one line per check and exits 1 on the first failure.
"""

import json
import os
import shutil
import subprocess
import tempfile
import time

from nopacs_scripts.checks import mcp_flows
from nopacs_scripts.net import free_ports
from nopacs_scripts.proc import build_binaries
from nopacs_scripts.report import failing

fail = failing("FAIL: ", stdout=True)

META = {"io.modelcontextprotocol/protocolVersion": "2026-07-28", "io.modelcontextprotocol/clientCapabilities": {}}

# The profile the receiver de-identifies by: PS3.15 Annex E's Basic Profile.
BASIC = '{"bases": ["annex-e/basic:2026d"]}'

# A second profile the masked key stores through the tool, from a document.
RESEARCH = ('{"bases": ["annex-e/basic:2026d"], "rules": [{"name": "keep-weight", "selector": {"keyword": "PatientWeight"}, '
            '"action": {"keep": {}}, "reason": "dose calculations need the weight"}]}')


def ok(what):
    print("ok   " + what)


def operator(cli, data, *args):
    """Runs the command line as the local operator and returns its JSON."""
    out = subprocess.run([cli, *args, "--json"], env={"NOPACS_DATA_DIR": data, "PATH": os.environ.get("PATH", "")},
                         capture_output=True, text=True, timeout=60)
    if out.returncode != 0:
        fail("nopacs %s: exit %d: %s" % (" ".join(args), out.returncode, out.stderr.strip()))
    return json.loads(out.stdout) if out.stdout.strip().startswith("{") else {}


def held_file(path):
    """Writes a synthetic CT image with no Patient ID, which the receiver's
    de-identification holds for want of a patient."""
    from pydicom.dataset import Dataset, FileMetaDataset
    from pydicom.uid import CTImageStorage, ExplicitVRLittleEndian, generate_uid

    meta = FileMetaDataset()
    meta.MediaStorageSOPClassUID = CTImageStorage
    meta.MediaStorageSOPInstanceUID = generate_uid()
    meta.TransferSyntaxUID = ExplicitVRLittleEndian
    ds = Dataset()
    ds.file_meta = meta
    ds.SOPClassUID = CTImageStorage
    ds.SOPInstanceUID = meta.MediaStorageSOPInstanceUID
    ds.StudyInstanceUID, ds.SeriesInstanceUID = generate_uid(), generate_uid()
    ds.PatientName = "Synthetic^Nosubject"
    ds.Modality, ds.StudyDate, ds.SeriesNumber, ds.InstanceNumber = "CT", "20260101", 1, 1
    ds.Rows = ds.Columns = 2
    ds.SamplesPerPixel, ds.PhotometricInterpretation = 1, "MONOCHROME2"
    ds.BitsAllocated = ds.BitsStored = 16
    ds.HighBit, ds.PixelRepresentation = 15, 0
    ds.PixelData = b"\0" * 8
    try:
        ds.save_as(path, enforce_file_format=True)  # pydicom 3
    except TypeError:
        ds.is_little_endian, ds.is_implicit_VR = True, False  # pydicom 2
        ds.save_as(path, write_like_original=False)


class Study:
    """A "nopacs mcp" process and the host's end of its streams."""

    def __init__(self, argv):
        self.p = subprocess.Popen(argv, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        self.n = 0

    def request(self, method, params=None):
        self.n += 1
        msg = {"jsonrpc": "2.0", "id": self.n, "method": method, "params": dict(params or {}, _meta=META)}
        self.p.stdin.write(json.dumps(msg) + "\n")
        self.p.stdin.flush()
        line = self.p.stdout.readline()
        if not line:
            fail("%s: no answer; nopacs mcp said: %s" % (method, self.p.stderr.read()))
        r = json.loads(line)
        if "error" in r:
            fail("%s: %s" % (method, r["error"]))
        return r["result"]

    def tool(self, name, args):
        res = self.request("tools/call", {"name": name, "arguments": args})
        return res["content"][0]["text"], res["isError"]

    def doc(self, name, args):
        text, is_err = self.tool(name, args)
        if is_err:
            fail("%s %s: %s" % (name, json.dumps(args), text))
        return json.loads(text)

    def change(self, name, args):
        """Previews a change, then confirms it with the preview's token;
        returns both answers."""
        p = self.doc(name, args)
        if not p.get("preview") or not p.get("confirmToken"):
            fail("%s %s: no preview: %s" % (name, json.dumps(args), p))
        return p, self.tool(name, dict(args, confirm_token=p["confirmToken"]))

    def close(self):
        self.p.stdin.close()
        code = self.p.wait(timeout=20)
        return code, self.p.stderr.read()


def check_study(s, tenant, qid):
    """The tool calls; returns the values and tokens standard error must not
    hold."""
    tools = s.request("tools/list")["tools"]
    hints = {t["name"]: t["annotations"] for t in tools}
    images = ("view_images",)
    # The number of tools is whatever the server lists (it grows with the
    # server); what is checked is that every tool is named once, carries its
    # hints, and that the tools this check calls are among them.
    names = [t["name"] for t in tools]
    wanted = ("manage_settings", "list_tenants") + images
    if (not tools or len(set(names)) != len(names) or any(n not in hints for n in wanted)
            or any("readOnlyHint" not in h for h in hints.values())
            or hints["manage_settings"]["readOnlyHint"] is not False
            or hints["list_tenants"]["readOnlyHint"] is not True
            or any(hints.get(n, {}).get("readOnlyHint") is not True for n in images)):
        fail("tools/list: %d tools, hints %s" % (len(tools), {n: hints.get(n) for n in ("manage_settings",) + images}))
    ok("tools/list: %d tools; manage_settings is not read-only; list_tenants and view_images are" % len(tools))

    setting = {"action": "setting set", "args": ["quarantine.warn-age", "14d"], "flags": {"tenant": tenant}}
    p = s.doc("manage_settings", setting)
    field = p["fields"][0]
    if field.get("after") != "14d" or "before" not in field or p["commandLine"] != "nopacs setting set --tenant=%s -- quarantine.warn-age 14d" % tenant:
        fail("setting preview: %s" % p)
    held = s.doc("manage_settings", {"action": "setting get", "args": ["quarantine.warn-age"], "flags": {"tenant": tenant}})
    if held["answer"]["setting"]["value"] == "14d":
        fail("the preview changed the setting: %s" % held)
    text, is_err = s.tool("manage_settings", dict(setting, confirm_token=p["confirmToken"]))
    if is_err or json.loads(text)["answer"]["setting"]["value"] != "14d":
        fail("setting confirmed: %s" % text)
    ok("setting set quarantine.warn-age: preview %s -> %s changed nothing; confirmed: 14d" % (field["before"], field["after"]))
    # A setting that shortens what an undo keeps is a person's: refused to
    # the masked key the study runs with, whatever the token.
    grace = {"action": "setting set", "args": ["delete.grace", "3d"], "flags": {"tenant": tenant}}
    gp = s.doc("manage_settings", grace)
    text, is_err = s.tool("manage_settings", dict(grace, confirm_token=gp["confirmToken"]))
    if not is_err or "PERMISSION_DENIED" not in text:
        fail("delete.grace by a masked key: %s" % text)
    ok("setting set delete.grace by the masked key: refused")
    text, is_err = s.tool("manage_settings", dict(setting, confirm_token=p["confirmToken"]))
    if not is_err or "already used" not in text:
        fail("a reused token: %s" % text)
    ok("the same token again: " + text)
    token = s.doc("manage_settings", setting)["confirmToken"]
    text, is_err = s.tool("manage_settings", dict(setting, args=["quarantine.warn-age", "15d"], confirm_token=token))
    if not is_err or "another change" not in text:
        fail("a token for other arguments: %s" % text)
    ok("a token for other arguments: " + text)
    text, is_err = s.tool("manage_settings", dict(setting, confirm_token="bm90LWEtdG9rZW4"))
    if not is_err or "not one this server issued" not in text:
        fail("a made-up token: %s" % text)
    ok("a made-up token: " + text)

    tested = s.doc("manage_storages", {"action": "storage test", "args": [tenant, "main"]})
    if tested.get("preview") or tested["answer"].get("passed") is not True:
        fail("storage test: %s" % tested)
    ok("storage test (reads, at once): passed, %d steps" % len(tested["answer"]["results"]))

    quiet = {"action": "receiver update", "args": [tenant, "scanner1"], "flags": {"quiet-period": "2m"}}
    p, (text, is_err) = s.change("manage_receivers", quiet)
    field = p["fields"][0]
    if field.get("before") != "5s" or is_err or json.loads(text)["answer"]["receiver"]["quietPeriod"] != "120s":
        fail("receiver update: preview %s; confirm %s" % (p, text))
    ok("receiver update --quiet-period: preview 5s -> 2m; confirmed: 120s")

    fwd = {"action": "receiver update", "args": [tenant, "scanner1"], "flags": {"forward-to": ["pacs1"]}}
    p, (text, is_err) = s.change("manage_receivers", fwd)
    if not is_err or not text.startswith("PERMISSION_DENIED: receiver update: ") or "a masked key may not choose where archived data goes" not in text:
        fail("a forward by the masked key: %s" % text)
    ok("receiver update --forward-to pacs1, confirmed: " + text)

    kept = {"action": "receiver update", "args": [tenant, "scanner1"], "flags": {"as-received": True}}
    p, (text, is_err) = s.change("manage_receivers", kept)
    if not is_err or "a masked key may not decide whether or how identified data enters the archive" not in text:
        fail("a receiver kept as received by the masked key: %s" % text)
    ok("receiver update --as-received, confirmed: " + text)
    allow = {"action": "setting set", "args": ["receiver.allow-as-received", "true"], "flags": {"tenant": tenant}}
    p, (text, is_err) = s.change("manage_settings", allow)
    if not is_err or "PERMISSION_DENIED" not in text:
        fail("receiver.allow-as-received by the masked key: %s" % text)
    ok("setting set receiver.allow-as-received, confirmed: " + text)

    rule = {"action": "retention rule create", "args": [tenant, "keep-seven"], "flags": {"keep-at-least": "7y"}}
    p, (text, is_err) = s.change("manage_retention", rule)
    if is_err or json.loads(text)["answer"]["rule"]["name"] != "keep-seven":
        fail("retention rule create: %s" % text)
    ok("retention rule create keep-seven: confirmed")

    research = {"action": "profile create", "args": [tenant, "research"], "document": RESEARCH, "flags": {"note": "basic, weight kept"}}
    p, (text, is_err) = s.change("manage_profiles", research)
    if is_err or json.loads(text)["answer"]["version"]["version"] != 1 or "--document=-" not in p["commandLine"]:
        fail("profile create from the document argument: preview %s; confirm %s" % (p, text))
    ok("profile create research from the document argument: %s; confirmed: version 1" % p["commandLine"])

    reject = {"action": "quarantine reject", "args": [tenant, qid], "flags": {"reason": "no patient; sent again by hand"}}
    p, (text, is_err) = s.change("manage_quarantine", reject)
    if p.get("current", {}).get("file", {}).get("state") != "QUARANTINE_STATE_HELD" or is_err or \
            json.loads(text)["answer"]["file"]["state"] != "QUARANTINE_STATE_REJECTED":
        fail("quarantine reject: preview %s; confirm %s" % (p.get("current"), text))
    ok("quarantine reject %s: preview held; confirmed: rejected" % qid)
    return ["3d", "pacs1", "keep-seven", "sent again by hand", token]


def check_audit(cli, data, tenant, key_id):
    """The audit log holds each change as the masked key's, marked masked:
    the changes in the tenant's log, the refusal by the access check in the
    installation's. A refusal's entry is written in a batch, so it is waited
    for a few seconds."""
    want = [("SetSetting", "AUDIT_OUTCOME_DONE"), ("UpdateReceiver", "AUDIT_OUTCOME_DONE"), ("CreateRetentionRule", "AUDIT_OUTCOME_DONE"),
            ("CreateProfileVersion", "AUDIT_OUTCOME_DONE"), ("RejectQuarantinedFile", "AUDIT_OUTCOME_DONE"),
            ("TestStorage", "AUDIT_OUTCOME_DONE"), ("UpdateReceiver", "AUDIT_OUTCOME_REFUSED")]
    for _ in range(40):
        entries = operator(cli, data, "audit", "list", "--tenant", tenant, "--key-id", key_id, "--exclude-reads", "--limit", "200")["entries"]
        entries += operator(cli, data, "audit", "list", "--key-id", key_id, "--exclude-reads", "--limit", "200")["entries"]
        got = {}
        for e in entries:
            if (e.get("details") or {}).get("masked") is None:
                fail("an entry of the masked key not marked masked: %s" % e)
            got.setdefault(e["method"].rsplit("/", 1)[-1], set()).add(e.get("outcome"))
        missing = [w for w in want if w[1] not in got.get(w[0], set())]
        if not missing:
            break
        time.sleep(0.5)
    else:
        fail("audit: of key %s, no %s; the key's entries: %s" % (key_id, missing, got))
    ok("audit list --key-id %s: %s, each marked masked" % (key_id, sorted((m, sorted(o)) for m, o in got.items())))


def main(argv):
    if len(argv) not in (2, 3):
        fail("usage: mcp-changes.py GO DCMTK_DIR [PYDICOM_TEST_FILES]")
    go, dcmtk = argv[:2]
    corpus = argv[2] if len(argv) == 3 and argv[2] else os.environ.get("NOPACS_PYDICOM_CORPUS", "")
    if not corpus or not os.path.isfile(os.path.join(corpus, "CT_small.dcm")):
        fail("name pydicom's test_files directory (the third argument, or NOPACS_PYDICOM_CORPUS): %r holds no CT_small.dcm" % corpus)
    work = tempfile.mkdtemp(prefix="nopacs-mcp-")
    server = None
    try:
        cli, srv = os.path.join(work, "nopacs"), os.path.join(work, "nopacs-server")
        build_binaries(go, cli, srv)
        data = os.path.join(work, "d")
        subprocess.run([srv, "init", "--data-dir", data], check=True, capture_output=True)
        port, dimse = free_ports(2)
        log = open(os.path.join(work, "serve.log"), "w")
        server = subprocess.Popen([srv, "serve", "--data-dir", data, "--listen", "127.0.0.1:%d" % port], stdout=log, stderr=subprocess.STDOUT)
        sock = os.path.join(data, "run", "nopacs.sock")
        for _ in range(100):
            if os.path.exists(sock):
                break
            time.sleep(0.1)
        else:
            fail("the server did not open its socket")

        roots = os.path.join(work, "roots", "fast")
        os.makedirs(roots)
        tenant = "lab"
        operator(cli, data, "setting", "set", "storage.directory-roots", "fast=" + roots)
        # The default reserve (10% free) would stop the receiver on a nearly full disk.
        operator(cli, data, "setting", "set", "storage.reserve", "1%,1GiB")
        operator(cli, data, "setting", "set", "sender.destinations", "127.0.0.1")
        operator(cli, data, "tenant", "create", tenant)
        operator(cli, data, "setting", "set", "receiver.ports", str(dimse), "--tenant", tenant)
        operator(cli, data, "storage", "add", tenant, "main", "--type", "dir", "--root", "fast", "--path", "mri")
        basic = os.path.join(work, "basic.json")
        with open(basic, "w") as f:
            f.write(BASIC)
        operator(cli, data, "profile", "create", tenant, "basic", "--document", basic)
        operator(cli, data, "receiver", "add", tenant, "scanner1", "--storage", "main", "--port", str(dimse), "--aet", "NOPACS",
                 "--any-caller", "--enabled", "--profile", "basic@1", "--quiet-period", "5s")
        searchable = os.path.join(work, "searchable.json")
        with open(searchable, "w") as f:
            f.write(mcp_flows.SEARCHABLE)
        operator(cli, data, "profile", "create", tenant, "searchable", "--document", searchable)
        operator(cli, data, "sender", "add", tenant, "pacs1", "--type", "dimse", "--host", "127.0.0.1", "--port", "4242", "--called-aet", "PACS", "--calling-aet", "NOPACS")
        made = operator(cli, data, "key", "create", "--masked", "--holder", "mcp check")
        key_id = made["key"]["id"]
        key_file = os.path.join(work, "agent.key")
        with open(os.open(key_file, os.O_WRONLY | os.O_CREAT, 0o600), "w") as f:
            f.write(made["secret"] + "\n")
        operator(cli, data, "grant", "set", key_id, "--role", "admin", "--tenant", tenant)
        # The receiver the masked key uploads through: one that de-identifies, keeping dates and descriptions searchable.
        operator(cli, data, "receiver", "add", tenant, "upload", "--type", "stow", "--storage", "main", "--allow-key", key_id,
                 "--profile", "searchable@1", "--enabled", "--quiet-period", "5s")
        ok("tenant %s: storage main, receiver scanner1 on port %d, sender pacs1; masked key %s admin on it" % (tenant, dimse, key_id))

        dcm = os.path.join(work, "nosubject.dcm")
        held_file(dcm)
        sent = subprocess.run([os.path.join(dcmtk, "storescu"), "-aec", "NOPACS", "127.0.0.1", str(dimse), dcm], capture_output=True, text=True, timeout=60)
        if sent.returncode != 0:
            fail("storescu: %s" % sent.stderr)
        qid = None
        for _ in range(150):
            files = operator(cli, data, "quarantine", "list", tenant, "--state", "held").get("files", [])
            if files:
                qid = files[0]["id"]
                break
            time.sleep(0.2)
        if qid is None:
            fail("the file sent with no Patient ID was not held; receptions: %s" % operator(cli, data, "reception", "list", tenant))
        ok("a file with no Patient ID sent by storescu is held as %s" % qid)

        s = Study([cli, "mcp", "--server", "http://127.0.0.1:%d" % port, "--key-file", key_file])
        secrets = check_study(s, tenant, qid)
        code, stderr = s.close()
        if code != 0:
            fail("nopacs mcp: exit %d: %s" % (code, stderr))
        leaked = [v for v in secrets + [made["secret"]] if v in stderr]
        if leaked or "tools/call manage_settings: done" not in stderr:
            fail("nopacs mcp's standard error holds %s, or no request line:\n%s" % (leaked, stderr))
        ok("nopacs mcp ended with exit 0; its standard error holds one line a request, no value and no token")

        folder = os.path.join(work, "folder")
        os.makedirs(folder)
        flows = Study([cli, "mcp", "--server", "http://127.0.0.1:%d" % port, "--key-file", key_file, "--folder", folder])
        flow = mcp_flows.Flow(cli, "http://127.0.0.1:%d" % port, key_file, tenant, folder, corpus, dcmtk, flows, work)
        mcp_flows.run(flow)
        code, stderr = flows.close()
        leaked = [v for v in flow.said + [made["secret"], folder] if v in stderr]
        if code != 0 or leaked or "tools/call download_data: done" not in stderr:
            fail("nopacs mcp --folder: exit %d; its standard error holds %s, or no request line:\n%s" % (code, leaked, stderr[-1500:]))
        ok("nopacs mcp --folder ended with exit 0; its standard error holds one line a request, no token and no path")

        check_audit(cli, data, tenant, key_id)
    finally:
        if server is not None:
            server.terminate()
            try:
                server.wait(timeout=20)
            except subprocess.TimeoutExpired:
                server.kill()
        shutil.rmtree(work, ignore_errors=True)
