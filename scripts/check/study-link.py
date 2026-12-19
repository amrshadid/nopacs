#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Check NoPACs' study links with curl, dicomweb-client and pydicom.

The work is in nopacs_scripts.checks.study_link; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import study_link  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(study_link.main, sys.argv[1:]))
