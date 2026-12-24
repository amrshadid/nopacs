# SPDX-License-Identifier: Apache-2.0
"""The server's address as a URL, the old host:port form, and the variables the command line reads."""

import pytest

import nopacs
from nopacs.client import _read_address
from nopacs.v1 import access_pb2


@pytest.mark.parametrize(
    "address, tls, want",
    [
        ("https://nopacs.example.org:8443", None, ("nopacs.example.org:8443", True)),
        ("https://nopacs.example.org", None, ("nopacs.example.org:443", True)),
        ("http://127.0.0.1:8080", None, ("127.0.0.1:8080", False)),
        ("http://127.0.0.1", None, ("127.0.0.1:80", False)),
        ("https://127.0.0.1:8443/", True, ("127.0.0.1:8443", True)),
        ("http://[::1]:8080", False, ("[::1]:8080", False)),
        # The old form: host:port is TLS unless the caller says otherwise.
        ("nopacs.example.org:8443", None, ("nopacs.example.org:8443", True)),
        ("127.0.0.1:8080", False, ("127.0.0.1:8080", False)),
        ("unix:///run/nopacs.sock", False, ("unix:///run/nopacs.sock", False)),
    ],
)
def test_an_address_is_a_url_or_host_and_port(address, tls, want):
    assert _read_address(address, tls) == want


@pytest.mark.parametrize(
    "address, tls",
    [
        ("http://127.0.0.1:8080", True),
        ("https://nopacs.example.org", False),
        ("ftp://nopacs.example.org", None),
        ("https://nopacs.example.org/api", None),
        ("https://user:pw@nopacs.example.org", None),
        ("https://", None),
    ],
)
def test_an_address_that_contradicts_itself_or_is_not_one_is_refused(address, tls):
    with pytest.raises(ValueError):
        _read_address(address, tls)


def test_an_http_url_means_no_tls_and_is_refused_for_another_machine(server):
    with nopacs.Client(f"http://127.0.0.1:{server.port}", server.key) as c:
        assert c.access.WhoAmI(access_pb2.WhoAmIRequest()).principal.key.holder == "admin"
    with pytest.raises(ValueError, match="not this machine"):
        nopacs.Client("http://nopacs.example.org:8080", server.key)


def test_the_old_host_and_port_form_still_works(server):
    with nopacs.Client(f"127.0.0.1:{server.port}", server.key, tls=False) as c:
        assert c.access.WhoAmI(access_pb2.WhoAmIRequest()).principal.key.holder == "admin"


def test_a_client_is_made_from_the_variables_the_command_line_reads(server, tmp_path):
    env = {"NOPACS_SERVER": f"http://127.0.0.1:{server.port}", "NOPACS_KEY": server.key}
    with nopacs.Client.from_env(env) as c:
        assert c.health() is True
    # A key is optional for a client that only asks health.
    with nopacs.Client.from_env({"NOPACS_SERVER": env["NOPACS_SERVER"]}, key_required=False) as c:
        assert c.health() is True
    with pytest.raises(ValueError, match="NOPACS_KEY"):
        nopacs.Client.from_env({"NOPACS_SERVER": env["NOPACS_SERVER"]})
    with pytest.raises(ValueError, match="NOPACS_SERVER"):
        nopacs.Client.from_env({})
    # The authorities file is read; a file that is not there is the caller's error.
    with pytest.raises(OSError):
        nopacs.Client.from_env(dict(env, NOPACS_CA_FILE=str(tmp_path / "none.pem")))


@pytest.mark.parametrize("bad", ["nopacs.example.org:8443", "127.0.0.1:1", "ftp://x", "https://", "localhost"])
def test_the_variable_must_be_an_http_url_as_the_command_line_requires(bad):
    """from_env refuses a bare host:port or another scheme, naming the variable; the constructor keeps taking host:port."""
    with pytest.raises(ValueError, match="NOPACS_SERVER is not an http"):
        nopacs.Client.from_env({"NOPACS_SERVER": bad, "NOPACS_KEY": "nopacs_a_b"})
