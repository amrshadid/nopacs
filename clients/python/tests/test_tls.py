# SPDX-License-Identifier: Apache-2.0
"""The client over TLS, with a private certificate authority."""

import shutil
import subprocess

import grpc
import pytest

import nopacs
from nopacs.v1 import access_pb2


@pytest.mark.skipif(shutil.which("openssl") is None, reason="needs the openssl tool")
def test_tls_with_a_private_certificate(server, tmp_path):
    """A certificate the system does not trust is accepted only with root_certificates."""
    cert, key = tmp_path / "cert.pem", tmp_path / "key.pem"
    subprocess.run(
        ["openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes",
         "-days", "1", "-subj", "/CN=nopacs-test", "-addext", "subjectAltName=IP:127.0.0.1",
         "-keyout", str(key), "-out", str(cert)],
        check=True, capture_output=True,
    )
    server.stop()
    server.process = server._start("--tls-cert", str(cert), "--tls-key", str(key))
    address = f"127.0.0.1:{server.port}"
    try:
        with nopacs.Client(address, server.key, root_certificates=cert.read_bytes()) as c:
            assert c.access.WhoAmI(access_pb2.WhoAmIRequest()).principal.key.holder == "admin"
        with nopacs.Client(address, server.key, timeout=10) as untrusting:
            with pytest.raises(nopacs.Error) as caught:
                untrusting.access.WhoAmI(access_pb2.WhoAmIRequest())
        assert caught.value.code == grpc.StatusCode.UNAVAILABLE
    finally:
        server.stop()
        server.process = server._start()


@pytest.mark.skipif(shutil.which("openssl") is None, reason="needs the openssl tool")
def test_a_key_bound_to_a_client_certificate_works_only_with_it(server, tmp_path):
    """The key's own rule refuses a client that presents no certificate; with the certificate and its private key, gRPC and the HTTP routes both pass."""
    cert, key = tmp_path / "cert.pem", tmp_path / "key.pem"
    ccert, ckey = tmp_path / "ccert.pem", tmp_path / "ckey.pem"
    for c, k, cn in ((cert, key, "nopacs-test"), (ccert, ckey, "nopacs-client")):
        subprocess.run(
            ["openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes",
             "-days", "1", "-subj", f"/CN={cn}", "-addext", "subjectAltName=IP:127.0.0.1",
             "-keyout", str(k), "-out", str(c)],
            check=True, capture_output=True,
        )
    bound = server.make_key("bound", admin=True)
    server.cli("key", "set", bound.split("_")[1], "--client-cert", str(ccert))
    server.cli("tenant", "create", "mtls")
    server.cli("grant", "set", bound.split("_")[1], "--role", "reader", "--tenant", "mtls")
    server.stop()
    server.process = server._start("--tls-cert", str(cert), "--tls-key", str(key))
    address = f"127.0.0.1:{server.port}"
    roots = cert.read_bytes()
    try:
        with nopacs.Client(address, bound, root_certificates=roots, client_certificate=ccert.read_bytes(),
                           client_private_key=ckey.read_bytes()) as c:
            assert c.access.WhoAmI(access_pb2.WhoAmIRequest()).principal.key.holder == "bound"
            assert list(c.export("mtls", format="jsonl")) == []
        with nopacs.Client(address, bound, root_certificates=roots) as bare:
            with pytest.raises(nopacs.Error) as caught:
                bare.access.WhoAmI(access_pb2.WhoAmIRequest())
            assert caught.value.code == grpc.StatusCode.UNAUTHENTICATED, caught.value
            with pytest.raises(nopacs.Error) as caught:
                list(bare.export("mtls", format="jsonl"))
            assert caught.value.code == grpc.StatusCode.UNAUTHENTICATED
        # Another certificate than the one the key names is refused as well.
        with nopacs.Client(address, bound, root_certificates=roots, client_certificate=cert.read_bytes(),
                           client_private_key=key.read_bytes()) as other:
            with pytest.raises(nopacs.Error) as caught:
                other.access.WhoAmI(access_pb2.WhoAmIRequest())
            assert caught.value.code == grpc.StatusCode.UNAUTHENTICATED, caught.value
    finally:
        server.stop()
        server.process = server._start()


def test_a_client_certificate_comes_with_its_key_and_needs_tls():
    """A certificate without its private key, or without TLS, is refused before any connection."""
    with pytest.raises(ValueError):
        nopacs.Client("127.0.0.1:1", client_certificate=b"x")
    with pytest.raises(ValueError):
        nopacs.Client("127.0.0.1:1", tls=False, client_certificate=b"x", client_private_key=b"y")
