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

# The jobs a pull request that publishes leaves out: the first two run as
# these targets of release-proof.yml on the same pull request, and its last
# job is asked for too; a speed is measured at night and holds no release.
LEFT_TO_PROOF = {"proof": "prove", "proof-reception": "prove-reception"}
LEFT_OUT_OF_RELEASE = set(LEFT_TO_PROOF) | {"bench"}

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
    for name in sorted({"code", "full", "release"} | set(SKIPPED_WITHOUT.values())):
        if answers.get(name) not in ("true", "false"):
            reasons.append("the changes job gave no answer for %s: %r" % (name, answers.get(name)))
    if release and (answers.get("full"), answers.get("release")) != ("true", "true"):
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
            if answers.get("release") == "true" and job in LEFT_OUT_OF_RELEASE:
                continue
            area = SKIPPED_WITHOUT.get(job)
            if area and answers.get(area) == "false" and answers.get("full") == "false":
                continue
        reasons.append("%s: %s" % (job, result))
    return reasons


def one_mac_answered(jobs):
    """Whether the macOS jobs amount to a pass though one was cancelled: one
    kind of Mac passed, every part of it, and every other job passed too or
    was never given a machine, which GitHub ends as cancelled with no runner
    and no step. One that started and was stopped, for the time it took say,
    is not that. jobs are the run's, as GitHub's API lists them; the kind is
    the second word of the name."""
    macs = [j for j in jobs if j["name"].startswith("macOS ")]
    never = [j for j in macs if j["conclusion"] == "cancelled" and not j.get("runner_name") and not j.get("steps")]
    passed = [j for j in macs if j["conclusion"] == "success"]
    lacking = {j["name"].split()[1] for j in macs if j not in passed}
    whole = {j["name"].split()[1] for j in passed} - lacking
    return bool(whole) and len(passed) + len(never) == len(macs)


def not_waited_for(workflow):
    """The jobs of checks.yml, given as text, that its last job does not wait
    for: one left out could fail and change nothing."""
    jobs = re.findall(r"^  ([a-z][a-z0-9_-]*):$", workflow.split("\njobs:\n", 1)[1], re.M)
    last = workflow.split("\n  ci-passed:\n", 1)[1]
    needs = re.findall(r"^      - ([a-z][a-z0-9_-]*)$", last.split("    steps:\n", 1)[0], re.M)
    return sorted(set(jobs) - set(needs) - {"ci-passed"})


def not_proven(proof):
    """The jobs a release leaves to the proof that release-proof.yml, given as
    text, does not run."""
    targets = set(re.findall(r"^            target: (\S+)$", proof, re.M))
    return sorted(job for job, target in LEFT_TO_PROOF.items() if target not in targets)


def other_files(trees):
    """The reasons a pull request's checks do not speak for its head (none
    when they do). trees are those of the merge that was checked and of the
    head: with a base that holds changes the head lacks they differ, and the
    release, which looks for these checks on the head, must not take them for
    its own."""
    merge, head = trees
    if merge and merge == head:
        return []
    return ["the branch lacks changes of the one it merges into, so what was checked is not what it holds: bring it up to date"]


