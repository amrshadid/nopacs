#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Rejection notes built with highdicom, sent with pynetdicom and seen with
dicomweb-client.

The work is in nopacs_scripts.checks.rejections; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import rejections  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(rejections.main, sys.argv[1:]))
