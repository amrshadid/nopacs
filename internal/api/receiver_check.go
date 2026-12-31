// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"strconv"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// maxCheckedTLSFile bounds a TLS file a receiver's check reads: 1 MiB is
// far past any real chain, and keeps a file that is not one from being read
// whole (the receiver's own reading has the same bound).
const maxCheckedTLSFile = 1 << 20

// The details of a receiver's checks before it is saved.
const (
	phrasePortChosen  = "the server chose a port it could bind now"
	phrasePortHeld    = "the port is not free on the receiver's address now"
	phrasePortKept    = "the change does not move the port"
	phrasePortShared  = "the port is shared with the receiver "
	phraseNoTLSDir    = "this server cannot read its TLS directory to check the files"
	phraseAsReceived  = "the receiver archives as received"
	phraseNotDIMSE    = "the receiver does not listen for DICOM"
	phraseProfileUsed = "the profile version loads and can de-identify a receiver's files"
)

// portProbe says whether the check of a receiver not saved binds the port of
// r for a moment, and, when it does not, why: probe is false with why when
// the caller of it knows a reason already, and a port that another receiver
// of the tenant is enabled on is not bound, since that receiver may hold it
// and r would share it.
func portProbe(ctx context.Context, p tenant.Pipeline, r tenant.Receiver, probe bool, why string) (bool, string, error) {
	if !probe || r.Type != tenant.ReceiverDIMSE {
		return false, why, nil
	}
	receivers, err := allReceivers(ctx, p)
	if err != nil {
		return false, "", err
	}
	for _, o := range receivers {
		if o.Type == tenant.ReceiverDIMSE && o.Enabled && o.Name != r.Name && o.DIMSE.Port == r.DIMSE.Port && o.DIMSE.BindAddress == r.DIMSE.BindAddress {
			return false, phrasePortShared + o.Name, nil
		}
	}
	return true, "", nil
}

// receiverChecks makes the checks of a receiver not saved that need no
// listening (receiver.proto, CreateReceiver's validate_only): r as an add or a
// change would leave it, tenantName its tenant's name; probePort says its
// port is bound for a moment (false when the server chose it, or a change
// does not move it, with why in skipped). Every check the add itself makes
// (the profile version among them) has passed before this is asked.
func (c *core) receiverChecks(tenantName string, r tenant.Receiver, probePort bool, skipped string) *v1.ReceiverChecks {
	out := &v1.ReceiverChecks{Passed: true}
	add := func(step v1.ReceiverCheckStep, outcome v1.ReceiverCheckOutcome, detail string) {
		out.Passed = out.Passed && outcome != v1.ReceiverCheckOutcome_RECEIVER_CHECK_OUTCOME_FAILED
		out.Results = append(out.Results, &v1.ReceiverCheck{Step: step, Outcome: outcome, Detail: detail})
	}
	passed, failed, skip := v1.ReceiverCheckOutcome_RECEIVER_CHECK_OUTCOME_PASSED, v1.ReceiverCheckOutcome_RECEIVER_CHECK_OUTCOME_FAILED,
		v1.ReceiverCheckOutcome_RECEIVER_CHECK_OUTCOME_SKIPPED
	port, tlsStep, profileStep := v1.ReceiverCheckStep_RECEIVER_CHECK_STEP_PORT, v1.ReceiverCheckStep_RECEIVER_CHECK_STEP_TLS,
		v1.ReceiverCheckStep_RECEIVER_CHECK_STEP_PROFILE
	switch {
	case r.Type != tenant.ReceiverDIMSE:
		add(port, skip, phraseNotDIMSE)
	case !probePort:
		add(port, skip, skipped)
	default:
		probe := place.Probe(place.SystemProbe)
		if c.seams.probe != nil {
			probe = c.seams.probe
		}
		if probe(r.DIMSE.BindAddress, r.DIMSE.Port) {
			add(port, passed, "port "+strconv.Itoa(r.DIMSE.Port)+" is free")
		} else {
			add(port, failed, phrasePortHeld)
		}
	}
	switch {
	case r.Type != tenant.ReceiverDIMSE:
		add(tlsStep, skip, phraseNotDIMSE)
	case r.DIMSE.TLS == nil:
		add(tlsStep, skip, "the receiver has no TLS")
	case c.tlsDir == nil:
		add(tlsStep, failed, phraseNoTLSDir)
	default:
		if phrase := checkTLSFiles(c.tlsDir(tenantName), *r.DIMSE.TLS, c.now()); phrase != "" {
			add(tlsStep, failed, phrase)
		} else {
			add(tlsStep, passed, "")
		}
	}
	if r.Deidentifies() {
		add(profileStep, passed, phraseProfileUsed)
	} else {
		add(profileStep, skip, phraseAsReceived)
	}
	return out
}

// checkTLSFiles reads a receiver's TLS files from the tenant's TLS
// directory dir, as the receiver reads them when it starts, each through an
// os.Root of dir so a name cannot leave it, and returns the phrase of
// ReceiverHealth.detail for the first fault, or "" when the certificate
// parses, matches its key and is within its validity at now (RFC 5280
// 4.1.2.5), and the client CA, when named, holds a certificate. No path or
// content of a file is put in the phrase.
func checkTLSFiles(dir string, files tenant.ReceiverTLS, now time.Time) string {
	certPEM, err := readTLSFile(dir, files.CertificateFile)
	if err != nil {
		return tenant.PhraseCertificateUnreadable
	}
	keyPEM, err := readTLSFile(dir, files.PrivateKeyFile)
	if err != nil {
		return tenant.PhraseKeyUnreadable
	}
	block, _ := pem.Decode(certPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		return tenant.PhraseCertificateUnreadable
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return tenant.PhraseCertificateUnreadable
	}
	if k, _ := pem.Decode(keyPEM); k == nil {
		return tenant.PhraseKeyUnreadable
	}
	if _, err := tls.X509KeyPair(certPEM, keyPEM); err != nil {
		return tenant.PhraseCertificateKeyMismatch
	}
	switch {
	case now.After(leaf.NotAfter):
		return tenant.PhraseCertificateExpired
	case now.Before(leaf.NotBefore):
		return tenant.PhraseCertificateNotYet
	}
	if files.ClientCAFile != "" {
		caPEM, err := readTLSFile(dir, files.ClientCAFile)
		if err != nil || !x509.NewCertPool().AppendCertsFromPEM(caPEM) {
			return tenant.PhraseClientCAUnreadable
		}
	}
	return ""
}

// readTLSFile reads one file of the TLS directory dir, at most
// maxCheckedTLSFile bytes, through an os.Root of dir.
func readTLSFile(dir, name string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxCheckedTLSFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxCheckedTLSFile {
		return nil, errors.New("the file is larger than a TLS file can be")
	}
	return b, nil
}
