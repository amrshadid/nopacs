// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"errors"
	"slices"

	"github.com/amrshadid/go-dicom/dataset"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// maxWarnedProfiles bounds how many instances a preview reads to judge: one
// for each profile version the target's instances were made under.
const maxWarnedProfiles = 4

// warnCannotJudge is the warning of an edit the judge would refuse for a
// reason that is not about an attribute (the profile version cannot be run,
// or a lookup table decided nothing): the edit is refused, so the preview
// says so, in fixed words that name no value.
const warnCannotJudge = "the tenant's profile cannot judge the edited file, so the edit would be refused"

// editWarnings answers what the de-identification check would say of the
// edit before it is made: the first instance of each profile version the
// target's instances carry is edited in memory and judged, as Edit would
// judge it, and each refusal's sentence is a warning. A sentence names an
// attribute, a profile version and its rule, never a value; a judge that
// refuses for a reason of no attribute adds warnCannotJudge. Anything that
// stops the trial (an unreadable file, a storage that does not answer, a
// change the library would refuse) adds no warning: the preview is not
// refused for it, and the edit itself says why when it is made.
func (e *Engine) editWarnings(ctx context.Context, targets []tenant.EditTarget, changes []EditChange) []string {
	if e.cfg.Judge == nil || e.cfg.OpenStorage == nil {
		return nil
	}
	var out []string
	seen := map[tenant.ProfileRef]bool{}
	resolver, _ := e.cfg.Judge.(profileResolver)
	for _, t := range targets {
		// The version the judge runs over the instance, which for an
		// instance of none of its own is its receiver's, not the zero ref.
		key := t.Profile
		if resolver != nil {
			if ref, err := resolver.EditProfile(ctx, t); err == nil {
				key = ref
			}
		}
		if seen[key] {
			continue
		}
		if len(seen) == maxWarnedProfiles {
			break
		}
		seen[key] = true
		st, err := e.cfg.OpenStorage(ctx, t.Storage)
		if err != nil {
			continue
		}
		old, err := readAll(ctx, st, t.Key, t.Size)
		if err != nil || receive.CheckRewritable(old, 0) != nil {
			continue
		}
		nb, err := receive.RewriteFile(old, 0, func(ds *dataset.Dataset) error { return applyChanges(ds, changes) })
		if err != nil {
			continue
		}
		err = e.cfg.Judge.JudgeEdit(ctx, EditedFile{Target: t, File: nb, Set: setTags(changes), Removed: removedTags(changes)})
		var r *refusalError
		switch {
		case errors.As(err, &r):
			out = append(out, r.Error())
		case fault.KindOf(err) == fault.Precondition && !slices.Contains(out, warnCannotJudge):
			out = append(out, warnCannotJudge)
		}
	}
	return out
}
