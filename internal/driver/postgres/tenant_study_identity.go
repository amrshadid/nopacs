// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

var _ tenant.StudyIdentities = (*Tenant)(nil)

// StudyIdentity implements tenant.StudyIdentities.
func (t *Tenant) StudyIdentity(ctx context.Context, studyUID string, kind tenant.StudyIdentityKind) ([]byte, bool, error) {
	return t.sending().StudyIdentity(ctx, studyUID, kind)
}

// KeepStudyIdentity implements tenant.StudyIdentities.
func (t *Tenant) KeepStudyIdentity(ctx context.Context, studyUID string, kind tenant.StudyIdentityKind, sealed []byte, at time.Time) ([]byte, error) {
	return t.sending().KeepStudyIdentity(ctx, studyUID, kind, sealed, at)
}
