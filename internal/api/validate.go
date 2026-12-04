// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// errValidated ends the transaction of a change asked with validate_only
// (AIP-163) after the store has made every check of its own: it is
// returned by the change's Guard, which the store runs last, after the
// change and its audit entry are written and just before the commit
// (tenant.Guard), so the store undoes them all and the change is checked
// exactly as it would be made, by the same code, with nothing kept. A
// check written again here for a preview would drift from the store's.
var errValidated = fault.New(fault.Precondition, "api: the change was checked and not saved, as validate_only asked")

// validating returns the Guard of a change asked with validate_only: guard
// first, so a caller who may not make the change is refused as the change
// itself refuses it, then errValidated, which undoes the change.
func validating(guard tenant.Guard) tenant.Guard {
	return func(ctx context.Context) error {
		if guard != nil {
			if err := guard(ctx); err != nil {
				return err
			}
		}
		return errValidated
	}
}

// guardFor returns guard, or, with validateOnly, the Guard that checks the
// change and undoes it (validating).
func guardFor(guard tenant.Guard, validateOnly bool) tenant.Guard {
	if validateOnly {
		return validating(guard)
	}
	return guard
}

// checked returns nil for the error of a change asked with validate_only
// that the store checked whole and undid (errValidated), and err
// otherwise.
func checked(err error) error {
	if errors.Is(err, errValidated) {
		return nil
	}
	return err
}

// validatedFacts returns the facts of the entry of a change asked with
// validate_only: details, which may be nil, with validate_only and whether
// every step of its test passed.
func validatedFacts(details map[string]string, passed bool) access.Facts {
	d := make(map[string]string, len(details)+2)
	for k, v := range details {
		d[k] = v
	}
	d[detailValidateOnly] = "true"
	d[detailPassed] = strconv.FormatBool(passed)
	return access.Facts{Details: d}
}

// unlockOnce returns the release of mu, held for writing by its caller,
// that unlocks it the first time it is called and does nothing after: for a
// handler that must let it go before a long wait (a peer's answer to a
// test) and still defers the release on every other way out.
func unlockOnce(mu *sync.RWMutex) func() {
	held := true
	return func() {
		if held {
			held = false
			mu.Unlock()
		}
	}
}

// runlockOnce is unlockOnce for mu held for reading: a test's network wait
// holding even a read lock would make a writer of mu wait for it, and every
// reader after that writer too, so one slow endpoint would stall every
// tenant's adds.
func runlockOnce(mu *sync.RWMutex) func() {
	held := true
	return func() {
		if held {
			held = false
			mu.RUnlock()
		}
	}
}

// directoryProbeTimeout bounds the test of a directory storage that is not
// saved, which runs under the write lock of the installation's places so
// the directory made for it can be removed after it: a mount that hangs
// must not hold that lock for the call's whole deadline.
const directoryProbeTimeout = 10 * time.Second

// recordValidated writes the entry of a change asked with validate_only
// that was checked and tested: the change's own entry was undone with it,
// so this one says what was asked and how its test went, in the log record
// chooses for st.
func (c *core) recordValidated(d access.Decision, st tenant.Store, facts access.Facts) {
	c.record(d, st, master.OutcomeDone, "", facts)
}
