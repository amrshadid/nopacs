#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Check that a second server takes over an installation whose host is lost.

The work is in nopacs_scripts.checks.standby; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import standby  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(standby.main, sys.argv[1:]))
