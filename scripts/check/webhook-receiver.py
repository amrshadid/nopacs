#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""A platform's webhook endpoint that verifies NoPACs' deliveries with the
Standard Webhooks reference library.

The work is in nopacs_scripts.checks.webhook_receiver; this file only starts it.
"""

import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import entry  # noqa: E402
from nopacs_scripts.checks import webhook_receiver  # noqa: E402

if __name__ == "__main__":
    sys.exit(entry.run(webhook_receiver.main, sys.argv[1:]))
