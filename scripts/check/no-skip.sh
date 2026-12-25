#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# no-skip.sh LOG...
#
# Fails when a verbose go test log holds a skipped test. A scale test skips
# itself when what it needs is missing (an environment variable, a tool, a
# database), and go test still exits 0: a measurement job that skipped its
# test shows green and has measured nothing. Every test a scale job runs is
# meant to run there, so one skip is a failure, named with its reason.
set -euo pipefail

if [ "$#" -eq 0 ]; then
  echo "usage: no-skip.sh LOG..." >&2
  exit 2
fi

status=0
for log in "$@"; do
  if [ ! -s "$log" ]; then
    echo "::error::$log is missing or empty: the test's output was not kept"
    status=1
    continue
  fi
  # The reason go test prints sits on the lines just before "--- SKIP".
  if grep -q -e '^[[:space:]]*--- SKIP:' "$log"; then
    echo "::error::a test in $log was skipped, so it measured nothing:"
    grep -B2 -e '^[[:space:]]*--- SKIP:' "$log" | sed 's/^/  /'
    status=1
  fi
done
exit "$status"
