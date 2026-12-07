#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The data of a restore rehearsal and its comparisons, outside NoPACs.

The work is in nopacs_scripts.tools.rehearsal; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.tools import rehearsal  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(rehearsal.main, sys.argv[1:]))
