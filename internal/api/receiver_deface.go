// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/deface"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// messageDefaceBelowNotAdmin answers a receiver whose defacing is set below
// what its tenant requires, from a caller who is not the installation's
// admin.
const messageDefaceBelowNotAdmin = "receiver.deface: the tenant's setting deface is required; only an admin on the installation, " +
	"or the local operator, turns defacing down for a receiver, as only they set the tenant's setting"

// messageDefaceMasked answers a change of a receiver's defacing through a
// masked key.
const messageDefaceMasked = "a masked key may not set a receiver's defacing"

// messageUndefacedNotAdmin answers a release undefaced from a caller who is
// not the installation's admin, or who calls with a masked key.
const messageUndefacedNotAdmin = "release_undefaced: only an admin on the installation, with a key that is not masked, " +
	"archives a held file with its face, as only they set the tenant's setting deface"

// detailUndefaced is the detail of a release's entry that says it archives
// the file undefaced.
const detailUndefaced = "undefaced"

// undefacedGuard is the guard of a release undefaced: guard, the release's
// own role on the tenant, and the installation's admin, both checked again
// in the release's transaction, so a grant revoked meanwhile refuses it.
func (c *core) undefacedGuard(d access.Decision, guard tenant.Guard) tenant.Guard {
	onInstallation := d.Actor(master.Installation, master.RoleAdmin)
	return func(ctx context.Context) error {
		if err := c.master.CheckActor(ctx, onInstallation); err != nil {
			return err
		}
		if guard == nil {
			return nil
		}
		return guard(ctx)
	}
}

// defaceModeValue returns the mode a request's DefaceMode names; a value the
// contract does not define is Invalid.
func defaceModeValue(field string, m v1.DefaceMode) (tenant.DefaceMode, error) {
	switch m {
	case v1.DefaceMode_DEFACE_MODE_UNSPECIFIED:
		return tenant.DefaceFollow, nil
	case v1.DefaceMode_DEFACE_MODE_OFF:
		return tenant.DefaceOff, nil
	case v1.DefaceMode_DEFACE_MODE_ON:
		return tenant.DefaceOn, nil
	case v1.DefaceMode_DEFACE_MODE_REQUIRED:
		return tenant.DefaceRequired, nil
	}
	return tenant.DefaceFollow, invalid(field, "is unspecified, off, on or required")
}

// defaceModeMessage is the contract's DefaceMode for m.
func defaceModeMessage(m tenant.DefaceMode) v1.DefaceMode {
	switch m {
	case tenant.DefaceOff:
		return v1.DefaceMode_DEFACE_MODE_OFF
	case tenant.DefaceOn:
		return v1.DefaceMode_DEFACE_MODE_ON
	case tenant.DefaceRequired:
		return v1.DefaceMode_DEFACE_MODE_REQUIRED
	}
	return v1.DefaceMode_DEFACE_MODE_UNSPECIFIED
}

// checkDeface judges a receiver's defacing as a create (stored nil) or an
// update sets it, and sets result's mark of who set it: a masked key may not
// change it, since what a series keeps of a face is a de-identification
// choice; and a mode below the tenant's required (off or on) is the
// installation admin's to set, since the tenant's setting is. It reports
// whether the change is written under the guard that checks the
// installation's admin again (markGuard). A mode left as it was is never
// refused, and keeps its mark, so a receiver set down before the tenant
// required defacing can still be changed otherwise.
//
// The mark (tenant.Receiver.DefaceByInstallation) says an admin of the
// installation set the mode: each change of the mode sets it to whether the
// caller is one, so a mode a tenant's admin chose while the tenant did not
// require defacing gives way to a requirement set later
// (tenant.EffectiveDeface).
func (c *core) checkDeface(ctx context.Context, d access.Decision, p tenant.Pipeline, stored *tenant.Receiver, result *tenant.Receiver) (bool, error) {
	before := tenant.DefaceFollow
	if stored != nil {
		before = stored.Deface
		result.DefaceByInstallation = stored.DefaceByInstallation
	}
	if result.Deface == before {
		return false, nil
	}
	if d.Masked() {
		return false, fault.New(fault.Denied, messageDefaceMasked)
	}
	byInstallation := byInstallationAdmin(d)
	result.DefaceByInstallation = byInstallation && result.Deface != tenant.DefaceFollow
	mode, err := c.values().OnTenant(p).Deface(ctx)
	if err != nil {
		return false, err
	}
	if !result.Deface.Below(tenant.DefaceMode(mode)) {
		return result.DefaceByInstallation, nil
	}
	if err := mayMark(d, messageDefaceBelowNotAdmin); err != nil {
		return false, err
	}
	return true, nil
}

