// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestRejectionShowsTheCallersCertificate guards the line of a shown
// rejection that carries the digest of the certificate its caller proved
// itself with, written as a rejection policy matches it (sha256:DIGEST), and
// the absence of the line for a caller with none.
func TestRejectionShowsTheCallersCertificate(t *testing.T) {
	a := &app{}
	digest := strings.Repeat("ab", 32)
	with := a.rejectionDetailsOf(&v1.Rejection{Id: "r1", CallerAeTitle: "CT1", CallerCertificateSha256: digest})
	at := -1
	for i, p := range with {
		if p.Label == "Certificate" {
			at = i
			if p.Value != "sha256:"+digest {
				t.Errorf("the certificate line is %q, want sha256:%s", p.Value, digest)
			}
		}
	}
	if at < 0 {
		t.Fatalf("no certificate line in %v", with)
	}
	if with[at-1].Label != "Caller" {
		t.Errorf("the certificate line follows %q, want the caller", with[at-1].Label)
	}
	for _, p := range a.rejectionDetailsOf(&v1.Rejection{Id: "r2", CallerAeTitle: "CT1"}) {
		if p.Label == "Certificate" {
			t.Errorf("a caller with no certificate has the line %q", p.Value)
		}
	}
}
