// SPDX-License-Identifier: Apache-2.0

package secret

import (
	"slices"
	"strings"
)

// The rule a Windows access list is judged by is kept here, apart from
// perm_windows.go, which reads the owner and the access list through the
// Win32 security functions. The rule takes and returns plain strings, so it
// is built and tested on every system, not only on Windows.

// Well-known SIDs (Microsoft, "Well-known SIDs"): the local system account,
// which is the operating system itself, and the built-in Administrators
// group.
const (
	localSystemSID    = "S-1-5-18"
	administratorsSID = "S-1-5-32-544"
)

// trustedOnWindows reports whether sid may own or open a key file of user on
// Windows: user itself, SYSTEM, or the Administrators group. SYSTEM is the
// operating system, which reads every file whatever its list says, and an
// administrator holds the privilege to take ownership of any file
// (SeTakeOwnershipPrivilege) and then to rewrite its list, so naming either
// of them hides the file from nobody who could not read it anyway. A file a
// user makes in their own profile is granted to both by inheritance, and an
// elevated process makes Administrators the owner of what it creates, so
// refusing them would refuse every ordinary file and protect nothing. This
// is the rule Win32-OpenSSH applies to a private key file
// (check_secure_file_permission in contrib/win32/win32compat/
// w32-sshfileperm.c), less its exception for TrustedInstaller, which a key
// file has no reason to name.
func trustedOnWindows(sid, user string) bool {
	return sid == user || sid == localSystemSID || sid == administratorsSID
}

// judgeWindowsACL returns what is wrong with a key file of user whose owner
// is owner and whose access list grants access to sids: an owner that is not
// trusted (an owner may always rewrite the list, whatever it says now),
// every SID granted access that is not trusted, and a list that grants
// nobody at all. setOwner reports whether the fix must give the file to user
// first, and others lists the SIDs the fix must remove, each once, in the
// order the list names them. No problems means the file is private.
func judgeWindowsACL(user, owner string, sids []string) (problems []string, setOwner bool, others []string) {
	for _, s := range sids {
		if !trustedOnWindows(s, user) && !slices.Contains(others, s) {
			others = append(others, s)
		}
	}
	if !trustedOnWindows(owner, user) {
		setOwner = true
		problems = append(problems, "is owned by "+owner+", not by the current user "+user+", SYSTEM or Administrators")
	}
	if len(others) > 0 {
		problems = append(problems, "may be opened by "+strings.Join(others, ", ")+
			", not only by the current user, SYSTEM and Administrators")
	}
	if len(sids) == 0 {
		problems = append(problems, "grants access to nobody, not even the current user")
	}
	return problems, setOwner, others
}

// fixCommands returns the arguments of the icacls commands that make path
// private to user: make user the owner when setOwner is true, drop inherited
// entries and give user full control, then remove each SID in others. The
// result is narrower than the rule needs (it drops the inherited SYSTEM and
// Administrators entries too), which is the access list a new key file is
// given. icacls takes a SID written as *S-1-....
func fixCommands(path, user string, setOwner bool, others []string) [][]string {
	var cmds [][]string
	if setOwner {
		cmds = append(cmds, []string{path, "/setowner", "*" + user})
	}
	cmds = append(cmds, []string{path, "/inheritance:r", "/grant:r", "*" + user + ":F"})
	if len(others) > 0 {
		remove := []string{path, "/remove"}
		for _, s := range others {
			remove = append(remove, "*"+s)
		}
		cmds = append(cmds, remove)
	}
	return cmds
}

// renderCommands writes icacls commands as a person would type them, with the
// path quoted, joined by "then".
func renderCommands(cmds [][]string) string {
	var parts []string
	for _, args := range cmds {
		parts = append(parts, `icacls "`+args[0]+`" `+strings.Join(args[1:], " "))
	}
	return strings.Join(parts, ", then ")
}
