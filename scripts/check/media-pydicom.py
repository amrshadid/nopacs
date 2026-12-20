#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Check a DICOM file-set with pydicom's FileSet.

The work is in nopacs_scripts.checks.media_pydicom; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import media_pydicom  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(media_pydicom.main, sys.argv[1:]))
