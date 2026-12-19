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

// packageSweepEvery is how often every tenant's ended download packages are
// removed.
const packageSweepEvery = time.Hour

// packageKeepAfterEnd is how long a package that expired or was revoked
// stays in the tenant's database: its link answers 410 with the reason for
// that long, instead of 404, so a platform that comes back late learns it
// was too late and not that the link was wrong.
const packageKeepAfterEnd = 24 * time.Hour

// studyLinkKeepAfterEnd is how long a study link that expired or was revoked
// stays in the tenant's database: for that long its refused requests are
// recorded with which link it was and how it ended, instead of as a token
// that names nothing, and its maker still finds it in a list.
const studyLinkKeepAfterEnd = 24 * time.Hour

// maxPackageSweepRounds bounds the batches one tenant's sweep removes in one
// round, so a tenant with a great many ended packages never holds the sweep.
const maxPackageSweepRounds = 100

// packageSweeper removes, for every tenant, the download packages that
// ended more than packageKeepAfterEnd ago (tenant.Packages.
// DeletePackagesEndedBefore), and the study links that ended more than
// studyLinkKeepAfterEnd ago: a round at its start and every hour after. A
// tenant whose database does not answer is logged and left for the next
// round.
type packageSweeper struct {
	tenants  registryTenants
	registry *registry.Registry
	log      *slog.Logger
	now      func() time.Time
	stop     context.CancelFunc
	done     sync.WaitGroup
}

// Start runs the first round and starts the timer of the others.
func (s *packageSweeper) Start(ctx context.Context) error {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.stop = cancel
	s.done.Add(1)
	go func() {
		defer s.done.Done()
		tick := time.NewTicker(packageSweepEvery)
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
func (s *packageSweeper) Stop(context.Context) error {
	if s.stop != nil {
		s.stop()
	}
	s.done.Wait()
	return nil
}

// round sweeps each tenant once.
func (s *packageSweeper) round(ctx context.Context) {
	names, err := s.tenants.Names(ctx)
	if err != nil {
		s.log.Warn("package sweep: the tenants could not be listed", "kind", fault.KindOf(err).String())
		return
	}
	now := time.Now
	if s.now != nil {
		now = s.now
	}
	for _, name := range names {
		if ctx.Err() != nil {
			return
		}
		st, err := s.registry.Store(name)
		if err != nil {
			continue
		}
		p, ok := st.(tenant.Packages)
		if !ok {
			continue
		}
		total, err := sweepPackages(ctx, p, now())
		if err != nil {
			s.log.Warn("package sweep: a tenant could not be swept", "tenant", name, "kind", fault.KindOf(err).String())
		}
		if total > 0 {
			s.log.Info("package sweep: ended packages were removed", "tenant", name, "removed", strconv.Itoa(total))
		}
		links, ok := st.(tenant.StudyLinks)
		if !ok {
			continue
		}
		if total, err = sweepStudyLinks(ctx, links, now()); err != nil {
			s.log.Warn("study link sweep: a tenant could not be swept", "tenant", name, "kind", fault.KindOf(err).String())
		}
		if total > 0 {
			s.log.Info("study link sweep: ended links were removed", "tenant", name, "removed", strconv.Itoa(total))
		}
	}
}

// sweepStudyLinks removes the study links of p that ended more than
// studyLinkKeepAfterEnd before now, as sweepPackages removes packages, and
// returns how many it removed.
func sweepStudyLinks(ctx context.Context, p tenant.StudyLinks, now time.Time) (int, error) {
	total := 0
	for range maxPackageSweepRounds {
		n, err := p.DeleteStudyLinksEndedBefore(ctx, now.Add(-studyLinkKeepAfterEnd), tenant.MaxStudyLinkSweep)
		if err != nil {
			return total, err
		}
		total += n
		if n < tenant.MaxStudyLinkSweep {
			break
		}
	}
	return total, nil
}

// sweepPackages removes the packages of p that ended more than
// packageKeepAfterEnd before now, in batches of the port's bound, at most
// maxPackageSweepRounds of them, and returns how many it removed.
func sweepPackages(ctx context.Context, p tenant.Packages, now time.Time) (int, error) {
	total := 0
	for range maxPackageSweepRounds {
		n, err := p.DeletePackagesEndedBefore(ctx, now.Add(-packageKeepAfterEnd), tenant.MaxPackageSweep)
		if err != nil {
			return total, err
		}
		total += n
		if n < tenant.MaxPackageSweep {
			break
		}
	}
	return total, nil
}
