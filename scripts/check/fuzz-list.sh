#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# fuzz-list.sh PACKAGE:FUNCTION...
#
# Compares the fuzz targets make fuzz runs (given as arguments, the
# Makefile's FUZZ_TARGETS) with the fuzz functions the test files declare.
# A target declared and never listed is never fuzzed, and go test raises no
# error for it; a listed target the code no longer declares fails make fuzz
# only when it reaches it. Either way the two lists must be the same.
set -euo pipefail

root=$(git rev-parse --show-toplevel)
cd "$root"

listed=$(printf '%s\n' "$@" | sort -u)
declared=$(git grep -o -E '^func Fuzz[A-Za-z0-9_]*' -- '*_test.go' |
  sed -E 's#^(.*)/[^/]+_test\.go:func (Fuzz[A-Za-z0-9_]*)$#\1:\2#' | sort -u)

missing=$(comm -13 <(printf '%s\n' "$listed") <(printf '%s\n' "$declared") | sed '/^$/d')
stale=$(comm -23 <(printf '%s\n' "$listed") <(printf '%s\n' "$declared") | sed '/^$/d')

status=0
if [ -n "$missing" ]; then
  echo "fuzz targets in the code that make fuzz does not run (add them to FUZZ_TARGETS):" >&2
  printf '%s\n' "$missing" | sed 's/^/  /' >&2
  status=1
fi
if [ -n "$stale" ]; then
  echo "fuzz targets in FUZZ_TARGETS that the code does not declare:" >&2
  printf '%s\n' "$stale" | sed 's/^/  /' >&2
  status=1
fi
[ "$status" -eq 0 ] && echo "fuzz-list: $(printf '%s\n' "$listed" | wc -l | tr -d ' ') targets, the same in the Makefile and the code"
exit "$status"
