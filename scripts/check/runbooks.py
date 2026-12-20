#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Run the runbooks of docs/operate/runbooks as they are written.

The work is in nopacs_scripts.checks.runbooks; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import runbooks  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(runbooks.main, sys.argv[1:]))
