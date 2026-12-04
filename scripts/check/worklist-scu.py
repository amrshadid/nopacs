#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""A Modality Worklist and MPPS SCU made with pynetdicom, and the writer of
dcmtk worklist files.

The work is in nopacs_scripts.checks.worklist_scu; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import worklist_scu  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(worklist_scu.main, sys.argv[1:]))
