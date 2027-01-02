// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"log/slog"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/correct"
	"github.com/amrshadid/nopacs/internal/fault"
)

// tenantSearchOwed reads again the search values one tenant's series lost
// because a storage did not answer (correct.SearchOwed). It runs beside the
// search backfills and not inside their loop, so a backfill of a large
// archive, which takes hours, does not hold back the few series a delete
// left unfound.
type tenantSearchOwed struct {
	w    *tenantWork
	name string
	// st is the tenant's database as the background work writes it, each
	// write fenced.
	st   tenantDB
	log  *slog.Logger
	wake *bell
}

// run reads the series due every searchFillInterval while there are some,
// less often while there are none (idleLoop), until ctx ends.
func (t *tenantSearchOwed) run(ctx context.Context) {
	idleLoop{first: searchFillInterval, max: maxJobPoll, wake: t.wake}.run(ctx, t.reader().Pass, func(err error) {
		t.log.Warn("search: a pass over the series whose values are missing could not finish; it goes on at the next",
			"kind", fault.KindOf(err).String(), "reason", fault.Message(err))
	})
}

// reader returns the reader of the tenant's series.
func (t *tenantSearchOwed) reader() correct.SearchOwed {
	w := t.w
	// Storages are opened for reading only: as the search backfill's, they
	// clean up no unfinished upload.
	opener := w.opener
	opener.StaleUploadAge = -1
	tenantID := func(ctx context.Context, name string) (string, error) { return w.tenantID(ctx, name) }
	return correct.SearchOwed{
		Store:       t.st,
		Storages:    func() correct.OwedStorages { return checkedread.NewStores(opener, tenantID, t.st, t.name) },
		HeaderLimit: w.values.HeaderLimit,
		Now:         w.now, Log: t.log,
	}
}
