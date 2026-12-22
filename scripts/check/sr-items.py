#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""List the content items of structured reports with pydicom.

The work is in nopacs_scripts.checks.sr_items; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import sr_items  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(sr_items.main, sys.argv[1:]))
