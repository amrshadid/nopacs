#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# apt-install.sh PACKAGE...
#
# Installs Ubuntu packages on a CI runner. The runner's image lists extra
# package sources besides Ubuntu's (packages.microsoft.com among them); a job
# here needs nothing from them, and when one of them is down or its signature
# lapses, apt-get update fails and the job stops before the check it exists
# for. So the sources that name packages.microsoft.com are set aside first,
# the index is fetched with retries, and only then are the packages installed.
set -euo pipefail

if [ "$#" -eq 0 ]; then
  echo "usage: apt-install.sh PACKAGE..." >&2
  exit 2
fi

for f in /etc/apt/sources.list.d/*.list /etc/apt/sources.list.d/*.sources; do
  [ -f "$f" ] || continue
  if grep -q 'packages\.microsoft\.com' "$f"; then
    echo "apt-install.sh: setting aside $f"
    sudo mv "$f" "$f.disabled"
  fi
done

sudo apt-get -o Acquire::Retries=3 update -qq
sudo apt-get -o Acquire::Retries=3 install --yes --no-install-recommends "$@" > /dev/null
