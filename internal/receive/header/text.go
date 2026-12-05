// SPDX-License-Identifier: Apache-2.0

package header

import (
	"cmp"
	"slices"

	"github.com/amrshadid/nopacs/internal/core/naming"
)

// textVRs are the value representations whose value is text (PS3.5 6.2):
// what a naming rule's placeholder or extractor reads.
var textVRs = map[string]bool{
	"AE": true, "AS": true, "CS": true, "DA": true, "DS": true, "DT": true, "IS": true, "LO": true, "LT": true,
	"PN": true, "SH": true, "ST": true, "TM": true, "UC": true, "UI": true, "UR": true, "UT": true,
}

// TextValues returns the data set's top-level attributes whose value is
// text, at most most of them, each as Lookup gives it, keyed by tag: the
// attributes a naming rule can read from a file, which a test of a rule
// sends in place of the file. Those first reports (the attributes the rule
// reads, naming.SpecReads; nil for none) are taken before the rest, each
// part in tag order, so the bound never cuts an attribute the rule needs
// for one it does not, such as a private or high-group attribute behind
// hundreds of others. An attribute a naming rule may not name
// (naming.ParseAttribute: the file meta information, a group length) and a
// value longer than naming.MaxValueLength are left out. The second result
// reports whether attributes were left out for the bound most.
func (h *Header) TextValues(most int, first func(naming.Tag) bool) (map[naming.Tag]string, bool) {
	tags := make([]naming.Tag, 0, len(h.byTag))
	for t, e := range h.byTag {
		nt := naming.Tag(t)
		if !textVRs[e.VR] || e.ValueSkipped {
			continue
		}
		if _, err := naming.ParseAttribute(nt.String()); err != nil {
			continue
		}
		tags = append(tags, nt)
	}
	slices.SortFunc(tags, func(a, b naming.Tag) int {
		if first != nil {
			switch fa, fb := first(a), first(b); {
			case fa && !fb:
				return -1
			case fb && !fa:
				return 1
			}
		}
		return cmp.Compare(a, b)
	})
	out := make(map[naming.Tag]string, min(len(tags), most))
	cut := false
	for _, t := range tags {
		v, _ := h.Lookup(t)
		if len(v) > naming.MaxValueLength {
			continue
		}
		if len(out) == most {
			cut = true
			break
		}
		out[t] = v
	}
	return out, cut
}
