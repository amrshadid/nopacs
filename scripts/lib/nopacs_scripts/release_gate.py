# SPDX-License-Identifier: Apache-2.0
"""What the last job of the checks accepts, and what a release asks for
before it publishes. Plain functions: arguments in, data out.
"""

import re

# The check names a pull request into main or a maintenance branch reports,
# and only such a pull request: the last job of checks.yml and that of
# release-proof.yml.
REQUIRED = ("Release gate", "The report")

# The jobs of checks.yml that may be skipped, each with the answer of the
# changes job that skips it. A job that is not here may never be skipped when
# the change holds code, so a new job is held to that until it is listed.
SKIPPED_WITHOUT = {
    "postgres": "postgres",
    "server": "reception",
    "proof-reception": "reception",
    "bench": "reception",
    "s3": "s3",
    "contract": "contract",
    "windows": "full",
    "macos": "full",
    "proof": "full",
    "bits32": "full",
}

# The jobs a change to documentation alone runs.
ALWAYS = ("changes", "docs")


def refused(results, answers, release):
    """The reasons the jobs do not amount to a pass (none when they do).

    results maps each job to success, failure, cancelled or skipped; answers
    is what the changes job said, each "true" or "false"; release says the
    run is of a pull request that would publish. A skipped job counts only
    when the changes job answered that its area is untouched: counted always,
    a wrong condition would leave the tests out and still be green.
    """
    reasons = []
    for name in sorted({"code", "full"} | set(SKIPPED_WITHOUT.values())):
        if answers.get(name) not in ("true", "false"):
            reasons.append("the changes job gave no answer for %s: %r" % (name, answers.get(name)))
    if release and answers.get("full") != "true":
        reasons.append("a release is checked in full, and this run was not")
    for job in ALWAYS:
        if job not in results:
            reasons.append("%s is missing" % job)
    for job, result in sorted(results.items()):
        if result == "success":
            continue
        if result == "skipped" and job not in ALWAYS:
            if answers.get("code") == "false":
                continue
            area = SKIPPED_WITHOUT.get(job)
            if area and answers.get(area) == "false" and answers.get("full") == "false":
                continue
        reasons.append("%s: %s" % (job, result))
    return reasons


def not_waited_for(workflow):
    """The jobs of checks.yml, given as text, that its last job does not wait
    for: one left out could fail and change nothing."""
    jobs = re.findall(r"^  ([a-z][a-z0-9_-]*):$", workflow.split("\njobs:\n", 1)[1], re.M)
    last = workflow.split("\n  ci-passed:\n", 1)[1]
    needs = re.findall(r"^      - ([a-z][a-z0-9_-]*)$", last.split("    steps:\n", 1)[0], re.M)
    return sorted(set(jobs) - set(needs) - {"ci-passed"})


def untested(parents, trees, checks):
    """The reasons a commit may not be published (none when it may).

    parents are the commit's parents; trees maps the commit ("") and its
    second parent to their git trees; checks lists the check runs on the
    second parent, each {"name", "status", "conclusion", "app"}. A release is
    the merge of a pull request, so what was tested is its second parent, and
    the merge must hold the same files: a merge that brought in others, a
    push without a pull request and a merge past red checks publish nothing.
    """
    if len(parents) != 2:
        return ["the commit is not the merge of a pull request"]
    head = parents[1]
    if not trees.get("") or trees.get("") != trees.get(head):
        return ["the merge does not hold the files that were tested at %s" % head[:12]]
    reasons = []
    for name in REQUIRED:
        found = [c for c in checks if c["name"] == name and c["app"] == "github-actions"]
        if not found:
            reasons.append("no check named %s on %s" % (name, head[:12]))
        for c in found:
            if c["status"] != "completed" or c["conclusion"] != "success":
                reasons.append("%s on %s: %s" % (name, head[:12], c["conclusion"] or c["status"]))
    return reasons


def self_test():
    """Returns the cases that do not answer as expected (none when sound)."""
    areas = sorted(set(SKIPPED_WITHOUT.values()) - {"full"})
    full = dict({a: "true" for a in areas}, code="true", full="true")
    fast = dict({a: "false" for a in areas}, code="true", full="false")
    docs = dict(fast, code="false")
    jobs = dict({j: "success" for j in SKIPPED_WITHOUT}, changes="success", docs="success", race="success")
    ran_fast = dict(jobs, **{j: "skipped" for j in SKIPPED_WITHOUT})
    ran_docs = dict(ran_fast, race="skipped")
    ok = [{"name": n, "status": "completed", "conclusion": "success", "app": "github-actions"} for n in REQUIRED]
    red = [dict(ok[0], conclusion="failure"), ok[1]]
    running = [ok[0], dict(ok[1], status="in_progress", conclusion=None)]
    same, other = {"": "t1", "b": "t1"}, {"": "t1", "b": "t2"}
    cases = (
        ("a full run, all green", refused(jobs, full, True), 0),
        ("the fast lane, its areas untouched", refused(ran_fast, fast, False), 0),
        ("documentation alone", refused(ran_docs, docs, False), 0),
        ("a skipped job on a full run", refused(dict(jobs, windows="skipped"), full, True), 1),
        ("the race tests skipped in the fast lane", refused(dict(ran_fast, race="skipped"), fast, False), 1),
        ("a touched area skipped", refused(ran_fast, dict(fast, s3="true"), False), 1),
        ("a cancelled job", refused(dict(jobs, macos="cancelled"), full, True), 1),
        ("a failed job in documentation alone", refused(dict(ran_docs, docs="failure"), docs, False), 1),
        ("the documentation checks skipped", refused(dict(ran_docs, docs="skipped"), docs, False), 1),
        ("a release in the fast lane", refused(ran_fast, fast, True), 1),
        ("no answer from the changes job", refused(jobs, dict(full, full=""), False), 1),
        ("a new job that was skipped", refused(dict(jobs, new="skipped"), full, True), 1),
        ("a tested merge", untested(["a", "b"], same, ok), 0),
        ("a push without a pull request", untested(["a"], same, ok), 1),
        ("a merge that holds other files", untested(["a", "b"], other, ok), 1),
        ("a red check", untested(["a", "b"], same, red), 1),
        ("a check still running", untested(["a", "b"], same, running), 1),
        ("no checks", untested(["a", "b"], same, []), 2),
        ("one green and one red of a name", untested(["a", "b"], same, ok + red), 1),
        ("a check of another app", untested(["a", "b"], same, [dict(c, app="other") for c in ok]), 2),
        ("a job the last one does not wait for",
         not_waited_for("\njobs:\n  a:\n  b:\n\n  ci-passed:\n    needs:\n      - a\n    steps:\n"), 1),
    )
    return ["%s: %r" % (name, got) for name, got, want in cases if len(got) != want]
