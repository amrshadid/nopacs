# SPDX-License-Identifier: Apache-2.0
"""The reason words of the client against the server's own table."""

import re

from conftest import REPO
from nopacs import Reason


def server_reasons():
    """The reasons internal/fault/reason.go names, read from its constants."""
    text = (REPO / "internal" / "fault" / "reason.go").read_text()
    return set(re.findall(r'^\s*Reason\w+\s*=\s*"([A-Z_]+)"', text, re.MULTILINE))


def test_the_client_names_every_reason_the_server_has():
    """A reason added to the server's table and not to Reason fails here, and so does a stale one."""
    server = server_reasons()
    assert server, "no reason found in internal/fault/reason.go: the pattern or the path is wrong"
    client = {value for name, value in vars(Reason).items() if not name.startswith("_")}
    assert client == server
    assert all(name == value for name, value in vars(Reason).items() if not name.startswith("_"))


def test_the_reference_documents_the_same_reasons():
    """The generated reference lists the reasons too, so a reader finds the same words."""
    text = (REPO / "docs" / "reference" / "errors.md").read_text()
    documented = set(re.findall(r"^\| `([A-Z_]+)` \| (?:precondition|not found|unavailable|out of range|aborted) \|", text, re.MULTILINE))
    assert documented == server_reasons()
