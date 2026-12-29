#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Fail where the public text names the newest release by another version than VERSION.

The work is in nopacs_scripts.checks.versions; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import versions  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(versions.main, sys.argv[1:]))
