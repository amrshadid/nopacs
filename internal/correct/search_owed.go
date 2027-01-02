// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// owedReadTimeout is the longest one series' values are waited for, over
// every request their read takes. A bucket's driver gives a request that is
// not answered up much sooner, by itself, and answers unavailable; this
// bounds a storage whose every request is answered, each too slowly, and a
// driver that waits for as long as it is let. Either way the storage is not
// asked again in the pass (owedPass.down).
const owedReadTimeout = 5 * time.Minute

// owedTurn is how much later than its storage's other series the one whose
// read found the storage not answering is read again: the next pass so asks
// the storage for another file first, and one file that never answers, on a
// storage that gives every other, does not hold the others back for good.
const owedTurn = time.Second

// OwedStorages are a tenant's storages as a pass over the series whose
// search values are owed reads them, opened by name on first use
// (checkedread.Stores).
type OwedStorages interface {
	Get(ctx context.Context, name string) (blob.Store, error)
	Close()
}

// SearchOwed reads again the search values series lost because a storage did
// not answer when a delete, or its undo, needed them (tenant.SearchOwing).
// It reads the same file the same way the delete does (rowOfInstance), and
// the database writes what was read only while that file is the one the
// series' values come from.
type SearchOwed struct {
	// Store keeps the series that owe values.
	Store tenant.SearchOwing
	// Storages returns the tenant's storages for one pass, which closes
	// them.
	Storages func() OwedStorages
	// HeaderLimit returns receiver.header-limit, the most bytes read of a
	// file as its header; nil reads within header.MaxHeader.
	HeaderLimit func(ctx context.Context) (int64, error)
	// Now is the clock.
	Now func() time.Time
	// Log takes a line for each series filled, and one for a pass's failures.
	Log *slog.Logger

	seams searchOwedSeams
}

// searchOwedSeams are what a test changes in a SearchOwed.
type searchOwedSeams struct {
	// timeout, when set, replaces owedReadTimeout.
	timeout time.Duration
}

// Pass reads the values of every series due, one after another, and reports
// whether any was due. A read that fails puts that series off
// (tenant.SearchOwedWait) and the pass goes on; it ends early only when ctx
// does, which counts no attempt, or when the database does not take the
// record of one.
func (o SearchOwed) Pass(ctx context.Context) (bool, error) {
	now := o.Now().UTC().Truncate(time.Microsecond)
	var after tenant.SearchOwed
	due, err := o.Store.SearchOwedDue(ctx, after, now, tenant.MaxSearchOwedPage)
	if err != nil || len(due) == 0 {
		return false, err
	}
	var bound int64
	if o.HeaderLimit != nil {
		if bound, err = o.HeaderLimit(ctx); err != nil {
			return true, err
		}
	}
	stores := o.Storages()
	defer stores.Close()
	p := owedPass{SearchOwed: o, stores: stores, bound: bound, down: map[string]storageDown{}}
	for len(due) > 0 && err == nil {
		for _, s := range due {
			if err = p.fill(ctx, s); err != nil {
				break
			}
			after = s
		}
		if err == nil {
			due, err = o.Store.SearchOwedDue(ctx, after, now, tenant.MaxSearchOwedPage)
		}
	}
	if p.failed > 0 {
		o.Log.Warn("search: the values of some series still cannot be read; each is read again later", "count", p.failed,
			"error", fault.Message(p.first))
	}
	return true, err
}

// owedPass is one pass of a SearchOwed.
type owedPass struct {
	SearchOwed
	stores OwedStorages
	bound  int64
	// down are the storages that did not open, or did not answer a read, in
	// this pass: their other series are put off without asking again.
	down map[string]storageDown
	// failed counts the reads that failed, first why the first did.
	failed int
	first  error
}

// storageDown is why a storage is not asked again in a pass, and when that
// was found.
type storageDown struct {
	err error
	at  time.Time
}

// unanswered reports whether err, of a read, says the storage does not answer
// now, so that a read of another file is likely to end the same. An object
// held in a cold tier, one missing, and a metadata file that is not in its
// form (which lineOf answers as unavailable, for it may be written again) are
// one series' trouble, of a storage that answers.
func unanswered(err error) bool {
	return fault.KindOf(err) == fault.Unavailable && !errors.Is(err, blob.ErrNotOnline) && !errors.Is(err, sidecar.ErrFormat)
}

// fill reads the values of s and hands them to the database, or puts s off.
func (p *owedPass) fill(ctx context.Context, s tenant.SearchOwed) error {
	f := tenant.SearchOwedFill{Owed: s}
	known, skip := p.down[s.Storage]
	asked, err := !skip, known.err
	if s.Lowest == "" {
		err = nil // nothing to read
	} else if asked {
		f, err = p.read(ctx, s)
	}
	filled := false
	if err == nil {
		filled, err = p.Store.FillSearchOwed(ctx, f)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if p.failed++; p.first == nil {
			p.first = err
		}
		at := p.now()
		if d, ok := p.down[s.Storage]; ok {
			if at = d.at; asked {
				at = at.Add(owedTurn)
			}
		}
		return p.Store.PostponeSearchOwed(ctx, s, at)
	}
	switch {
	case !filled || s.Lowest == "":
		// Changed since it was listed: it stays due, and the next pass
		// reads the file it then holds.
	case f.NoHeader:
		p.Log.Warn("search: the file a series' values are read from holds no header that can be read; those missing stay so until the series is rebuilt",
			"patient", s.Path.Patient, "study", s.Path.Study, "series", s.Path.Series)
	default:
		p.Log.Info("search: the values of a series were read again, and it is found by them",
			"patient", s.Path.Patient, "study", s.Path.Study, "series", s.Path.Series)
	}
	return nil
}

// now is the clock, to the microsecond a database keeps.
func (p *owedPass) now() time.Time { return p.Now().UTC().Truncate(time.Microsecond) }

// read reads the row of s from the lowest instance it holds, and marks its
// storage down when that does not answer.
func (p *owedPass) read(ctx context.Context, s tenant.SearchOwed) (tenant.SearchOwedFill, error) {
	f := tenant.SearchOwedFill{Owed: s}
	timeout := owedReadTimeout
	if p.seams.timeout > 0 {
		timeout = p.seams.timeout
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	st, err := p.stores.Get(rctx, s.Storage)
	if err != nil {
		p.down[s.Storage] = storageDown{err: err, at: p.now()}
		return f, err
	}
	row, noHeader, err := rowOfInstance(rctx, st, s.Path, s.Lowest, s.Key, p.bound)
	if noHeader && rctx.Err() == nil {
		f.NoHeader = true
		return f, nil
	}
	if err != nil {
		if unanswered(err) || errors.Is(rctx.Err(), context.DeadlineExceeded) {
			p.down[s.Storage] = storageDown{err: err, at: p.now()}
		}
		return f, err
	}
	f.Row = row
	return f, nil
}
