// SPDX-License-Identifier: Apache-2.0

package deidjob

import (
	"context"

	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A profile re-run makes a newer version's work on the pixels (a pixel
// rule's fill, PS3.15 E.3.1 and its Clean Pixel Data Option, or an embedded
// overlay cleared) over the archived pixels only when they are the pixels
// received, so the result is what a reception under the newer version
// makes of the same file (receive.TightenOptions.PixelsAsReceived).

// deviceTags are the elements a template is chosen by: Manufacturer
// (0008,0070), Manufacturer's Model Name (0008,1090) and Station Name
// (0008,1010).
var deviceTags = []uint32{0x00080070, 0x00081090, 0x00081010}

// pixelsAsReceived answers, for receive.TightenFile, whether the newer
// version's pixel rules, stacked over the tenant's base as a reception runs
// them, decide the archived image of in as they decided the image received
// and, when a.Changes says its pixels would change, whether the newer
// version's work over them is a reception's: "" when so, or the cause of
// the hold. It is so when all of these hold:
//
//   - every condition of every stacked pixel rule of the newer version
//     reads what it read from the file received: a fact of the reception
//     still known, or an element the older version keeps as received
//     (a.Kept, by tag), and a rule that fills by template finds its device
//     in elements the older version keeps; otherwise the rule that decides
//     the archived file may not be the one that decided the file received,
//     whether or not one matches it now (receive.TightenPixelConditions);
//   - whenever the newer version has a pixel rule, or would change the
//     pixels, no pixel rule worked on the archived pixels at reception: the
//     older version has none of its own, and the file's method record says
//     none filled them (a.Worked), whatever base profile was stacked over
//     the older version then, whose work the record names
//     (receive.TightenPixelRules otherwise);
//   - in the same case, the file's record and the series' catalog record
//     say it was not defaced, wholly or in part (tenant.SeriesDefacings),
//     and no correction ever rewrote the instance (tenant.EverCorrected),
//     which may have edited an element a condition reads, such as
//     Modality: its bytes are the reception's
//     (receive.TightenPixelsNotOriginal otherwise).
//
// The version that made the file, run again, decided its pixels at
// reception: nothing is asked of it, unless it would change them, which
// takes an overlay an earlier build left embedded in them. The catalog is read only
// when the newer version has a pixel rule or would change the pixels. An
// error is a database that does not answer.
func (j *judge) pixelsAsReceived(ctx context.Context, in tenant.SeriesInstance, older, newer tenant.ProfileRef, facts receptionFacts,
	a receive.ArchivedImage) (string, error) {
	if older == newer && !a.Changes {
		return "", nil
	}
	rules := j.pixelRules[newer]
	for _, r := range rules {
		rule := r.GetRule()
		for _, c := range rule.GetWhen() {
			if !judgeable(c.GetSubject(), facts, a.Kept) {
				return receive.TightenPixelConditions, nil
			}
		}
		if _, byTemplate := rule.GetAction().(*v1.PixelRule_RedactByTemplate); byTemplate {
			for _, t := range deviceTags {
				if !a.Kept[t] {
					return receive.TightenPixelConditions, nil
				}
			}
		}
	}
	if len(rules) == 0 && !a.Changes {
		return "", nil
	}
	if a.Worked || len(j.expanded[older].GetPixelRules()) > 0 {
		return receive.TightenPixelRules, nil
	}
	if a.Defaced || !validUID(a.SeriesUID) || !validUID(in.SOPInstanceUID) {
		return receive.TightenPixelsNotOriginal, nil
	}
	d, err := j.p.SeriesDefacing(ctx, a.SeriesUID)
	if err != nil {
		return "", err
	}
	if d != nil && (d.Defaced || d.Reason == tenant.DefaceCausePartly) {
		return receive.TightenPixelsNotOriginal, nil
	}
	ever, err := j.p.EverCorrected(ctx, []string{in.SOPInstanceUID})
	if err != nil {
		return "", err
	}
	if _, rewritten := ever[in.SOPInstanceUID]; rewritten {
		return receive.TightenPixelsNotOriginal, nil
	}
	return "", nil
}

// defacingMethod returns, for receive.TightenFile, the defacing method the
// catalog's record of the series of seriesUID names, "" when it records
// none: what a rewrite of a defaced file records again (PS3.15 E.3.2),
// once the file is found to record the same. An error is a database that
// does not answer.
func (j *judge) defacingMethod(ctx context.Context, seriesUID string) (string, error) {
	if !validUID(seriesUID) {
		return "", nil
	}
	d, err := j.p.SeriesDefacing(ctx, seriesUID)
	if err != nil || d == nil {
		return "", err
	}
	return d.Method, nil
}

// withoutPixelRules returns e without its pixel rules, for the layer rule's
// comparison of element rules (judge.loosens); e itself when it has none.
func withoutPixelRules(e *v1.ExpandedProfile) *v1.ExpandedProfile {
	if len(e.GetPixelRules()) == 0 {
		return e
	}
	out, _ := proto.Clone(e).(*v1.ExpandedProfile)
	out.PixelRules = nil
	for _, l := range out.GetLayers() {
		l.PixelRules = 0
	}
	return out
}
