// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"slices"
	"testing"

	"github.com/amrshadid/nopacs/internal/deface"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestEveryReasonHoldsOrRecords guards what required and on promise of a
// series that comes whole and is not defaced: for every reason the engine
// gives (deface.Reasons), and every other word of the closed list
// (tenant.DefaceCauses), required holds the images or records why they are
// archived, holding every one that may show a face, and on records it. A
// reason that did neither would archive a face in silence, as localizer and
// not_a_head once did. Each word given is one a store keeps.
func TestEveryReasonHoldsOrRecords(t *testing.T) {
	reasons := deface.Reasons()
	for _, r := range reasons {
		if !slices.Contains(tenant.DefaceCauses, string(r)) {
			t.Errorf("%s is not among the causes a store keeps", r)
		}
	}
	for _, c := range tenant.DefaceCauses {
		if !slices.Contains(reasons, deface.Reason(c)) {
			reasons = append(reasons, deface.Reason(c))
		}
	}
	for _, r := range reasons {
		// A localizer's header may say it shows another part of the body.
		for _, face := range slices.Compact([]bool{r.Applies(), r.Applies() && r != deface.ReasonLocalizer}) {
			v := judgeDefaced(tenant.DefaceRequired, r, face, nil, false)
			if v.defaced || (v.hold == "") == (v.record == "") {
				t.Errorf("%s (a face %v) under required: %+v, want held or recorded", r, face, v)
			}
			if face && v.hold != string(r) {
				t.Errorf("%s may show a face and is not held for it under required: %+v", r, v)
			}
			if v = judgeDefaced(tenant.DefaceOn, r, face, nil, false); v.defaced || v.hold != "" || v.record != string(r) {
				t.Errorf("%s (a face %v) under on: %+v, want recorded", r, face, v)
			}
			// Into a series defaced whole: never archived beside it with its
			// record still saying defaced.
			whole := &tenant.SeriesDefacing{Defaced: true}
			if v = judgeDefaced(tenant.DefaceRequired, r, face, whole, true); v.hold == "" {
				t.Errorf("%s (a face %v) joins a defaced series under required: %+v, want held", r, face, v)
			}
			if v = judgeDefaced(tenant.DefaceOn, r, face, whole, true); v.record != tenant.DefaceCausePartly {
				t.Errorf("%s (a face %v) joins a defaced series under on: %+v, want partly_defaced", r, face, v)
			}
		}
	}
}

// TestJudgeKeepsTheRecordOfASeriesArchivedBefore guards the record of a
// series a later part joins: one archived without a record keeps none for a
// part outside the defacing's scope or a scout, since its first instances
// were never judged; one of scouts alone takes the reason of the slices that
// follow; and one recorded outside the scope is recorded anew for a part
// that may show a face; a part defaced into either leaves it partly_defaced.
func TestJudgeKeepsTheRecordOfASeriesArchivedBefore(t *testing.T) {
	notAHead := &tenant.SeriesDefacing{Reason: string(deface.ReasonNotAHead)}
	scouts := &tenant.SeriesDefacing{Reason: string(deface.ReasonLocalizer)}
	tilted := &tenant.SeriesDefacing{Reason: string(deface.ReasonTilt)}
	for _, c := range []struct {
		name   string
		reason deface.Reason
		before *tenant.SeriesDefacing
		want   string
	}{
		{"a short part of a series never judged", deface.ReasonNotAVolume, nil, ""},
		{"a scout in a series never judged", deface.ReasonLocalizer, nil, ""},
		{"a head that failed in a series never judged", deface.ReasonTilt, nil, "tilt"},
		{"a head that failed in a series of scouts", deface.ReasonGap, scouts, "gap"},
		{"slices of another part in a series of scouts", deface.ReasonNotAHead, scouts, "not_a_head"},
		{"another scout in a series of scouts", deface.ReasonLocalizer, scouts, ""},
		{"a short part of a series not a head", deface.ReasonNotAVolume, notAHead, ""},
		{"a head that failed in a series not a head", deface.ReasonTilt, notAHead, "tilt"},
		{"another failure of a head", deface.ReasonGap, tilted, ""},
		{"a head defaced into a series never judged", "", nil, tenant.DefaceCausePartly},
		{"a head defaced into a series not a head", "", notAHead, tenant.DefaceCausePartly},
	} {
		if v := judgeDefaced(tenant.DefaceOn, c.reason, c.reason.Applies(), c.before, true); v != (defaceVerdict{record: c.want}) {
			t.Errorf("%s: %+v, want the record %q", c.name, v, c.want)
		}
	}
}
