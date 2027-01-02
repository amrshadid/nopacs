// SPDX-License-Identifier: Apache-2.0

package dirimport

import (
	"context"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// settlingStore is a tenant database holding a send job and an import job in
// progress, which notes the import jobs read.
type settlingStore struct {
	tenant.Pipeline
	read []string
}

// ListJobs answers the jobs of the kinds the filter names, every one when it
// names none.
func (s *settlingStore) ListJobs(_ context.Context, filter tenant.JobFilter, _ master.Page) ([]tenant.Job, string, error) {
	var out []tenant.Job
	for _, j := range []tenant.Job{{ID: "send-1", Kind: tenant.JobSend}, {ID: "import-1", Kind: tenant.JobImport}} {
		if len(filter.Kinds) == 0 || slices.Contains(filter.Kinds, j.Kind) {
			out = append(out, j)
		}
	}
	return out, "", nil
}

// ImportJob notes the job read; it is not settling.
func (s *settlingStore) ImportJob(_ context.Context, id string) (tenant.Job, error) {
	s.read = append(s.read, id)
	return tenant.Job{ID: id, Kind: tenant.JobImport}, nil
}

// TestSettlingLooksAtTheImportJobs guards the pass that ends an import job
// held past its settling time: it reads the import jobs in progress, and no
// job of another kind.
func TestSettlingLooksAtTheImportJobs(t *testing.T) {
	run := &tenantRun{sup: &Supervisor{cfg: Config{Now: time.Now, Interval: time.Second}, hard: context.Background()},
		name: "lab", log: slog.New(slog.DiscardHandler)}
	st := &settlingStore{}
	run.settle(st)
	if !slices.Equal(st.read, []string{"import-1"}) {
		t.Fatalf("the settling pass read the jobs %v, want the import job alone", st.read)
	}
}
