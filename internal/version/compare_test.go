// SPDX-License-Identifier: Apache-2.0

package version

import "testing"

// TestDiffer guards when a client warns about the server's build: releases
// differ only by major or minor number, a development build only when it is
// not the same build, and a server that reports nothing never warns.
func TestDiffer(t *testing.T) {
	cases := []struct {
		name          string
		local, remote Info
		want          bool
	}{
		{"same release", Info{Version: "v1.2.0"}, Info{Version: "v1.2.0"}, false},
		{"patch differs", Info{Version: "v1.2.0"}, Info{Version: "v1.2.7"}, false},
		{"minor differs", Info{Version: "v1.2.0"}, Info{Version: "v1.3.0"}, true},
		{"major differs", Info{Version: "v1.2.0"}, Info{Version: "v2.2.0"}, true},
		{"development against release", Info{Version: "v0.0.0-20261117120000-0123456789ab"}, Info{Version: "v0.0.0"}, true},
		{"same development build", Info{Version: "v0.0.0-20261117120000-0123456789ab", Commit: "0123456789ab"}, Info{Version: "v0.0.0-20261117120000-0123456789ab", Commit: "0123456789ab"}, false},
		{"development builds of two commits", Info{Version: "unknown", Commit: "aaaaaaaaaaaa"}, Info{Version: "unknown", Commit: "bbbbbbbbbbbb"}, true},
		{"unknown builds, no commit known", Info{Version: "unknown", Commit: "unknown"}, Info{Version: "unknown", Commit: "unknown"}, false},
		{"a release with a leading zero is no release", Info{Version: "v01.2.0"}, Info{Version: "v1.2.0"}, true},
		{"server reports nothing", Info{Version: "v1.2.0"}, Info{}, false},
		{"pre-release, short and full commit of one build", Info{Version: "v0.1.0-rc.1", Commit: "1b13e6be24a7"}, Info{Version: "v0.1.0-rc.1", Commit: "1b13e6be24a7d90547d40fe9c69a3da8593fd67b"}, false},
		{"pre-release, full and short commit of one build", Info{Version: "v0.1.0-rc.1", Commit: "1b13e6be24a7d90547d40fe9c69a3da8593fd67b"}, Info{Version: "v0.1.0-rc.1", Commit: "1b13e6be24a7"}, false},
		{"pre-release, two commits", Info{Version: "v0.1.0-rc.1", Commit: "1b13e6be24a7"}, Info{Version: "v0.1.0-rc.1", Commit: "2c24f7cf35b8d90547d40fe9c69a3da8593fd67b"}, true},
		{"a prefix too short to name a commit", Info{Version: "v0.1.0-rc.1", Commit: "1b13e6be24a7"}, Info{Version: "v0.1.0-rc.1", Commit: "1b13"}, true},
		{"a build with changes is not the clean build", Info{Version: "v0.1.0-rc.1", Commit: "1b13e6be24a7-dirty"}, Info{Version: "v0.1.0-rc.1", Commit: "1b13e6be24a7d90547d40fe9c69a3da8593fd67b"}, true},
	}
	for _, c := range cases {
		if got := Differ(c.local, c.remote); got != c.want {
			t.Errorf("%s: Differ(%+v, %+v) = %v, want %v", c.name, c.local, c.remote, got, c.want)
		}
	}
}

// TestNamesTellAlikeVersionsApart guards the warning's words: two builds of
// one version are named with their commits, two versions by the versions.
func TestNamesTellAlikeVersionsApart(t *testing.T) {
	l, r := Names(Info{Version: "v0.1.0-rc.1", Commit: "aaaaaaaaaaaa"}, Info{Version: "v0.1.0-rc.1", Commit: "bbbbbbbbbbbb"})
	if l != "v0.1.0-rc.1 (commit aaaaaaaaaaaa)" || r != "v0.1.0-rc.1 (commit bbbbbbbbbbbb)" {
		t.Errorf("alike versions named %q and %q", l, r)
	}
	if l, r := Names(Info{Version: "v1.2.0", Commit: "a"}, Info{Version: "v1.3.0", Commit: "b"}); l != "v1.2.0" || r != "v1.3.0" {
		t.Errorf("two versions named %q and %q", l, r)
	}
}
