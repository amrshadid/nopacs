// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"sort"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// stepsOfStudy returns the steps not canceled whose order names the Study
// Instance UID uid (at status when it is not empty), by id, without their
// values. A step is found by the keyed digest of its UID, which two steps
// can share only when one's UID is the other's remapped form, so each
// candidate's sealed value is opened and its UID compared whole: the answer
// holds no step of another study. The requirement has already refused a
// masked key, since whether the archive holds an order for a UID is an
// original value.
func (c *core) stepsOfStudy(ctx context.Context, d access.Decision, p tenant.Pipeline, tenantName, uid string,
	status tenant.WorklistStepStatus) ([]tenant.WorklistStep, error) {
	if err := d.RefuseOriginals(); err != nil {
		return nil, err
	}
	key, err := c.reg.UIDKey(ctx, tenantName)
	if err != nil {
		return nil, err
	}
	remapped, asReceived := worklist.JoinKeys(key, uid)
	clear(key)
	ref, _ := d.Tenant()
	seen := map[string]bool{}
	var out []tenant.WorklistStep
	for _, jk := range []string{remapped, asReceived} {
		rows, err := p.WorklistStepsByJoin(ctx, jk)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if seen[row.ID] || (status != "" && row.Status != status) {
				continue
			}
			seen[row.ID] = true
			plain, err := place.OpenWorklistStep(c.keys, ref.ID, row.ID, row.Sealed)
			if err != nil {
				return nil, err
			}
			opened, err := worklist.ParseStep(string(plain))
			if err != nil {
				return nil, fault.Wrap(fault.Internal, err, "a kept step could not be read")
			}
			if opened.StudyUID == uid {
				row.Sealed = nil
				out = append(out, row)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
