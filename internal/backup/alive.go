// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"context"
	"io"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
)

// Whether a running server still writes a storage. The owner record says
// which installation may write a tenant's objects there, at which
// generation; it cannot say whether that installation's server still runs.
// A backup restored onto another host carries the same installation id and
// key file, so on a machine that still reaches the live storages the
// restore finds records that agree with its backup byte for byte, takes
// them one generation further, and the live server fences its own tenant.
// So each running server rewrites a liveness record (record.OwnerAlive) on
// each storage of each tenant it serves, once a minute (AliveRenewer), and
// a restore that finds one of its installation and tenant, whatever the
// time it carries, reads it again a while later: a record that changed
// meanwhile is a running server's (an activity check, as a ZFS pool's
// import makes of its multihost writes, which needs no clocks that agree:
// only the bytes are compared, never a time), and the restore refuses to
// take the storage unless told to take it over. It is advice to a taker
// only: the owner record's generation stays the one fence.

// aliveWatch is how long a restore watches a liveness record for a change:
// three renewal periods. A running server renews every AliveInterval on its
// own timer, so one renewal falls inside any span of one period; the other
// two are the margin for a round that a slow storage, a busy host or a
// paused process made late, and for the restore's own two reads, each of
// which may take seconds on a slow storage. Less than two periods would
// let one late round look like a stopped server.
const aliveWatch = 3 * AliveInterval

// maxAliveBytes is the most bytes of a liveness record a restore reads: a
// record is a few hundred.
const maxAliveBytes = 4096

// aliveSeen is a storage's liveness record as a restore read it.
type aliveSeen struct {
	// raw is the object's bytes; a record that changed is one whose bytes
	// did.
	raw []byte
	// record is what it says, when it decoded, names this installation and
	// the tenant, and verified under the key file; ok says so.
	record record.OwnerAlive
	ok     bool
}

// readAlive reads the liveness record of the storage bs for the tenant
// whose id is tenantID, of the installation whose id is installation. None,
// or one that does not decode, verify, or name them, is not ok: no running
// copy of this installation wrote it.
func readAlive(ctx context.Context, bs blob.Store, installation, tenantID string, keys record.OwnerKeyring) (aliveSeen, error) {
	rc, err := bs.Read(ctx, layout.OwnerAliveKey, 0, -1)
	if fault.KindOf(err) == fault.NotFound {
		return aliveSeen{}, nil
	}
	if err != nil {
		return aliveSeen{}, err
	}
	defer func() { _ = rc.Close() }()
	// Bounded: a hostile object there is read no further than a record's
	// size, and one past it decodes as no record.
	raw, err := io.ReadAll(io.LimitReader(rc, maxAliveBytes+1))
	if err != nil {
		return aliveSeen{}, err
	}
	seen := aliveSeen{raw: raw}
	if len(raw) > maxAliveBytes {
		return seen, nil
	}
	a, err := record.DecodeOwnerAlive(bytes.NewReader(seen.raw))
	if err != nil || a.Installation != installation || a.Tenant != tenantID || record.VerifyOwnerAlive(a, keys) != nil {
		return seen, nil
	}
	seen.record, seen.ok = a, true
	return seen, nil
}
