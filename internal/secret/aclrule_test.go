// SPDX-License-Identifier: Apache-2.0

package secret

import (
	"slices"
	"strings"
	"testing"
)

// TestWindowsACLRule guards the rule a key file's owner and access list are
// judged by on Windows, on every system: the current user, SYSTEM and the
// Administrators group may own the file and be granted access; any other
// SID granted access (Users, Authenticated Users, Everyone, another
// account), any other owner, and a list that grants nobody are refused, and
// the fix removes exactly the SIDs that are not trusted.
func TestWindowsACLRule(t *testing.T) {
	const (
		user          = "S-1-5-21-1-2-3-1001"
		otherUser     = "S-1-5-21-1-2-3-1002"
		users         = "S-1-5-32-545"
		authenticated = "S-1-5-11"
		everyone      = "S-1-1-0"
	)
	for _, tc := range []struct {
		name        string
		owner       string
		sids        []string
		wantOK      bool
		wantOwner   bool
		wantOthers  []string
		wantPhrases []string
	}{
		{name: "the current user alone", owner: user, sids: []string{user}, wantOK: true},
		{name: "an ordinary file in the profile", owner: user, sids: []string{localSystemSID, administratorsSID, user}, wantOK: true},
		{name: "owned by Administrators", owner: administratorsSID, sids: []string{localSystemSID, administratorsSID, user}, wantOK: true},
		{name: "owned by SYSTEM", owner: localSystemSID, sids: []string{user}, wantOK: true},
		{name: "Users granted", owner: user, sids: []string{localSystemSID, administratorsSID, user, users},
			wantOthers: []string{users}, wantPhrases: []string{"may be opened by " + users + ","}},
		{name: "Authenticated Users and Everyone granted, Everyone twice", owner: user,
			sids:       []string{authenticated, user, everyone, everyone},
			wantOthers: []string{authenticated, everyone}, wantPhrases: []string{"may be opened by " + authenticated + ", " + everyone + ","}},
		{name: "another account granted", owner: user, sids: []string{user, otherUser},
			wantOthers: []string{otherUser}, wantPhrases: []string{otherUser}},
		{name: "owned by another account", owner: otherUser, sids: []string{user},
			wantOwner: true, wantPhrases: []string{"is owned by " + otherUser}},
		{name: "owned by Users and granted to Users", owner: users, sids: []string{user, users},
			wantOwner: true, wantOthers: []string{users}, wantPhrases: []string{"is owned by " + users, "may be opened by " + users}},
		{name: "a list that grants nobody", owner: user, sids: nil,
			wantPhrases: []string{"grants access to nobody"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			problems, setOwner, others := judgeWindowsACL(user, tc.owner, tc.sids)
			if ok := len(problems) == 0; ok != tc.wantOK {
				t.Fatalf("accepted = %v (problems %q), want %v", ok, problems, tc.wantOK)
			}
			if setOwner != tc.wantOwner {
				t.Errorf("setOwner = %v, want %v", setOwner, tc.wantOwner)
			}
			if !slices.Equal(others, tc.wantOthers) {
				t.Errorf("others = %q, want %q", others, tc.wantOthers)
			}
			text := strings.Join(problems, "; ")
			for _, p := range tc.wantPhrases {
				if !strings.Contains(text, p) {
					t.Errorf("problems %q do not say %q", text, p)
				}
			}
			for _, trusted := range []string{localSystemSID, administratorsSID} {
				if slices.Contains(others, trusted) {
					t.Errorf("the fix would remove %s, which the rule trusts", trusted)
				}
			}
		})
	}
}

// TestWindowsFixCommands guards the icacls commands a refusal suggests: the
// owner is set first only when it must be, the user is granted full control
// with inherited entries dropped, and only the untrusted SIDs are removed,
// written as *SID with the path quoted.
func TestWindowsFixCommands(t *testing.T) {
	const path = `C:\Users\someone\AppData\Roaming\nopacs\nopacs.key`
	const user = "S-1-5-21-1-2-3-1001"

	got := renderCommands(fixCommands(path, user, false, []string{"S-1-5-32-545", "S-1-1-0"}))
	want := `icacls "` + path + `" /inheritance:r /grant:r *` + user + `:F, then icacls "` + path + `" /remove *S-1-5-32-545 *S-1-1-0`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	got = renderCommands(fixCommands(path, user, true, nil))
	want = `icacls "` + path + `" /setowner *` + user + `, then icacls "` + path + `" /inheritance:r /grant:r *` + user + `:F`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
