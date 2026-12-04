// SPDX-License-Identifier: Apache-2.0

// Package commitment answers the Storage Commitment Push Model of PS3.4
// Annex J for one DIMSE receiver of a tenant, as SCP: a requestor names
// instances it sent (N-ACTION, action type 1) and is told by
// N-EVENT-REPORT which of them the archive has taken responsibility for,
// so it may delete its own copies. The receiver's listener (package
// receive/dimse) speaks the protocol through the DICOM library and hands
// each request here; this package decides what is committed, when, and
// where the answer goes, and records it.
//
// # What "committed" asserts
//
// An instance is committed once the tenant's catalog holds it whole: its
// row is in the catalog, which a reception writes only after the file was
// written to the receiver's storage and read back against its SHA-256
// (receive, archiveSeries), and no scrub or read has since marked it
// damaged. A block that sets protected also waits until every replica of
// the instance's storage holds its series in step. A duplicate of an
// instance already held counts as held. What is quarantined is not held,
// and is reported failed once the request's time (commitment.timeout)
// runs out: Failure Reason 0112H when the catalog holds no instance of the
// UID, 0110H when it holds it but cannot vouch for it (PS3.4 J.3.3).
//
// # Where the answer goes
//
// PS3.4 J.3.3 lets the N-EVENT-REPORT come on the request's own
// association or on a new one the archive opens. A block with a wait
// holds the N-ACTION up to that long and answers on the association when
// every instance is decided by then. Otherwise, or when the wait passes,
// the report goes on a new association to the tenant's sender whose
// called AE title is the requestor's Calling AE Title, among those the
// block lists, connected as that sender connects (its calling AE title,
// TLS, timeouts and the installation's sender.destinations), retried on a
// growing delay for a day, and only while the block still lists that
// sender and its called AE title is still the requestor's. A request the
// block could answer neither way is refused, and so is one past the
// receiver's bounds of requests and instances open, or from a caller past
// qr.caller-associations.
//
// # What is kept
//
// A request is a row of the tenant's database, so a restart loses
// nothing: it is decided and reported by the receiver's listener when it
// runs. The row holds the requestor's AE title and address and the
// instances under the UIDs the receiver archives them by (remapped at a
// receiver that de-identifies, through the receiver's own rule); the
// Transaction UID and the references as received, which at such a
// receiver are original identifiers, are kept sealed with the
// installation key under a context naming the tenant, the receiver and
// the request, only until the report is sent or given up, and are removed
// in the transaction that ends it; an open Transaction UID is known by its
// HMAC under the tenant's UID key, cleared then too. Removing the receiver
// or its block ends its open requests undelivered in that change, and a
// sweep ends any left without a receiver serving them. The report names the instances as the
// requestor named them, from that sealed copy. Logs, events and audit
// entries carry the requestor's AE title, address and counts, never a UID.
package commitment
