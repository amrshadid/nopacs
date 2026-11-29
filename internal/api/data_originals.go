package api

import (
	"context"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// refuseOriginals returns the refusal of a masked key reading what the query
// names when a scan the read will go through holds an instance archived as
// received, from the catalog's flags alone and before the first message: the
// instances are refused one at a time as the stream meets them, which for a
// subject that holds de-identified sessions before the one as received would
// end the stream with a refusal after it had sent files. Any other caller
// reads whatever the query names.
func (q readQuery) refuseOriginals(ctx context.Context, p tenant.Pipeline, d access.Decision) error {
	if !d.Masked() {
		return nil
	}
	switch {
	case q.instance != "":
		in, err := p.HeldInstance(ctx, label.Path{Subject: q.subject, Session: q.session, Scan: q.scan}, q.instance)
		if err != nil {
			return err
		}
		return refuseAsReceived(d, in)
	case q.scan != "":
		scan, err := lookupScan(ctx, p, label.Path{Subject: q.subject, Session: q.session, Scan: q.scan})
		if err != nil {
			return err
		}
		if scan.AsReceived {
			return d.RefuseOriginals()
		}
		return nil
	case q.session != "":
		return q.refuseSession(ctx, p, d, q.session)
	}
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		got, err := p.ListSessions(ctx, tenant.SessionFilter{SubjectLabel: q.subject, Order: tenant.OrderLabel}, page)
		if err != nil {
			return err
		}
		for _, se := range got.Items {
			if q.after != nil && label.Fold(se.Label) < q.after.session {
				continue
			}
			if !se.AsReceived {
				continue
			}
			if err := q.refuseSession(ctx, p, d, se.Label); err != nil {
				return err
			}
		}
		if got.Next == "" {
			return nil
		}
		page.Cursor = got.Next
	}
}

// refuseSession returns the refusal of a masked key reading the scans of a
// session from the position the query resumes after, when one holds an
// instance archived as received.
func (q readQuery) refuseSession(ctx context.Context, p tenant.Pipeline, d access.Decision, session string) error {
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		got, err := p.ListScans(ctx, tenant.ScanFilter{SubjectLabel: q.subject, SessionLabel: session, Order: tenant.OrderLabel}, page)
		if err != nil {
			return err
		}
		for _, sc := range got.Items {
			if a := q.after; a != nil && label.Fold(sc.SessionLabel) == a.session && label.Fold(sc.Label) < a.scan {
				continue
			}
			if sc.AsReceived {
				return d.RefuseOriginals()
			}
		}
		if got.Next == "" {
			return nil
		}
		page.Cursor = got.Next
	}
}
