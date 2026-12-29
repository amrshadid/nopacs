#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Check a JPEG XL frame against its native file with djxl and pydicom.

The work is in nopacs_scripts.checks.jxl_djxl; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import jxl_djxl  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(jxl_djxl.main, sys.argv[1:]))
