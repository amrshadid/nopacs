// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"errors"
	"time"
)

// TransferWait is how long a transfer between tenants may wait on refusals
// that pass by themselves (the target's receiver busy or over its quota, a
// tenant not ready) before its job ends failed (ParseTransferWait).
const TransferWait = "transfer.wait"

// MinTransferWait and MaxTransferWait bound transfer.wait: at least an hour,
// so a target restarted or briefly full does not fail a transfer; at most
// thirty days, so a patient is never held by a transfer for ever.
const (
	MinTransferWait = time.Hour
	MaxTransferWait = 30 * 24 * time.Hour
)

// ParseTransferWait reads transfer.wait: a duration from 1h to 30d.
func ParseTransferWait(v string) (time.Duration, error) {
	return boundedDuration(v, MinTransferWait, MaxTransferWait, "is a period from 1h to 30d, such as 24h")
}

// RetrieveMaxStudyBytes is the most bytes one WADO-RS retrieve of a study
// from a tenant's node reads (ParseRetrieveMaxStudyBytes): past it the
// answer is not read further, what came before is kept and counted, and the
// study is reported larger than the bound. Set by the installation's admin
// only, since it bounds what one node may write into the archive at once.
const RetrieveMaxStudyBytes = "retrieve.max-study-bytes"

// MinRetrieveMaxStudyBytes and MaxRetrieveMaxStudyBytes bound
// retrieve.max-study-bytes: at least 1 MiB, a small study; at most 1 TiB.
const (
	MinRetrieveMaxStudyBytes = 1 << 20
	MaxRetrieveMaxStudyBytes = 1 << 40
)

// ParseRetrieveMaxStudyBytes reads retrieve.max-study-bytes: a size
// (ParseSize) from 1MiB to 1TiB.
func ParseRetrieveMaxStudyBytes(v string) (int64, error) {
	n, err := ParseSize(v)
	if err != nil || n < MinRetrieveMaxStudyBytes || n > MaxRetrieveMaxStudyBytes {
		return 0, errors.New("is a size from 1MiB to 1TiB, such as 16GiB")
	}
	return n, nil
}

// transferDefinitions returns the settings of moving studies between
// archives: transfers between tenants, and retrieves from a tenant's nodes.
func transferDefinitions() []Definition {
	return []Definition{{
		// 16 GiB: a large CT or a whole-slide study fits; a node that sends
		// more for one study is stopped before it fills a storage.
		Name:     RetrieveMaxStudyBytes,
		Default:  "16GiB",
		Validate: func(v string) error { _, err := ParseRetrieveMaxStudyBytes(v); return err },
	}, {
		// A day: a target restarted over a night or a weekend's quota wait
		// is waited out; one that is still refusing after a day needs a
		// person, and the patient is free again.
		Name:           TransferWait,
		Default:        "24h",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseTransferWait(v); return err },
	}}
}
