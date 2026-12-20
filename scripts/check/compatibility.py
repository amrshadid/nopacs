#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Check nopacs beside other DICOM products: the same files into it and out of it.

The work is in nopacs_scripts.checks.compatibility; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import compatibility  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(compatibility.main, sys.argv[1:]))