def untested(parents, trees, checks):
    """The reasons a commit may not be published (none when it may).

    parents are the commit's parents; trees maps the commit ("") and its
    second parent to their git trees; checks lists the check runs on the
    second parent, each {"id", "name", "status", "conclusion", "app"}, of
    which the newest of a name counts: a pull request closed and opened again
    leaves the red end of its cancelled run behind. A release is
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
        for c in sorted(found, key=lambda c: c["id"])[-1:]:
            if c["status"] != "completed" or c["conclusion"] != "success":
                reasons.append("%s on %s: %s" % (name, head[:12], c["conclusion"] or c["status"]))
    return reasons


def self_test():
    """Returns the cases that do not answer as expected (none when sound)."""
    areas = sorted(set(SKIPPED_WITHOUT.values()) - {"full"})
    full = dict({a: "true" for a in areas}, code="true", full="true", release="false")
    rel = dict(full, release="true")
    fast = dict({a: "false" for a in areas}, code="true", full="false", release="false")
    docs = dict(fast, code="false")
    jobs = dict({j: "success" for j in SKIPPED_WITHOUT}, changes="success", docs="success", race="success")
    ran_fast = dict(jobs, **{j: "skipped" for j in SKIPPED_WITHOUT})
    ran_docs = dict(ran_fast, race="skipped")
    ran_rel = dict(jobs, **{j: "skipped" for j in LEFT_OUT_OF_RELEASE})
    ok = [{"id": 5, "name": n, "status": "completed", "conclusion": "success", "app": "github-actions"} for n in REQUIRED]
    red = [dict(ok[0], conclusion="failure"), ok[1]]
    running = [ok[0], dict(ok[1], status="in_progress", conclusion=None)]
    mac = {"name": "macOS Apple - Go 1.27", "conclusion": "success", "runner_name": "GitHub Actions 7", "steps": [{}]}
    none = dict(mac, name="macOS Intel - Go 1.27", conclusion="cancelled", runner_name="", steps=[])
    same, other = {"": "t1", "b": "t1"}, {"": "t1", "b": "t2"}
    cases = (
        ("a full run, all green", refused(jobs, full, False), 0),
        ("a release, its proofs left to the other workflow", refused(ran_rel, rel, True), 0),
        ("a full run that is no release leaves nothing out", refused(ran_rel, full, False), 3),
        ("a release's documentation", refused(ran_docs, dict(rel, code="false"), True), 0),
        ("the fast lane, its areas untouched", refused(ran_fast, fast, False), 0),
        ("documentation alone", refused(ran_docs, docs, False), 0),
        ("a skipped job on a full run", refused(dict(ran_rel, windows="skipped"), rel, True), 1),
        ("the race tests skipped in the fast lane", refused(dict(ran_fast, race="skipped"), fast, False), 1),
        ("a touched area skipped", refused(ran_fast, dict(fast, s3="true"), False), 1),
        ("a cancelled job", refused(dict(jobs, macos="cancelled"), rel, True), 1),
        ("a failed job in documentation alone", refused(dict(ran_docs, docs="failure"), docs, False), 1),
        ("the documentation checks skipped", refused(dict(ran_docs, docs="skipped"), docs, False), 1),
        ("a release in the fast lane", refused(ran_fast, fast, True), 1),
        ("no answer from the changes job", refused(jobs, dict(full, full=""), False), 1),
        ("a release the changes job did not see as one", refused(jobs, full, True), 1),
        ("a new job that was skipped", refused(dict(jobs, new="skipped"), rel, True), 1),
        ("a tested merge", untested(["a", "b"], same, ok), 0),
        ("a push without a pull request", untested(["a"], same, ok), 1),
        ("a merge that holds other files", untested(["a", "b"], other, ok), 1),
        ("a red check", untested(["a", "b"], same, red), 1),
        ("a check still running", untested(["a", "b"], same, running), 1),
        ("no checks", untested(["a", "b"], same, []), 2),
        ("a red run, then a green one", untested(["a", "b"], same, ok + [dict(red[0], id=4)]), 0),
        ("a green run, then a red one", untested(["a", "b"], same, ok + [dict(red[0], id=6)]), 1),
        ("a merge of the files the head holds", other_files(("t", "t")), 0),
        ("a merge with others", other_files(("t", "u")), 1),
        ("no trees", other_files(("", "")), 1),
        ("the proof lacks a target", not_proven("\n            target: prove\n"), 1),
        ("a check of another app", untested(["a", "b"], same, [dict(c, app="other") for c in ok]), 2),
        ("one Mac passed, the other was never given", [1] * one_mac_answered([mac, none]), 1),
        ("one Mac passed, the other was stopped", [1] * one_mac_answered([mac, dict(none, runner_name="r", steps=[{}])]), 0),
        ("one Mac passed, the other failed", [1] * one_mac_answered([mac, dict(mac, conclusion="failure")]), 0),
        ("every part of one Mac passed", [1] * one_mac_answered([dict(none, name="macOS Apple"), dict(mac, name="macOS Intel 1/2"), dict(mac, name="macOS Intel 2/2")]), 1),
        ("a part of the only Mac was never given", [1] * one_mac_answered([dict(none, name="macOS Apple"), dict(mac, name="macOS Intel 1/2"), dict(none, name="macOS Intel 2/2")]), 0),
        ("no Mac was given", [1] * one_mac_answered([none, none]), 0),
        ("no macOS job", [1] * one_mac_answered([dict(mac, name="Linux")]), 0),
        ("a job the last one does not wait for",
         not_waited_for("\njobs:\n  a:\n  b:\n\n  ci-passed:\n    needs:\n      - a\n    steps:\n"), 1),
    )
    return ["%s: %r" % (name, got) for name, got, want in cases if len(got) != want]
