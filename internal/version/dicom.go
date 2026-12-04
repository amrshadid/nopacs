// SPDX-License-Identifier: Apache-2.0

package version

import "strings"

// ImplementationClassUID names this software to a DICOM peer in every
// association it negotiates (PS3.7 D.3.3.2), in place of the DICOM
// library's own, so a peer's logs and its conformance work tell this
// archive apart from other programs built on the same library. It is a UID
// derived from a UUID under the root 2.25 (PS3.5 B.2): the UUID
// b7e44bfc-77ae-4cf5-96b3-5de514e5992f, made once at random, written as
// its 128-bit value in decimal. It never changes; the version name says
// which release is speaking.
const ImplementationClassUID = "2.25.244434108095642205602113645982811265327"

// MaxPDULength is the Maximum Length of a P-DATA-TF PDU this archive offers
// in every association it negotiates, as a sender, a retriever or a
// listener (PS3.8 D.1, the Maximum Length Sub-Item; PS3.7 D.3.3.1): 128
// KiB, so a large instance crosses in few PDUs over a link with latency,
// where the library's default of 16 KiB cuts it into many, while the two
// PDUs the library holds per association stay small. The peer's own limit
// still bounds what is sent to it (PS3.8 9.3.1).
const MaxPDULength = 128 << 10

// implementationPrefix starts every implementation version name.
const implementationPrefix = "NOPACS-"

// maxImplementationVersionName is the longest implementation version name
// an association may carry (PS3.7 D.3.3.2: 1 to 16 characters).
const maxImplementationVersionName = 16

// ImplementationVersionName returns the implementation version name sent
// with ImplementationClassUID (PS3.7 D.3.3.2): "NOPACS-" and this build's
// release as major.minor.patch, or "NOPACS-DEV" for a build that records
// none. A pseudo-version keeps only its release part, and the name is cut
// at 16 characters, the most the item may hold.
func ImplementationVersionName() string {
	return implementationVersionName(Get().Version)
}

// implementationVersionName builds the name from a version string.
func implementationVersionName(v string) string {
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	if v == "" || v == unknown || strings.ContainsFunc(v, func(r rune) bool { return (r < '0' || r > '9') && r != '.' }) {
		v = "DEV"
	}
	name := implementationPrefix + v
	if len(name) > maxImplementationVersionName {
		name = name[:maxImplementationVersionName]
	}
	return name
}
