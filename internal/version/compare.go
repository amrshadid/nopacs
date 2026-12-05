// SPDX-License-Identifier: Apache-2.0

package version

import (
	"strconv"
	"strings"
)

// release reads a clean release version, vMAJOR.MINOR.PATCH with nothing after
// the patch number, and returns its major and minor numbers. Anything else
// (a pseudo-version made from a commit, a pre-release, a build with changes,
// "unknown") is a development build and reports false.
func release(v string) (major, minor int, ok bool) {
	rest, found := strings.CutPrefix(v, "v")
	if !found {
		return 0, 0, false
	}
	parts := strings.Split(rest, ".")
	if len(parts) != 3 {
		return 0, 0, false
	}
	nums := [3]int{}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || p != strconv.Itoa(n) {
			return 0, 0, false
		}
		nums[i] = n
	}
	return nums[0], nums[1], true
}

// Differ says whether a client of build local should warn that the server it
// talks to is build remote. Two releases are alike when their major and minor
// numbers agree: a patch release changes no contract, so warning on it would
// teach people to ignore the warning. When either side is a development build
// there is no number to trust, so the two are alike only when they are the
// same build: the same version and, when both name one, the same commit. A
// remote that reports no version at all (a server older than the field) is
// never a difference, since nothing can be compared.
func Differ(local, remote Info) bool {
	if remote.Version == "" {
		return false
	}
	lmaj, lmin, lok := release(local.Version)
	rmaj, rmin, rok := release(remote.Version)
	if lok && rok {
		return lmaj != rmaj || lmin != rmin
	}
	if local.Version != remote.Version {
		return true
	}
	return local.Commit != unknown && remote.Commit != unknown &&
		remote.Commit != "" && !sameCommit(local.Commit, remote.Commit)
}

// minCommit is the shortest commit prefix taken to name a commit: git's own
// shortest abbreviation.
const minCommit = 7

// sameCommit says whether two names of a commit name the same one. A build
// may carry the full revision (the container image is stamped with it) or
// its first twelve characters (the binaries), so a name that begins the
// other, at least minCommit long, is the same commit. A build with changes
// ("-dirty") is the same only as itself.
func sameCommit(a, b string) bool {
	if a == b {
		return true
	}
	if strings.HasSuffix(a, "-dirty") || strings.HasSuffix(b, "-dirty") {
		return false
	}
	short, long := a, b
	if len(short) > len(long) {
		short, long = long, short
	}
	return len(short) >= minCommit && strings.HasPrefix(long, short)
}

// Names returns how a warning names two builds Differ told apart: their
// versions, or, when the versions read alike, each with its commit, so the
// warning never says "v1 and v1".
func Names(local, remote Info) (localName, remoteName string) {
	if local.Version != remote.Version {
		return local.Version, remote.Version
	}
	return local.Version + " (commit " + local.Commit + ")", remote.Version + " (commit " + remote.Commit + ")"
}
