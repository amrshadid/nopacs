# SPDX-License-Identifier: Apache-2.0
"""Add a review rule by arrows: its check shows the server's count of studies due now, nothing is stored until it is saved, then the due list shows them."""

import json
import re
import time

from nopacs_scripts.db import query

LIST = "/nopacs.v1.RetentionService/ListRetentionRules"
DOWN, RIGHT = "\x1b[B", "\x1b[C"


def rules(scene):
    """The names of lab's rules as ListRetentionRules, asked by curl, answers them."""
    code, _, body, rc = scene.curl(LIST, "-X", "POST", "-H", "Content-Type: application/json", "-H", "Connect-Protocol-Version: 1",
                                   "-d", '{"tenant": "lab"}')
    scene.require(rc == 0 and code == 200, "curl ListRetentionRules answers 200 (got %d, curl status %d)" % (code, rc))
    return [r.get("name") for r in json.loads(body or b"{}").get("rules", [])]


def run(scene):
    """A rule for the receiver raw that disposes after 1d is checked, left with esc (nothing stored), checked again and saved; the check's count is sqlite3's, and the coming-due list holds the studies."""
    # The server's shortest period is one day, and the studies just arrived, so none is due now and both come due within 30 days.
    now = int(time.time())
    arrived = query(scene.catalog(), "SELECT count(*) AS n FROM studies WHERE receiver = 'raw'")[0]["n"]
    due = query(scene.catalog(), "SELECT count(*) AS n FROM studies WHERE receiver = 'raw' AND created + 86400 <= ?", now)[0]["n"]
    scene.require(arrived > 0, "the catalog holds %d studies that arrived at raw" % arrived)
    scene.require(rules(scene) == [], "lab has no rule before")

    s = scene.program()
    scene.expect(s, "Audit log", "the home screen is drawn")
    s.press("\r")
    scene.expect(s, "lab", "the tenant list is drawn")
    s.press("\r")
    scene.expect(s, "NoPACs › Tenants › lab", "the tenant is open")
    scene.choose(s, "retention")
    scene.expect(s, "Retention of lab", "choosing retention opens the retention summary")

    def to_check():
        s.press("a")
        scene.expect(s, "Create a retention rule", "a opens the first step")
        s.press("review-now")
        s.press("\t")
        s.press(RIGHT)
        scene.expect(s, "a receiver", "the choice of what it matches is on a receiver")
        s.press("\t")
        s.press("\r")
        scene.expect(s, "Pick a receiver", "enter opens the list of receivers")
        s.press("raw")
        scene.expect(s, "1 of 2 shown", "typing raw narrows the list to the receiver raw")
        s.press("\r")
        scene.expect(s, "$ nopacs retention rule create lab review-now --receiver raw", "the command line names the receiver")
        s.press("\r")
        scene.expect(s, "Keep at least", "the second step asks for the periods")
        s.press("\t")
        s.press("1d")
        s.press("\r")
        scene.expect(s, "enter check", "enter moves on to the action, which stays review")
        s.press("\r")
        scene.expect(s, "what it would make due", "the check of the rule is shown")

    to_check()
    scene.expect(s, "Due now after the change", "the check shows the count of studies due now")
    s.read(0.3)
    m = re.search(r"Due now after the change\s+(\d+)", s.screen.text())
    scene.require(m is not None and int(m.group(1)) == due,
                  "the check's due now (%s) is sqlite3's count of the studies due under the rule (%d)" % (m.group(1) if m else None, due), s)
    s.press("\x1b")
    s.read(0.5)
    scene.require(rules(scene) == [], "esc from the check stored no rule (curl ListRetentionRules)", s)

    scene.expect(s, "periods and action", "esc from the check returns to the periods")
    s.press("\x1b")
    s.read(0.5)
    s.press("\x1b")
    scene.expect(s, "Retention of lab", "esc leaves the steps for the summary")
    to_check()
    scene.choose(s, "save the rule")
    scene.expect(s, "Rule review-now", "s saves the rule and opens its screen")
    scene.require(rules(scene) == ["review-now"], "ListRetentionRules now shows the rule")

    scene.choose(s, "due now under the rule")
    scene.expect(s, "Studies due in lab under review-now", "n lists the studies due now under the rule")
    scene.expect(s, "no study is due", "the studies are not due now, as sqlite3 counted (%d)" % due)
    s.press("\x1b")
    scene.expect(s, "Rule review-now", "esc returns to the rule")
    scene.choose(s, "coming due in 30 days")
    scene.expect(s, "within 30 days under review-now", "m lists the studies coming due within 30 days")
    s.read(0.3)
    shown = len(re.findall(r"^[> ]\s+pat-", s.screen.text(), re.M))
    scene.require(shown == arrived, "the coming-due list shows the %d studies that arrived at raw (shows %d)" % (arrived, shown), s)
    scene.quit(s, "\x03")
