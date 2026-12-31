// SPDX-License-Identifier: Apache-2.0

package pullwindow

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// TestAWindowIsWrittenAsItIsRead guards the words of a window: what a person
// types is read to the days it names and written back in one form, runs of
// days short, whatever the order typed.
func TestAWindowIsWrittenAsItIsRead(t *testing.T) {
	for typed, want := range map[string]string{
		"mon-fri 19:00-06:00":             "mon-fri 19:00-06:00",
		"Sun,Sat 00:00-24:00":             "sat,sun 00:00-24:00",
		"daily 22:00-05:00":               "daily 22:00-05:00",
		"fri-mon 01:00-02:00":             "mon,fri-sun 01:00-02:00",
		"mon,wed,thu,fri,sun 1:00-2:00":   "mon,wed-fri,sun 1:00-2:00",
		"  tue-tue   10:00-11:00  ":       "tue 10:00-11:00",
		"sat-thu,fri,fri-fri 03:00-04:00": "daily 03:00-04:00",
	} {
		w, err := Parse(typed)
		if err != nil || Text(w) != want {
			t.Errorf("%q is %q, %v; want %q", typed, Text(w), err, want)
		}
	}
	for _, bad := range []string{"", "mon", "19:00-06:00", "mon-fri 19:00", "someday 19:00-06:00", "mon- 19:00-06:00", "mon 19:00 - 06:00"} {
		if w, err := Parse(bad); fault.KindOf(err) != fault.Invalid {
			t.Errorf("%q is read as %v, %v", bad, w, err)
		}
	}
	list, err := ParseList("mon-fri 19:00-06:00; sat,sun 00:00-24:00")
	if err != nil || len(list) != 2 || ListText(list) != "mon-fri 19:00-06:00; sat,sun 00:00-24:00" {
		t.Errorf("a list is %v, %v", list, err)
	}
	if got := Describe(&v1.Node{}); got != "at any time" {
		t.Errorf("no window is %q", got)
	}
}
