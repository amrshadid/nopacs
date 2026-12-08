# SPDX-License-Identifier: Apache-2.0
"""The schema of DICOM audit messages, from the standard itself.

PS3.15 A.5.1.1 prints the Audit Trail Message Format as a RELAX NG Compact
schema inside the section's page. A message NoPACs writes is checked against
that text, not against a copy kept here that could drift from it. The page is
fetched once and kept in a cache directory; a later run reads the cache, and
a run with neither the cache nor the network fails with the reason.
"""

import html
import os
import re
import urllib.request

from nopacs_scripts.report import Failure

URL = "https://dicom.nema.org/medical/dicom/current/output/chtml/part15/sect_A.5.html"
CACHE_NAME = "dicom-ps3.15-a.5.1.1.rnc"

_PRE = re.compile(r'<pre class="programlisting"[^>]*>(.*?)</pre>', re.S)
_TAG = re.compile(r"<[^>]+>")


def extract(page):
    """Returns the RELAX NG Compact text of the schema in the page of A.5, or
    raises Failure when the page holds none."""
    for block in _PRE.findall(page):
        text = html.unescape(_TAG.sub("", block))
        if "element AuditMessage" in text:
            # The standard trails values with `##`, which RELAX NG Compact
            # reserves for documentation placed before a pattern; as plain
            # comments they say the same and the parsers take them.
            return text.replace("##", "#").strip() + "\n"
    raise Failure("audit schema: the page of PS3.15 A.5 holds no schema with an AuditMessage element")


def load(cache_dir, fetch=None):
    """Returns the path of the schema file in cache_dir, fetching and
    extracting it when the cache has none. fetch, a function from a URL to
    the page's text, is a seam for a test; the default reads the web."""
    path = os.path.join(cache_dir, CACHE_NAME)
    if os.path.isfile(path):
        return path
    try:
        if fetch is None:
            with urllib.request.urlopen(URL, timeout=60) as r:  # noqa: S310 - a fixed https URL
                page = r.read().decode("utf-8")
        else:
            page = fetch(URL)
    except (OSError, ValueError) as e:
        raise Failure("audit schema: not in %s and %s could not be read: %s" % (cache_dir, URL, e))
    text = extract(page)
    os.makedirs(cache_dir, exist_ok=True)
    tmp = path + ".part"
    with open(tmp, "w", encoding="utf-8") as f:
        f.write(text)
    os.replace(tmp, path)
    return path
