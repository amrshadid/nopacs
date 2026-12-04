#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Adds the SPDX license line to every hand-written source file, or with
--check lists the files without it.

  spdx.py [--check] [--self-test] [root]

The work is in nopacs_scripts.tools.spdx.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.tools import spdx  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(spdx.main, sys.argv[1:]))
