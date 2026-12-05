// SPDX-License-Identifier: Apache-2.0

package tenant

import "context"

// ChangeMarks is what a tenant's store also does when its database keeps a
// change mark: a number every committed write transaction that changes a
// row raises, whatever it changes, audited or not (a DIMSE reception, a
// job's step, a setting); one that changes none may leave it.
// A copy of the database taken before a change holds a lower mark than the
// database after it, so a restore refuses a copy older than the one a
// removal left even when the changes made since wrote no audit entry.
type ChangeMarks interface {
	// ChangeMark returns the database's change mark: 0 before its first
	// write, then never lower than before.
	ChangeMark(ctx context.Context) (int64, error)
}
