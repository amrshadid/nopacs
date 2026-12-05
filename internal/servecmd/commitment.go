// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/commitment"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// commitmentConfig returns what a DIMSE receiver's storage commitment
// service of the tenant is made from: the tenant's database from the
// registry at each request (as Query/Retrieve reads it), the UID a
// receiver archives an instance under from the tenant's running pipeline
// (its keyed remapping where the receiver de-identifies), the installation
// key that seals a request's own values, commitment.timeout read at each
// request, and the writer of audit entries in batches for refusals. The
// listener adds the sending of reports, through the senders' supervisor.
func commitmentConfig(w qrWiring, pipes *runningPipelines, tenantName string) *commitment.Config {
	values := settingvalue.Reader{Master: w.d.Master}
	q := w.config(tenantName)
	tenantID := func(ctx context.Context) (string, error) {
		row, err := w.d.Master.TenantByName(ctx, tenantName)
		return row.ID, err
	}
	return &commitment.Config{
		Tenant: tenantName,
		Store:  q.Store,
		ArchivedUID: func(ctx context.Context, receiver, uid string) (string, error) {
			p, ok := pipes.get(tenantName)
			if !ok {
				return "", fault.New(fault.Unavailable, "the tenant's reception pipeline is not running")
			}
			row, err := p.TransferRow(ctx, receiver, uid, tenant.SHA256{})
			return row.SOPInstanceUID, err
		},
		// The class an instance is stored under is read from its series'
		// metadata file, from its storage or a replica in step, as the image
		// level of a query reads it (qr.SeriesInstanceClasses).
		StoredClasses: func(ctx context.Context, path label.Path) (map[string]string, bool, error) {
			p, err := q.Store()
			if err != nil {
				return nil, false, err
			}
			sc, err := p.CatalogSeries(ctx, path)
			if err != nil {
				return nil, false, err
			}
			stores := checkedread.NewStores(place.Opener{Values: values, Keys: w.d.Keys, StaleUploadAge: -1}, func(ctx context.Context, name string) (string, error) {
				row, err := w.d.Master.TenantByName(ctx, name)
				return row.ID, err
			}, p, tenantName)
			defer stores.Close()
			classes, found, err := qr.SeriesInstanceClasses(ctx, stores, sc)
			if err != nil || !found {
				return nil, false, err
			}
			out := make(map[string]string, len(classes))
			for uid, c := range classes {
				out[uid] = c.SOPClassUID
			}
			return out, true, nil
		},
		Seal: func(ctx context.Context, receiver, id string, plain []byte) ([]byte, error) {
			tid, err := tenantID(ctx)
			if err != nil {
				return nil, err
			}
			return place.SealCommitmentRequest(w.d.Keys, tid, receiver, id, plain)
		},
		Open: func(ctx context.Context, receiver, id string, sealed []byte) ([]byte, error) {
			tid, err := tenantID(ctx)
			if err != nil {
				return nil, err
			}
			return place.OpenCommitmentRequest(w.d.Keys, tid, receiver, id, sealed)
		},
		TransactionKey: func(ctx context.Context, receiver, transaction string) (string, error) {
			p, ok := pipes.get(tenantName)
			if !ok {
				return "", fault.New(fault.Unavailable, "the tenant's reception pipeline is not running")
			}
			return p.CommitmentKey(ctx, receiver, transaction)
		},
		// The bound of every caller a block of the receiver admits, the
		// one Query/Retrieve callers are held to.
		CallerAssociations: func(ctx context.Context) (int, error) {
			p, err := q.Store()
			if err != nil {
				return 0, err
			}
			return values.OnTenant(p).QRCallerAssociations(ctx)
		},
		Timeout: func(ctx context.Context) (time.Duration, error) {
			p, err := q.Store()
			if err != nil {
				return 0, err
			}
			return values.OnTenant(p).CommitmentTimeout(ctx)
		},
		Audit: func(p tenant.Pipeline, e master.AuditEntry) {
			if w.d.Access != nil {
				w.d.Access.RecordEntryTo(p, e)
			}
		},
		ProcessStart: processStart,
		NewID:        randid.ID,
	}
}

// processStart is when this process started: a commitment request kept before
// it was kept by an earlier process, and is the one its requestor's retry
// replaces. It is read once, not at each service, because a receiver's edit
// makes its service again and the requests this process acknowledged must
// stay taken.
var processStart = time.Now().UTC()
