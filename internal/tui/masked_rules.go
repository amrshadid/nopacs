// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// This file holds what the program does not offer a masked key, a key made
// for a service outside the site (an AI assistant among them), beyond what
// writes into archived files, deletes in bulk or chooses where data goes:
// power over people's keys and grants. The server refuses each of these in
// the change's own transaction; the program leaves the keys out so a person
// at such a key is not offered what will be refused.

// maskedKeyRefusal is what a key of a row says when a masked key presses it
// on a key it may not change.
const maskedKeyRefusal = "not offered: a masked key changes only another masked key, never its own rules or a person's key"

// maskedSettingRefusal is what a masked key is told on the plain list of
// settings, which offers it no change.
const maskedSettingRefusal = "a masked key changes settings on the settings screen, which says which ones the server refuses it; this list only shows them"

// keyChangeKeys are the keys of a key's screen that change the key: its
// renewal, its expiry and its network rules (a masked caller only on another
// masked key), and its revocation (a masked caller on a masked key, itself
// included).
var keyChangeKeys = []string{"w", "x", "l"}

// keyActionsFor leaves out of a key's screen the changes the caller may not
// make of that key.
func keyActionsFor(c *ctx, k *v1.Key, acts []action) []action {
	if !c.acc.maskedKey() {
		return acts
	}
	var out []action
	for _, a := range acts {
		switch {
		case slices.Contains(keyChangeKeys, a.key) && !c.acc.mayChangeKey(k):
		case a.key == "r" && !c.acc.mayRevokeKey(k):
		default:
			out = append(out, a)
		}
	}
	return out
}

// grantChangesOffered says whether a grants list offers its changes: to any
// caller but a masked key, which may change only the grants of another
// masked key, known as such (a list of one key read from its screen).
func grantChangesOffered(c *ctx, f grantFilter) bool {
	if !c.acc.maskedKey() {
		return true
	}
	return f.keyID != "" && f.keyID != c.acc.keyID && f.targetMasked
}

// grantRoles are the roles a caller may give: never admin from a masked
// key.
func grantRoles(c *ctx) []string {
	if c.acc.maskedKey() {
		out := make([]string, 0, len(roleChoices))
		for _, w := range roleChoices {
			if w != "admin" {
				out = append(out, w)
			}
		}
		return out
	}
	return roleChoices
}
