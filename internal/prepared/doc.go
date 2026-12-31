// SPDX-License-Identifier: Apache-2.0

// Package prepared holds what a tenant's prepared patients and studies
// (tenant.Prepared) need of its UID key, which no store sees: the digests a
// study is found by, the Study Instance UID minted for one prepared without
// a UID, and the sweep that ends the records nothing arrived for.
package prepared
