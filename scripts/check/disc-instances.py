#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""List the DICOM files under a folder by SOP Instance UID with their SHA-256 (pydicom).

The work is in nopacs_scripts.checks.disc_instances; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import disc_instances  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(disc_instances.main, sys.argv[1:]))
