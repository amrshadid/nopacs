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

# Each call is bounded and tried again: a mirror that accepts a connection and
# then says nothing held a job of three minutes for fifty-three.
bounded() {
  local seconds=$1 try
  shift
  for try in 1 2 3; do
    if sudo timeout --kill-after=10 "$seconds" "$@"; then return 0; fi
    echo "apt-install.sh: try $try of '$*' failed or passed $seconds s" >&2
    # An install cut short leaves its packages half configured.
    sudo timeout --kill-after=10 60 dpkg --configure -a || true
    sleep $((try * 5))
  done
  return 1
}
apt=(apt-get -o Acquire::Retries=3 -o Acquire::http::Timeout=20 -o Acquire::https::Timeout=20 -o DPkg::Lock::Timeout=60)
bounded 120 "${apt[@]}" update -qq
bounded 240 "${apt[@]}" install --yes --no-install-recommends "$@" > /dev/null
