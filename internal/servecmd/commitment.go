// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/commitment"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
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
		NewID: randid.ID,
	}
}
