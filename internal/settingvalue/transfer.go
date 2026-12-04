// SPDX-License-Identifier: Apache-2.0

package settingvalue

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// TransferWait returns transfer.wait as it applies on the tenant.
func (t Tenant) TransferWait(ctx context.Context) (time.Duration, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.TransferWait)
	return typed(settings.TransferWait, v, err, settings.ParseTransferWait)
}

// RetrieveMaxStudyBytes returns the installation's retrieve.max-study-bytes:
// the most bytes one WADO-RS retrieve of a study reads.
func (r Reader) RetrieveMaxStudyBytes(ctx context.Context) (int64, error) {
	v, err := r.Installation(ctx, settings.RetrieveMaxStudyBytes)
	return typed(settings.RetrieveMaxStudyBytes, v, err, settings.ParseRetrieveMaxStudyBytes)
}
