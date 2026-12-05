# SPDX-License-Identifier: Apache-2.0
"""Starting the programs under proof."""

import os
import re
import subprocess

from nopacs_scripts.paths import ROOT


def build_binaries(go, command_line, server, cwd=None):
    """Builds cmd/nopacs to the path command_line and cmd/nopacs-server to
    the path server with the Go tool named go, as make build does but for this
    machine only; raises CalledProcessError when a build fails."""
    subprocess.run([go, "build", "-o", command_line, os.path.join(ROOT, "cmd", "nopacs")], check=True, cwd=cwd)
    subprocess.run([go, "build", "-o", server, os.path.join(ROOT, "cmd", "nopacs-server")], check=True, cwd=cwd)


_STORE_SUCCESS = re.compile(r"Received Store Response \((?:Status: 0x0000 - )?Success\)")


def store_successes(output):
    """Counts the stores dcmtk's storescu reports as answered with success.

    Its verbose output reads "(Success)" up to 3.6 and "(Status: 0x0000 -
    Success)" from 3.7, so both are counted."""
    return len(_STORE_SUCCESS.findall(output))
