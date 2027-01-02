#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The share of public head scans (IXI) that defacing refuses.

The work is in nopacs_scripts.checks.face_rate; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import face_rate  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(face_rate.main, sys.argv[1:]))
