// SPDX-License-Identifier: Apache-2.0

package access

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// DefaultReadsInterval is how often the installation's audit.reads is read
// again when Config.ReadsInterval is zero: a change applies within it, and
// the master is asked once per interval, never on a request's path.
const DefaultReadsInterval = 5 * time.Second

// readsTimeout bounds one read of audit.reads.
const readsTimeout = 10 * time.Second

// readsWatch follows audit.reads (settings.AuditReads): whether the entries
// of allowed requests wait for room in their queue (durable) or are dropped
// and counted when it is full. The worker stores what it read in durable;
// enqueueRecord loads it on every entry, which costs one atomic load.
type readsWatch struct {
	read     func(ctx context.Context) (bool, error)
	interval time.Duration
	done     chan struct{}
	durable  atomic.Bool
	// rounds counts the reads finished, read by a test that waits for
	// rounds rather than for time.
	rounds atomic.Int64
}

// readsWorker reads audit.reads once at start and then every interval,
// until Close.
func (a *Access) readsWorker() {
	defer close(a.reads.done)
	t := time.NewTicker(a.reads.interval)
	defer t.Stop()
	for {
		a.readsRound()
		select {
		case <-t.C:
		case <-a.stop:
			return
		}
	}
}

// readsRound reads audit.reads once. A failure keeps the value read last
// and is logged: a master that does not answer leaves the server as it
// was, and the next round tries again.
func (a *Access) readsRound() {
	defer a.reads.rounds.Add(1)
	if a.upkeepCtx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(a.upkeepCtx, readsTimeout)
	defer cancel()
	durable, err := a.reads.read(ctx)
	if err != nil {
		if !a.upkeepStopped() {
			a.log.Warn("access: audit.reads was not read; the value read last holds", "kind", fault.KindOf(err).String(), "error", err)
		}
		return
	}
	a.reads.durable.Store(durable)
}
