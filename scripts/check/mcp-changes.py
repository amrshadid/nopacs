#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The changing tools of "nopacs mcp" against a real server with a masked
admin key: previews, confirm tokens, refusals and the audit log.

The work is in nopacs_scripts.checks.mcp_changes; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import mcp_changes  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(mcp_changes.main, sys.argv[1:]))
