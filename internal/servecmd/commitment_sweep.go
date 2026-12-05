// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// commitmentSweepEvery is how often every tenant's storage commitment
// requests are swept: often enough that a request no listener serves
// keeps its sealed copy at most an hour past the reason it ended, while a
// sweep reads only the rows not ended.
const commitmentSweepEvery = time.Hour

// commitmentSweeper ends, for every tenant, the storage commitment
// requests no receiver serves (tenant.Commitments.SweepCommitments): a
// round at its start and every hour after, beside the listeners, which
// serve only the requests of a receiver that runs. A tenant whose database
// does not answer is logged and left for the next round.
type commitmentSweeper struct {
	tenants  registryTenants
	registry *registry.Registry
	log      *slog.Logger
	stop     context.CancelFunc
	done     sync.WaitGroup
}

// Start runs the first round and starts the timer of the others.
func (s *commitmentSweeper) Start(ctx context.Context) error {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.stop = cancel
	s.done.Add(1)
	go func() {
		defer s.done.Done()
		tick := time.NewTicker(commitmentSweepEvery)
		defer tick.Stop()
		for {
			s.round(ctx)
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return nil
}

// Stop ends the rounds and waits for the one running.
func (s *commitmentSweeper) Stop(context.Context) error {
	if s.stop != nil {
		s.stop()
	}
	s.done.Wait()
	return nil
}

// round sweeps each tenant once.
func (s *commitmentSweeper) round(ctx context.Context) {
	names, err := s.tenants.Names(ctx)
	if err != nil {
		s.log.Warn("commitment sweep: the tenants could not be listed", "kind", fault.KindOf(err).String())
		return
	}
	for _, name := range names {
		if ctx.Err() != nil {
			return
		}
		st, err := s.registry.Store(name)
		if err != nil {
			continue
		}
		c, ok := st.(tenant.Commitments)
		if !ok {
			continue
		}
		n, err := c.SweepCommitments(ctx, time.Now())
		switch {
		case err != nil:
			s.log.Warn("commitment sweep: a tenant could not be swept", "tenant", name, "kind", fault.KindOf(err).String())
		case n > 0:
			s.log.Info("commitment sweep: requests no receiver serves were ended", "tenant", name, "ended", strconv.FormatInt(n, 10))
		}
	}
}
