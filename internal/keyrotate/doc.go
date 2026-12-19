// SPDX-License-Identifier: Apache-2.0

// Package keyrotate gives an installation's key file a new key version and
// seals every value the installation key seals again under it, with the
// server stopped.
//
// # What is sealed
//
// The values are those of the master database and of each tenant's, read and
// replaced through master.SealedStore; their contexts are those the package
// that sealed them uses (registry, place), and the installation's key check
// (package server). What a key derived from the key file made (an audit
// checkpoint, a correction, hold or owner record, a backup) names its
// version and is never made again: the key file keeps every old line, so it
// verifies and opens for good.
//
// # The order
//
// Every value is opened first; one that does not open stops the rotation
// before anything is changed. Then the key file is replaced whole
// (secret.AddKeyVersion), then the master's values are sealed again in one
// transaction, then each tenant's in one of its own. A process that ends at
// any point leaves an installation that starts, since a value names the
// version that opens it and the file holds both. Rotating again finishes what
// is left under an older version and adds none; stopped when nothing was
// left, it adds one more, which costs a line of the file.
package keyrotate
