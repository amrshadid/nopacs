#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Check NoPACs' DICOM audit messages against PS3.15 A.5.1.1's schema.

The work is in nopacs_scripts.checks.auditdicom; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import auditdicom  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(auditdicom.main, sys.argv[1:]))
