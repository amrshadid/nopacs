// SPDX-License-Identifier: Apache-2.0

package api

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/query"
)

// TestProfileChangesJudgesTheUnlistedUIDsLikeTheEngine guards the judgment a
// dry run makes of a field a profile might have changed: SOP Instance UID of
// Concatenation Source and Creator-Version UID, which no table row names,
// follow SOP Instance UID and Device UID in the engine (PS3.15 E.1.1 item
// 5), so under the basic profile both are judged changed, under Retain UIDs
// (which keeps SOP Instance UID) the concatenation source is judged kept
// and Creator-Version UID, which no option lists, judged changed, and a field no twin explains (Rows
// is kept, no twin) is judged as before.
func TestProfileChangesJudgesTheUnlistedUIDsLikeTheEngine(t *testing.T) {
	t.Parallel()
	basic := profile.AnnexE("basic")
	judge := func(bases ...string) func(uint32) bool {
		t.Helper()
		e, problems := profile.Expand(&v1.ProfileDocument{Bases: bases}, profile.Shipped())
		if problems != nil {
			t.Fatalf("expanding the profile: %v", problems)
		}
		f, err := profileChanges(e)
		if err != nil {
			t.Fatal(err)
		}
		return func(tag uint32) bool { return f(query.Field{Path: []query.Step{{Tag: tag}}}) }
	}
	const (
		concatSource   = 0x00200242
		creatorVersion = 0x00089123
		rows           = 0x00280010
	)
	changed := judge(basic)
	for _, c := range []struct {
		name string
		tag  uint32
		want bool
	}{
		{"Concatenation Source under basic", concatSource, true},
		{"Creator-Version UID under basic", creatorVersion, true},
		{"Rows under basic", rows, false},
	} {
		if got := changed(c.tag); got != c.want {
			t.Errorf("%s: judged changed %v, want %v", c.name, got, c.want)
		}
	}
	retained := judge(basic, profile.AnnexE("retain-uids"))
	if retained(concatSource) || !retained(creatorVersion) {
		t.Errorf("under Retain UIDs the concatenation source is kept and Creator-Version UID still remapped, judged changed: source %v, creator %v", retained(concatSource), retained(creatorVersion))
	}
}
