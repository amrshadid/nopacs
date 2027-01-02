# SPDX-License-Identifier: Apache-2.0
"""What one caller of a receiver's Query/Retrieve has of its own, set and read back through the client."""

import grpc
import pytest

import nopacs
from conftest import free_port
from nopacs.v1 import receiver_pb2, sender_pb2

TENANT = "pytest-qr"


def rule(title, **own):
    """A caller of the loopback with the settings of its own given."""
    return receiver_pb2.CallerRule(calling_ae_title=title, address_range="127.0.0.1/32", **own)


@pytest.fixture
def tenant(server):
    """A tenant with a storage and a sender named viewer, which the client's key administers."""
    cli = server.cli
    (server.data.parent / "qr-roots").mkdir(exist_ok=True)
    cli("setting", "set", "storage.directory-roots", f"fast={server.data.parent / 'qr-roots'}")
    cli("setting", "set", "receiver.allow-as-received", "true")
    cli("tenant", "create", TENANT)
    try:
        cli("grant", "set", server.key.split("_")[1], "--role", "admin", "--tenant", TENANT)
        cli("storage", "add", TENANT, "main", "--type", "dir", "--root", "fast")
        cli("setting", "set", "sender.destinations", "192.0.2.9")
        cli("sender", "add", TENANT, "viewer", "--host", "192.0.2.9", "--port", "104", "--called-aet", "VIEWER", "--calling-aet", "ARCHIVE")
        yield free_port()
    finally:
        cli("tenant", "remove", TENANT, "--yes")
        cli("setting", "unset", "sender.destinations")
        cli("setting", "unset", "storage.directory-roots")


def test_a_callers_own_settings_come_back_as_sent(client, server, tenant):
    """An empty list of destinations, which is none at all, is told from no list, which is all of the block's;
    a limit left out is told from one given, and a limit of zero is refused with the path of its field."""
    server.cli("setting", "set", "receiver.ports", str(tenant), "--tenant", TENANT)
    block = receiver_pb2.QueryRetrieve(
        move=True, study_root=True, destinations=["viewer"], move_as_called=True,
        transcode=sender_pb2.TRANSCODE_LOSSLESS,
        callers=[
            rule("ONE", move_destinations=receiver_pb2.CallerDestinations(senders=["viewer"]), max_associations=2),
            rule("NONE", move_destinations=receiver_pb2.CallerDestinations()),
            rule("ALL"),
        ])
    receiver = receiver_pb2.Receiver(name="scanner", storage="main", enabled=False, dimse=receiver_pb2.DimseReceiver(
        port=tenant, ae_title="PYTEST", query_retrieve=block))
    client.receivers.CreateReceiver(receiver_pb2.CreateReceiverRequest(tenant=TENANT, receiver=receiver))
    got = client.receivers.GetReceiver(receiver_pb2.GetReceiverRequest(tenant=TENANT, name="scanner")).receiver.dimse.query_retrieve
    assert got == block
    one, none, every = got.callers
    assert list(one.move_destinations.senders) == ["viewer"] and one.max_associations == 2
    assert none.HasField("move_destinations") and not none.move_destinations.senders
    assert not every.HasField("move_destinations") and not every.HasField("max_associations")

    receiver.name = "other"
    receiver.dimse.query_retrieve.callers[2].max_associations = 0
    with pytest.raises(nopacs.Error) as caught:
        client.receivers.CreateReceiver(receiver_pb2.CreateReceiverRequest(tenant=TENANT, receiver=receiver))
    assert caught.value.code == grpc.StatusCode.INVALID_ARGUMENT
    assert "callers[2].max_associations" in str(caught.value)
