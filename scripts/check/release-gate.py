#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The two gates in front of a release (lib/nopacs_scripts/release_gate.py).

  release-gate.py --self-test
      tries the rules on planted cases, and that the last job of checks.yml
      waits for every other
  release-gate.py jobs
      the last job of the checks: RESULTS is toJSON(needs), RELEASE is true
      on a pull request that would publish, whose merge must then hold the
      files its head holds (needs the checkout's parents, gh and GH_TOKEN)
  release-gate.py same-files
      that last rule alone, for the proof's last job
  release-gate.py tested COMMIT
      before publishing: COMMIT is the merge of a pull request whose checks
      passed on the same files (needs git's history, gh and GH_TOKEN)
  release-gate.py released VERSION COMMIT
      prints "no" when VERSION has no published release, "this" when it was
      made from COMMIT, "other" when from another
  git tag | release-gate.py before VERSION
      prints the tag of the newest stable release below VERSION
  git tag | release-gate.py names VERSION
      prints the image's names that move to VERSION, one per line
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
        # filter=latest: of a job run again in one run, its last result.
        lines = out("gh", "api", "--paginate", "--jq", ".check_runs[] | {id, name, status, conclusion, app: .app.slug}",
                    "repos/%s/commits/%s/check-runs?per_page=100&filter=latest" % (os.environ["GITHUB_REPOSITORY"], parents[1]))
        checks = [json.loads(line) for line in lines.splitlines() if line.strip()]
    return gate.untested(parents, trees, checks)


def tree(ref):
    done = subprocess.run(["git", "rev-parse", "-q", "--verify", ref + "^{tree}"], capture_output=True, text=True)
    return done.stdout.strip()


def released(version, commit):
    """Whether the version's release is out, and of this commit. Only "not
    found" says there is none: any other failure of the question stops the
    run, since the answer decides whether to publish."""
    asked = subprocess.run(["gh", "api", "--jq", ".draft", "repos/%s/releases/tags/v%s" % (os.environ["GITHUB_REPOSITORY"], version)],
                           capture_output=True, text=True)
    if asked.returncode != 0:
        if "HTTP 404" in asked.stderr:
            return "no"
        raise SystemExit("release-gate: GitHub did not say whether v%s is released: %s" % (version, asked.stderr.strip()))
    if asked.stdout.strip() != "false":
        return "no"
    made_from = out("gh", "api", "--jq", ".sha", "repos/%s/commits/v%s" % (os.environ["GITHUB_REPOSITORY"], version)).strip()
    return "this" if made_from == out("git", "rev-parse", commit).strip() else "other"


def main(args):
    if args == ["--self-test"]:
        checks, proof = (open(os.path.join(ROOT, ".github", "workflows", n), encoding="utf-8").read() for n in ("checks.yml", "release-proof.yml"))
        reasons = (gate.self_test() + ["release_line: case %r" % (c,) for c in release_line.self_test()]
                   + ["checks.yml: the last job does not wait for " + j for j in gate.not_waited_for(checks)]
                   + ["release-proof.yml: does not run what a release leaves to it: " + j for j in gate.not_proven(proof)])
    elif args == ["jobs"]:
        needs = json.loads(os.environ["RESULTS"])
        results = {job: v["result"] for job, v in needs.items()}
        for job, result in sorted(results.items()):
            print("%s: %s" % (job, result))
        # GitHub names what became of a job no machine took "abandoned" here,
        # a word its documentation does not list, and "cancelled" in the
        # list of jobs. So any end but these two is judged by that list.
        if results.get("macos") not in ("success", "skipped"):
            lines = out("gh", "api", "--paginate", "--jq", ".jobs[] | {name, conclusion, runner_name, steps}",
                        "repos/%s/actions/runs/%s/jobs?per_page=100" % (os.environ["GITHUB_REPOSITORY"], os.environ["GITHUB_RUN_ID"]))
            if gate.one_mac_answered([json.loads(line) for line in lines.splitlines() if line.strip()]):
                print("macos: GitHub gave no machine for one kind of Mac; the other passed")
                results["macos"] = "success"
        release = os.environ.get("RELEASE") == "true"
        reasons = gate.refused(results, needs.get("changes", {}).get("outputs", {}), release)
        if release:
            reasons += gate.other_files((tree("HEAD"), tree("HEAD^2")))
    elif args == ["same-files"]:
        reasons = gate.other_files((tree("HEAD"), tree("HEAD^2")))
    elif len(args) == 2 and args[0] == "tested":
        reasons = tested(args[1])
    elif len(args) == 3 and args[0] == "released":
        print(released(args[1], args[2]))
        return 0
    elif len(args) == 2 and args[0] == "names":
        for name in release_line.moving_names(args[1], sys.stdin.read().split()):
            print(name)
        return 0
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
