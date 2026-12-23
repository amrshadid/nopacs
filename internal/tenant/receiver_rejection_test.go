// SPDX-License-Identifier: Apache-2.0

package tenant

import "testing"

// TestRejectionCallerByCertificate guards the matching of a rejection caller
// named by certificate (IHE RAD-66, over mutual TLS): "+sha256:<hex>" admits
// any title with that verified certificate, "TITLE+sha256:<hex>" only that
// title with it; a caller with another certificate, with none (plain TCP,
// whatever its title and address), or at a stow receiver is ignored as a
// caller the policy does not list, and an address entry still matches by
// address alone.
func TestRejectionCallerByCertificate(t *testing.T) {
	const a = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const b = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	p := &RejectionPolicy{Callers: []string{"+sha256:" + a, "CT1+sha256:" + b, "CT2@10.0.0.0/24"}, Titles: []RejectionTitle{TitleQuality}}
	for _, tc := range []struct {
		what string
		t    ReceiverType
		c    Caller
		want string
	}{
		{"any title with the listed certificate", ReceiverDIMSE, Caller{CallingAETitle: "ANY", Address: "198.51.100.1:1", CertificateSHA256: a}, ""},
		{"the listed title with its certificate", ReceiverDIMSE, Caller{CallingAETitle: "CT1", Address: "198.51.100.1:1", CertificateSHA256: b}, ""},
		{"another title with a certificate listed for one title", ReceiverDIMSE, Caller{CallingAETitle: "CT9", Address: "198.51.100.1:1", CertificateSHA256: b}, IgnoredCaller},
		{"the listed title with no certificate", ReceiverDIMSE, Caller{CallingAETitle: "CT1", Address: "198.51.100.1:1"}, IgnoredCaller},
		{"a certificate no entry lists", ReceiverDIMSE, Caller{CallingAETitle: "CT1", Address: "198.51.100.1:1", CertificateSHA256: a[:63] + "0"}, IgnoredCaller},
		{"an address entry, matched by address", ReceiverDIMSE, Caller{CallingAETitle: "CT2", Address: "10.0.0.5:104"}, ""},
		{"a stow caller carrying a listed digest", ReceiverSTOW, Caller{KeyID: "K1", CertificateSHA256: a}, IgnoredCaller},
	} {
		if got := p.Allows(tc.t, tc.c, TitleQuality); got != tc.want {
			t.Errorf("%s: Allows answers %q, want %q", tc.what, got, tc.want)
		}
	}
}
