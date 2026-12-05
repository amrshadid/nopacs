// SPDX-License-Identifier: Apache-2.0

package sqlkit

// A feed begins a new history outside a rebuild too: the installation's
// feed, which the master keeps, when a restore brings back an earlier master
// and suspends its keys. Its events after the backup's were never written
// in the master restored, so a reader's cursor past them would otherwise
// name events written later under the same ids.

// NewHistoryID returns a new id of a feed's history: 32 lowercase
// hexadecimal digits of a random value (tenant.ValidateEventHistory).
func NewHistoryID() (string, error) { return newHistoryID() }

// CloseHistorySQL moves a feed's mark of what was pruned to just before its
// newest event, the new history's first, written just before it in the same
// transaction (closeHistorySQL).
const CloseHistorySQL = closeHistorySQL
