#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Check NoPACs' dataset snapshots with curl, shasum, tar, bagit.py and dcmdump.

The work is in nopacs_scripts.checks.dataset_snapshot; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import dataset_snapshot  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(dataset_snapshot.main, sys.argv[1:]))
