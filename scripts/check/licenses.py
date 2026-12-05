#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Fail on a linked module with a license outside the allow list, or on stale
third-party notices.

The work is in nopacs_scripts.checks.licenses; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import licenses  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(licenses.main, sys.argv[1:]))
