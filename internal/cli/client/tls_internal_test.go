// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"crypto/tls"
	"errors"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestAnyFailedVerificationIsUntrusted guards that a certificate the system's
// verifier refuses with an error of its own, as macOS does, is told as an
// untrusted certificate: it was once told as a server out of reach, whose
// exit status tells a script to try again.
func TestAnyFailedVerificationIsUntrusted(t *testing.T) {
	c := &Client{target: "https://archive.test", trust: "this system"}
	err := c.classify(context.Background(), &tls.CertificateVerificationError{Err: errors.New("x509: \"localhost\" certificate is not trusted")})
	if fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "its certificate is not trusted by this system") {
		t.Errorf("classify = %v (%v), want a precondition that names the certificate", err, fault.KindOf(err))
	}
}
