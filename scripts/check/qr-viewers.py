#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Check a DIMSE receiver's Query/Retrieve service against what desktop viewers send.

The work is in nopacs_scripts.checks.qr_viewers; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import qr_viewers  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(qr_viewers.main, sys.argv[1:]))
