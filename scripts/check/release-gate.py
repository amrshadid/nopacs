#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The two gates in front of a release (lib/nopacs_scripts/release_gate.py).

  release-gate.py --self-test
      tries the rules on planted cases, and that the last job of checks.yml
      waits for every other
  release-gate.py jobs
      the last job of the checks: RESULTS is toJSON(needs), RELEASE is true
      on a pull request that would publish
  release-gate.py tested COMMIT
      before publishing: COMMIT is the merge of a pull request whose checks
      passed on the same files (needs git's history, gh and GH_TOKEN)
  git tag | release-gate.py before VERSION
      prints the tag of the newest stable release below VERSION
"""

import json
import os
import subprocess
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
sys.path.insert(0, os.path.join(ROOT, "scripts", "lib"))
from nopacs_scripts import release_gate as gate  # noqa: E402
from nopacs_scripts import release_line  # noqa: E402


def out(*args):
    return subprocess.run(args, check=True, capture_output=True, text=True).stdout


def tested(commit):
    parents = out("git", "rev-list", "--parents", "-n", "1", commit).split()[1:]
    trees = {"": out("git", "rev-parse", commit + "^{tree}").strip()}
    checks = []
    if len(parents) == 2:
        trees[parents[1]] = out("git", "rev-parse", parents[1] + "^{tree}").strip()
        # filter=latest: of a job run again on this commit, its last result.
        lines = out("gh", "api", "--paginate", "--jq", ".check_runs[] | {name, status, conclusion, app: .app.slug}",
                    "repos/%s/commits/%s/check-runs?per_page=100&filter=latest" % (os.environ["GITHUB_REPOSITORY"], parents[1]))
        checks = [json.loads(line) for line in lines.splitlines() if line.strip()]
    return gate.untested(parents, trees, checks)


def main(args):
    if args == ["--self-test"]:
        with open(os.path.join(ROOT, ".github", "workflows", "checks.yml"), encoding="utf-8") as f:
            reasons = gate.self_test() + ["checks.yml: the last job does not wait for " + j for j in gate.not_waited_for(f.read())]
    elif args == ["jobs"]:
        needs = json.loads(os.environ["RESULTS"])
        results = {job: v["result"] for job, v in needs.items()}
        for job, result in sorted(results.items()):
            print("%s: %s" % (job, result))
        reasons = gate.refused(results, needs.get("changes", {}).get("outputs", {}), os.environ.get("RELEASE") == "true")
    elif len(args) == 2 and args[0] == "tested":
        reasons = tested(args[1])
    elif len(args) == 2 and args[0] == "before":
        tag = release_line.before(args[1], sys.stdin.read().split())
        if tag is None:
            print("release-gate: no stable release below %s among the tags" % args[1], file=sys.stderr)
            return 1
        print(tag)
        return 0
    else:
        print(__doc__, file=sys.stderr)
        return 2
    for reason in reasons:
        print(("::error::" if os.environ.get("GITHUB_ACTIONS") else "") + reason)
    print("release-gate %s: %s" % (args[0], "refused" if reasons else "passed"))
    return 1 if reasons else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
