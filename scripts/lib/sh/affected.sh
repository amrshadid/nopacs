#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# affected.sh BASE: the Go packages whose tests a change since BASE (a commit
# or branch) can change the outcome of, one per line, or "./..." when the
# change reaches every package.
#
# A package is affected when one of its files changed, or when it, or its
# tests, import a package with a changed file, at any depth: go list -test
# lists each package's test variant, test binary and external test package
# ("p [p.test]", "p.test", "p_test") with every package it builds with,
# and each stands for p. A change to the module (go.mod, go.sum), to the Makefile, to the
# shared test kit, to the contract (api/, gen/) or to CONFORMANCE.md, whose
# tables tests compare with the archive, is not traced: everything is
# tested.
#
# Used by the pull request checks and by "make check-quick", so CI and a
# laptop test the same set.
set -euo pipefail

base=${1:?usage: affected.sh BASE}
module=$(go list -m)

changed=$(
	git diff --no-renames --name-only "$(git merge-base "$base" HEAD)" HEAD
	git diff --no-renames --name-only HEAD
	git ls-files --others --exclude-standard
)
changed=$(printf '%s\n' "$changed" | sort -u | sed '/^$/d')

if grep -Eq '^(go\.mod|go\.sum|Makefile|CONFORMANCE\.md|internal/testkit/|gen/|api/)' <<< "$changed"; then
	echo "./..."
	exit 0
fi

# The package each changed file belongs to: the nearest directory above it
# that go list knows as a package of the module, so a Go file, test data
# and a file a package embeds all count as a change to that package. A file
# under no package (documentation, scripts) touches none.
pkgs=$(go list ./...)
touched=""
while IFS= read -r f; do
	[ -n "$f" ] || continue
	d=$f
	while [ "$d" != "${d%/*}" ]; do
		d=${d%/*}
		if grep -qxF "$module/$d" <<< "$pkgs"; then
			touched+="$module/$d"$'\n'
			break
		fi
	done
done <<< "$changed"
if [ -z "$touched" ]; then
	exit 0
fi

# Every package whose own files or tests build with a touched one. The test
# variant "p [p.test]" and the test binary "p.test" both stand for p.
go list -test -f '{{.ImportPath}} {{join .Deps " "}}' ./... |
	TOUCHED="$touched" awk '
		BEGIN { n = split(ENVIRON["TOUCHED"], t, "\n"); for (i = 1; i <= n; i++) if (t[i] != "") want[t[i]] = 1 }
		{
			p = $1
			sub(/\.test$/, "", p)
			sub(/_test$/, "", p)
			hit = (p in want)
			for (i = 2; i <= NF && !hit; i++) if ($i in want) hit = 1
			if (hit) print p
		}' |
	sort -u
