# SPDX-License-Identifier: Apache-2.0
"""Python client for the NoPACs medical imaging archive's API.

    import nopacs
    from nopacs.v1 import tenant_pb2

    with nopacs.Client("nopacs.example.org:8443", key) as client:
        for tenant in client.pages(client.tenants.ListTenants, tenant_pb2.ListTenantsRequest(), "tenants"):
            print(tenant.name)
"""

from nopacs import v1
from nopacs.client import Client
from nopacs.download import Download, DownloadedFile
from nopacs.errors import Error
from nopacs.links import Link
from nopacs.reasons import Reason
from nopacs.store import RefusedInstance, StorageFullError, StoredInstance, StoreResult
from nopacs.webhook import WebhookVerificationError, verify_webhook

__all__ = [
    "Client",
    "Download",
    "DownloadedFile",
    "Error",
    "Link",
    "Reason",
    "RefusedInstance",
    "StorageFullError",
    "StoreResult",
    "StoredInstance",
    "WebhookVerificationError",
    "v1",
    "verify_webhook",
]
