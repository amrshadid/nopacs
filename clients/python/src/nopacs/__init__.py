# SPDX-License-Identifier: Apache-2.0
"""Python client for the nopacs medical imaging archive's API.

    import nopacs
    from nopacs.v1 import tenant_pb2

    with nopacs.Client("https://nopacs.example.org:8443", key) as client:
        for tenant in client.pages(client.tenants.ListTenants, tenant_pb2.ListTenantsRequest(), "tenants"):
            print(tenant.name)
"""

from nopacs import v1
from nopacs.client import Client
from nopacs.download import Download, DownloadedFile
from nopacs.errors import Error
from nopacs.events import EventsLostError, FollowedEvent, follow_events
from nopacs.follow_store import FollowedQuarantineReason, FollowedReception, FollowTimeoutError, follow_store
from nopacs.links import Link
from nopacs.package import fetch_package
from nopacs.reasons import Reason
from nopacs.retry import Retry
from nopacs.store import DroppedInstance, RefusedInstance, StorageFullError, StoredInstance, StoreResult
from nopacs.thumbnail import Thumbnail
from nopacs.webhook import WebhookVerificationError, verify_webhook

__all__ = [
    "Client",
    "Download",
    "DownloadedFile",
    "DroppedInstance",
    "Error",
    "EventsLostError",
    "FollowTimeoutError",
    "FollowedEvent",
    "FollowedQuarantineReason",
    "FollowedReception",
    "Link",
    "Reason",
    "RefusedInstance",
    "Retry",
    "StorageFullError",
    "StoreResult",
    "StoredInstance",
    "Thumbnail",
    "WebhookVerificationError",
    "fetch_package",
    "follow_events",
    "follow_store",
    "v1",
    "verify_webhook",
]
