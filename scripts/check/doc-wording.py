#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Fail on a phrase in the public text that claims more than NoPACs does.

The work is in nopacs_scripts.checks.doc_wording; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import doc_wording  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(doc_wording.main, sys.argv[1:]))
