// SPDX-License-Identifier: Apache-2.0

package postgres

// failAttempts makes every pipeline change of t call fail after its
// function succeeded and before its commit, with the attempt's number, and
// end that attempt with the error fail returns (nil lets it commit). It is
// the only way a test sets tenantSeams.failAttempt.
func (t *Tenant) failAttempts(fail func(attempt int) error) { t.seams.failAttempt = fail }

// failWrites makes every write of b call fail after its function succeeded
// and before its commit, with the attempt's number, and end that attempt
// with the error fail returns (nil lets it commit). It is the only way a test
// sets baseSeams.failWrite.
func (b *base) failWrites(fail func(attempt int) error) { b.writeSeams.failWrite = fail }

// setDatasetStep makes t call f inside the transaction that makes a dataset
// snapshot, after each part of it (nil for none). It is the only way a test
// sets tenantSeams.datasetStep.
func (t *Tenant) setDatasetStep(f func(done string)) { t.seams.datasetStep = f }
