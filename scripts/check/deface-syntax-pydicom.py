#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Check, with pydicom, that a defaced copy kept its lossless syntax.

The work is in nopacs_scripts.checks.deface_syntax_pydicom; this file only
starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import deface_syntax_pydicom  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(deface_syntax_pydicom.main, sys.argv[1:]))
