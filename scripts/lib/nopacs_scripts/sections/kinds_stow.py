# SPDX-License-Identifier: Apache-2.0
"""Storing by STOW-RS with dicomweb-client, a client that is not NoPACs'."""

from pydicom import dcmread

from dicomweb_client.api import DICOMwebClient


def client(p):
    """A dicomweb-client for the second tenant's DICOMweb root, bearer key."""
    return DICOMwebClient(url="http://127.0.0.1:%d/tenants/web/dicom-web" % p.api_port, headers={"Authorization": "Bearer " + p.key})


def store_all(p, kinds):
    """Stores each kind's STOW-RS copies, one request a kind; a kind whose
    request was refused is noted (its files then show as missing, which the
    kind's first check reports)."""
    c = client(p)
    for k in kinds:
        datasets = [dcmread(e["path"]) for e in k.var["stow"]]
        try:
            c.store_instances(datasets=datasets)
        except Exception as e:  # noqa: BLE001 - the refusal is the finding; what the request did not store shows as missing
            print("     STOW-RS of %s failed: %s" % (k.name, str(e)[:300]), flush=True)
