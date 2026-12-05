#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The proof of one file per kind of imaging, from outside the binary.

The work is in nopacs_scripts.sections.kinds; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.sections import kinds  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(kinds.main, sys.argv[1:]))
