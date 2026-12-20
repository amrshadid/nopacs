#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Key requests checked against the real server with curl and the command line.

The work is in nopacs_scripts.checks.key_request; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import key_request  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(key_request.main, sys.argv[1:]))
