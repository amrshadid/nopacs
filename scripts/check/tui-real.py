#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Run the interactive program under a pseudo-terminal against a real server.

The work is in nopacs_scripts.checks.tui_real; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import tui_real  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(tui_real.main, sys.argv[1:]))
