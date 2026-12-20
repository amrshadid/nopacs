#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Defacing at reception, judged on real public head scans (IXI, CQ500,
OpenNeuro) by pydeface, HD-BET and deepface.

The work is in nopacs_scripts.checks.deface; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import deface  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(deface.main, sys.argv[1:]))
