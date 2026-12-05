// SPDX-License-Identifier: Apache-2.0

package auditseal

import (
	"context"
	"sync"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// HandOff readies the log of the tenant t, whose open store is st, for an
// export: it waits for a pass that is running to end, seals the whole log
// now under the installation's key (SealWhole), so every entry the export
// carries is in a signed checkpoint, and moves the master's anchor of the
// log to its last checkpoint, so the export's check holds the log to what
// the master saw of it at that moment. Until the function it returns is
// called, every pass leaves that log alone, so no checkpoint is made
// between the export's check and its snapshot. An entry that cannot be
// encoded, or a seal that fails, is the error, with nothing held: the
// export is refused rather than carrying entries no checkpoint covers. An
// anchor the master refuses to move (the log went back past it) is logged
// and counted as a pass does, and left for the export's check to report.
func (s *Sealer) HandOff(ctx context.Context, t TenantLog, st master.AuditSeals) (resume func(), err error) {
	select {
	case s.passing <- struct{}{}:
	case <-ctx.Done():
		return nil, fault.Wrap(fault.Unavailable, ctx.Err(), "auditseal: a sealing pass is running and did not end before the export did")
	}
	defer func() { <-s.passing }()
	s.mu.Lock()
	if s.excluded == nil {
		s.excluded = map[string]int{}
	}
	s.excluded[t.ID]++
	s.mu.Unlock()
	release := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.excluded[t.ID]--; s.excluded[t.ID] <= 0 {
			delete(s.excluded, t.ID)
		}
	}
	last, ok, err := SealWhole(ctx, st, s.cfg.Installation, t.ID, s.cfg.Signer, s.cfg.Now)
	if err != nil {
		release()
		return nil, fault.Wrap(fault.KindOf(err), err, "the tenant's audit log cannot be sealed before it is handed over: "+fault.Message(err))
	}
	if ok {
		held, heldOK := s.heldAnchors(ctx, s.cfg.Master, "")
		if !heldOK {
			release()
			return nil, fault.New(fault.Unavailable, "the anchors the installation's log keeps could not be read before the hand-off")
		}
		s.anchor(ctx, s.cfg.Master, held, st, t.Name, last)
	}
	var once sync.Once
	return func() { once.Do(release) }, nil
}

// handedOff reports whether the log named id is held by a HandOff.
func (s *Sealer) handedOff(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.excluded[id] > 0
}
