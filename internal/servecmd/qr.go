// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"crypto/sha256"
	"sync/atomic"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/receive/dimse"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/send"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// qrWiring is what each DIMSE receiver's Query/Retrieve service is made
// from: the tenant's database from the registry at each request, the
// server's one count of reads open (shared with the API and the senders),
// the reads replicas served counted with the others', the writer of audit
// entries in batches, and the senders' supervisor, through which a C-MOVE
// connects as the sender it names. The supervisor is made after the
// receivers, so it is read when a move is made.
type qrWiring struct {
	d       Deps
	reg     *registry.Registry
	reads   *checkedread.Slots
	counts  *checkedread.Counts
	senders *atomic.Pointer[send.Supervisor]
}

// config returns the Query/Retrieve configuration of a receiver of the
// tenant.
func (w qrWiring) config(tenantName string) *qr.Config {
	values := settingvalue.Reader{Master: w.d.Master}
	opener := place.Opener{Values: values, Keys: w.d.Keys, StaleUploadAge: -1}
	tenantID := func(ctx context.Context, name string) (string, error) {
		row, err := w.d.Master.TenantByName(ctx, name)
		return row.ID, err
	}
	return &qr.Config{
		Tenant: tenantName,
		Store: func() (tenant.Pipeline, error) {
			st, err := w.reg.Store(tenantName)
			if err != nil {
				return nil, err
			}
			p, ok := st.(tenant.Pipeline)
			if !ok {
				return nil, fault.New(fault.Internal, "the tenant's database lacks the catalog a query reads")
			}
			return p, nil
		},
		Stores: func(p tenant.Pipeline) *checkedread.Stores {
			return checkedread.NewStores(opener, tenantID, p, tenantName).WithCounts(w.counts)
		},
		Reads:    w.reads,
		Settings: func(p tenant.Pipeline) qr.Settings { return values.OnTenant(p) },
		Audit: func(p tenant.Pipeline, e master.AuditEntry) {
			if w.d.Access != nil {
				w.d.Access.RecordEntryTo(p, e)
			}
		},
		AuditEmpty: func(p tenant.Pipeline, e master.AuditEntry, query [sha256.Size]byte) {
			if w.d.Access != nil {
				w.d.Access.RecordRepeatTo(p, e, query)
			}
		},
		// The listener gives the service its own logger, which names the
		// receiver.
		NewID: randid.ID,
	}
}

// failOrphaned fails the running retrieves of the tenant's receivers that
// no longer answer one (qr.Service.FailOrphaned), as its reception starts:
// at the server's start, and at each restart of its pipeline, when no
// listener of such a receiver runs.
func (w qrWiring) failOrphaned(ctx context.Context, name string, st tenant.Pipeline) {
	cfg := w.config(name)
	cfg.Store = func() (tenant.Pipeline, error) { return st, nil }
	cfg.Logger = w.d.Log
	s, err := qr.New(*cfg)
	if err != nil {
		return
	}
	s.FailOrphaned(ctx)
}

// outbounds returns the senders' supervisor once it is made, through which
// a C-MOVE connects as the sender it names; nil before.
func (w qrWiring) outbounds() dimse.Outbounds {
	if s := w.senders.Load(); s != nil {
		return s
	}
	return nil
}