// byInstallationAdmin reports whether the caller is an admin of the
// installation, with a key that is not masked: the one who may set a
// receiver's or rule's defacing below the tenant's required.
func byInstallationAdmin(d access.Decision) bool {
	return mayMark(d, messageDefaceBelowNotAdmin) == nil
}

// withDefacing fills each series message of out with the defacing the
// catalog keeps for the series of items at the same place, read for the
// page at once (tenant.SeriesDefacings). A series with no record keeps none.
//
// What defacing did names no value of a file, so a masked key reads it too.
// Why it did not apply does: not_a_head tells that the body part is not the
// head's, localizer the Image Type. A masked key is given no such value of a
// series archived as received, and so not that reason either. Two more read as
// a fit too poor in every series (tenant.MaskedDefaceCause): a head outside the
// proven size tells a child, and a head not found in the view tells a wide
// field of view or a label of another part. How well the head fitted is left
// out of all three, since the measures beside the reason would tell them apart.
func withDefacing(ctx context.Context, p tenant.SeriesDefacings, masked bool, items []tenant.CatalogSeries, out []*v1.Series) error {
	for start := 0; start < len(items); start += tenant.MaxDefacingBatch {
		part := items[start:min(start+tenant.MaxDefacingBatch, len(items))]
		uids := make([]string, 0, len(part))
		for _, s := range part {
			if s.SeriesUID != "" {
				uids = append(uids, s.SeriesUID)
			}
		}
		if len(uids) == 0 {
			continue
		}
		got, err := p.SeriesDefacings(ctx, uids)
		if err != nil {
			return err
		}
		for i, s := range part {
			d, ok := got[s.SeriesUID]
			withheld := masked && s.AsReceived && leftAlone(d)
			if masked {
				d.Reason = maskedSeriesReason(d.Reason)
				if d.Reason == tenant.MaskedCauseFitTooPoor {
					d.HeadOverlap, d.MaskInView = 0, 0
				}
			}
			if ok && !withheld {
				out[start+i].Defacing = defacingMessage(&d)
			}
		}
	}
	return nil
}

// maskedSeriesReason is a series' reason as a masked key reads it:
// tenant.MaskedDefaceCause for those that tell the patient's age or size, the
// field of view or the body part. A localizer's stays: the key is given the
// Image Type of a de-identified series, and no record of one archived as
// received (leftAlone).
func maskedSeriesReason(reason string) string {
	switch reason {
	case tenant.DefaceCauseOutsideProvenSize,
		tenant.DefaceCauseHeadNotFound:
		return tenant.MaskedDefaceCause(reason)
	}
	return reason
}

// leftAlone reports whether d records a series defacing left as it came for
// what its headers say it is, rather than for how removing its face went.
func leftAlone(d tenant.SeriesDefacing) bool {
	if d.Defaced || d.Reason == "" {
		return false
	}
	r := deface.Reason(d.Reason)
	return r == deface.ReasonLocalizer || !r.Applies()
}

// defacingMessage is the contract's Defacing for a series' record, nil for
// none.
func defacingMessage(d *tenant.SeriesDefacing) *v1.Defacing {
	if d == nil {
		return nil
	}
	return &v1.Defacing{Defaced: d.Defaced, Reason: d.Reason, Method: d.Method, HeadOverlap: d.HeadOverlap,
		MaskInView: d.MaskInView, VoxelsChanged: d.VoxelsChanged}
}
