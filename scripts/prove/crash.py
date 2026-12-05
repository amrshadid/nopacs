#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The server killed with signal 9 right after it answered success, over a
real C-STORE association and a real STOW-RS request, then started again.

The work is in nopacs_scripts.sections.crash_receive; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.sections import crash_receive  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(crash_receive.main, sys.argv[1:]))
