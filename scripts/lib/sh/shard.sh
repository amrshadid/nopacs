#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# shard.sh K N: of the Go packages on standard input, one per line, those of
# shard K of N, so that N machines test them side by side.
#
# The packages whose tests take longest are dealt out first, the longest
# first, and the others after them in the order they came: forward, then
# backward, then forward again, so the shard with the longest package gets
# the shortest of the next round. Dealt by the order of their names alone, a
# new package moves every one after it, and once put the two longest on one
# machine, where they ran past their limit.
#
# The list needs no upkeep to be right: a package missing from it is tested
# all the same, and one that is gone is passed over. Add a package when its
# race tests take more than about ten minutes.
set -euo pipefail

k=${1:?usage: shard.sh K N < packages}
n=${2:?usage: shard.sh K N < packages}

awk -v k="$k" -v n="$n" '
	BEGIN {
		count = split("api driver/sqlite receive backup deface correct tui servecmd registry deid/check send deidjob", long, " ")
	}
	NF { all[++total] = $1 }
	END {
		for (i = 1; i <= count; i++)
			for (j = 1; j <= total; j++)
				if (all[j] ~ ("/internal/" long[i] "$")) { order[++m] = all[j]; taken[j] = 1 }
		for (j = 1; j <= total; j++)
			if (!(j in taken)) order[++m] = all[j]
		for (i = 1; i <= m; i++) {
			place = (i - 1) % n
			if (int((i - 1) / n) % 2) place = n - 1 - place
			if (place == k - 1) print order[i]
		}
	}'
