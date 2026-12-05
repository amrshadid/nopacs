# SPDX-License-Identifier: Apache-2.0
"""Grant a key a role on a tenant by picking the key from a list; the server's WhoAmI, asked by curl with that key, answers the role."""

import json

from nopacs_scripts.checks.tui_real.scene import rows_marked

WHOAMI = "/nopacs.v1.AccessService/WhoAmI"
DOWN, RIGHT = "\x1b[B", "\x1b[C"


def whoami(scene, key):
    """WhoAmI asked by curl with key; the principal's grants as (tenant, role) pairs."""
    code, _, body, rc = scene.curl(WHOAMI, "-X", "POST", "-H", "Content-Type: application/json", "-H", "Connect-Protocol-Version: 1",
                                   "-d", "{}", key=key)
    scene.require(rc == 0 and code == 200, "curl WhoAmI with the new key answers 200 (got %d, curl status %d)" % (code, rc))
    grants = json.loads(body or b"{}").get("principal", {}).get("grants", [])
    return [(g.get("scope", {}).get("tenant", ""), g.get("role", "")) for g in grants]


def run(scene):
    """A key made by the command line, with no grant, is picked by arrows on the grant form of lab and given operator; WhoAmI then says operator on lab."""
    key = scene.m("key", "create", "--holder", "tui grant", "--no-expiry").splitlines()[0].strip()
    key_id = key.split("_")[1]
    scene.require(whoami(scene, key) == [], "the new key holds no grant before")

    s = scene.program()
    scene.expect(s, "Audit log", "the home screen is drawn")
    s.press("\r")
    scene.expect(s, "lab", "the tenant list is drawn")
    s.press("\r")
    scene.expect(s, "NoPACs › Tenants › lab", "the tenant is open")
    scene.choose(s, "grants")
    scene.expect(s, "Grants on tenant lab", "choosing grants opens the tenant's grants")
    s.press("a")
    scene.expect(s, "Set a role on tenant lab", "a opens the grant form")
    scene.expect(s, "none picked: enter opens the list", "no key is picked for the person")
    s.press("\r")
    scene.expect(s, "Pick a key for key", "enter opens the list of keys")
    scene.expect(s, "tui grant", "the list shows each key's holder")

    # Down arrow to the new key's row: the list is the server's, in its order.
    for _ in range(20):
        if key_id in rows_marked(s):
            break
        s.press(DOWN)
        s.read(0.2)
    scene.require(key_id in rows_marked(s), "the arrows reach the new key's row", s)
    scene.expect(s, "$ nopacs grant set %s --role" % key_id, "the command line shows the key under the cursor at once")
    s.press("\r")
    scene.expect(s, "%s  (tui grant" % key_id, "enter picks the key into the form")

    # The role is a choice beside the key: right arrow to operator.
    want = "--role operator --tenant lab"
    for _ in range(5):
        if s.wait_for(want, 0.5):
            break
        s.press(RIGHT)
    scene.expect(s, "$ nopacs grant set %s %s" % (key_id, want), "the command line shows operator on lab")
    s.press("\r")
    # The form leads to a summary that changes nothing; the role is set from it.
    scene.expect(s, "Set a role: summary", "the summary of the grant opens before anything is set")
    scene.expect(s, "key %s gets operator on" % key_id, "the summary says which key gets which role")
    scene.require(whoami(scene, key) == [], "the summary changed nothing: the key still holds no grant", s)
    scene.expect(s, "$ nopacs grant set %s %s" % (key_id, want), "the summary shows the command it will run")
    s.press("\r")
    scene.expect(s, "key %s now holds operator on tenant lab" % key_id, "the screen says the grant was set")

    got = whoami(scene, key)
    scene.require(got == [("lab", "ROLE_OPERATOR")], "WhoAmI with the new key answers operator on lab (got %s)" % got, s)
    scene.quit(s)

