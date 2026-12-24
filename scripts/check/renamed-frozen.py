#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Fails when api/renamed.txt or api/renamed-methods.txt gains a line after a stable release.

The work is in nopacs_scripts.checks.renamed_frozen; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import renamed_frozen  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(renamed_frozen.main, sys.argv[1:]))
