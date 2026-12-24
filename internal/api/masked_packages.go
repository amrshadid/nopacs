// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A masked key's package left out, when it was planned, every instance
// whose pixels were not known clean then (leaveOutMaskedPixels). What the
// archive judges clean can change after: an administrator turns
// deface.masked-pictures off, or a package planned before a rule was
// stricter is fetched later. So the members of a masked key's package are
// judged again whenever a part is laid out for a fetch, by the same
// judgment (pixelGate.stored), with the tenant's setting as it is then, and
// a part that holds a member refused now is refused whole, 403 before any
// byte: a part's bytes, its ETag, its manifest and the ranges a resumed
// download asks are fixed when it is planned, so a member cannot be dropped
// from it, only the part withheld. The refusal says which reason and that a
// new package leaves such instances out and lists them.

// messageRepackage is the end of the refusal of a masked key's package part
// that holds an instance its judgment now refuses.
const messageRepackage = "; this package was planned when its instances were allowed, and a part holding one is not served: make a new package, which leaves such instances out and lists them"

// judgeMasked refuses the part whose members are rows when the package was
// made by a masked key and one member's pixels are not, now, known clean:
// a Denied error with that member's reason. Each member is found as the
// catalog holds it now by its SOP Instance UID, judged by its archived
// header (a prepared package's member by the instance it was converted
// from, whose pixels it holds), and judged once per UID and archived
// checksum however many members name it. Nil for a package of a key that
// is not masked.
func (s *packageSource) judgeMasked(ctx context.Context, rows []tenant.PackageMember) error {
	if !s.pk.Masked {
		return nil
	}
	g := s.c.pixelGateOn(s.st)
	g.heads, g.bound = &s.heads, s.bound
	for start := 0; start < len(rows); start += tenant.MaxCRCLookup {
		batch := rows[start:min(start+tenant.MaxCRCLookup, len(rows))]
		uids := make([]string, len(batch))
		for i, m := range batch {
			uids[i] = m.SOPInstanceUID
		}
		paths, err := s.p.InstanceSeriesPaths(ctx, uids)
		if err != nil {
			return err
		}
		for _, m := range batch {
			path, ok := paths[m.SOPInstanceUID]
			if !ok {
				return fault.New(fault.DataLoss, "an instance of the package is no longer in the catalog")
			}
			if err := s.judgeMember(ctx, g, path, m); err != nil {
				return err
			}
		}
	}
	return nil
}

// judgeMember judges one member of a masked key's package, at path.
func (s *packageSource) judgeMember(ctx context.Context, g *pixelGate, path label.Path, m tenant.PackageMember) error {
	in, err := s.p.HeldInstance(ctx, path, m.SOPInstanceUID)
	if err != nil {
		return instanceFailure(err, path)
	}
	if err := refuseAsReceived(s.d, in); err != nil {
		return err
	}
	perr, err := g.stored(ctx, s.stores.Source(checkedread.InstanceObject(in, "", path)).Store(), in)
	if err != nil {
		return err
	}
	if perr != nil {
		return fault.New(fault.Denied, perr.Message+messageRepackage)
	}
	return nil
}
