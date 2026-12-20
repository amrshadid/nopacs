#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The download-packages proof: the real program served, a package fetched with
curl and read by tools that are not nopacs.

The work is in nopacs_scripts.sections.downloads; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.sections import downloads  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(downloads.main, sys.argv[1:]))
