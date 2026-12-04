# SPDX-License-Identifier: Apache-2.0
"""Quit leaves the terminal as it was found, on any screen of the real program."""

import os
import signal


def run(scene):
    """q on a list ends with status 0 and restores the terminal; SIGTERM does the same."""
    s = scene.program()
    scene.expect(s, "Audit log", "the home screen is drawn")
    s.press("\r")
    scene.expect(s, "NoPACs › Tenants", "the tenant list is open")
    scene.quit(s, "q")

    s = scene.program(cols=80, rows=24)
    scene.expect(s, "Audit log", "the home screen is drawn at 80 by 24")
    os.kill(s.proc.pid, signal.SIGTERM)
    code = s.finish()
    scene.require(code == 0, "SIGTERM ends the program with status 0 (got %r)" % code)
    scene.require(s.restored(), "after SIGTERM the alternate screen was left and the cursor shown")
