// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"net/netip"
)

// DIMSEReceiver is a DICOM listener's configuration.
type DIMSEReceiver struct {
	// Port is the TCP port, 1 to 65535.
	Port int
	// BindAddress is the server's address it listens on, empty for the
	// installation's default.
	BindAddress string
	// AETitle is the AE title a caller must call.
	AETitle string
	// AnyCaller admits every caller; when false, Callers lists those
	// admitted, and an empty list admits nobody.
	AnyCaller bool
	// Callers are the rules a caller must match one of.
	Callers []CallerRule
	// TLS is where its certificate and key are, nil for no TLS.
	TLS *ReceiverTLS
	// SOPClasses are the SOP Class UIDs it accepts, empty for the server's
	// default set.
	SOPClasses []string
	// TransferSyntaxes are the Transfer Syntax UIDs it accepts, empty for
	// the server's default set.
	TransferSyntaxes []string
	// AcceptUnknownClasses also takes a C-STORE of a SOP class the standard
	// as this version knows it does not hold: a private one, such as a
	// vendor's raw data, or a storage class of a later edition. False, the
	// default, refuses the presentation context, so what the archive cannot
	// name is taken only where a person said so.
	AcceptUnknownClasses bool
	// AcceptUnknownSyntaxes also takes a storage context in a transfer
	// syntax the standard as this version knows it does not hold, a
	// vendor's private one. The bytes are kept as sent; no such file is ever
	// de-identified, since how it is encoded is not known. False, the
	// default, refuses the syntax.
	AcceptUnknownSyntaxes bool
	// QueryRetrieve is the Query/Retrieve service it answers for the
	// tenant (receiver_qr.go), nil for none: without it no Query/Retrieve
	// context is negotiated, as before the service existed.
	QueryRetrieve *QueryRetrieve
	// Commitment is the Storage Commitment service it answers
	// (receiver_commitment.go), nil for none: without it the Storage
	// Commitment Push Model is not negotiated.
	Commitment *Commitment
	// Worklist is the Modality Worklist and MPPS services it answers
	// (receiver_worklist.go), nil for none: without it neither SOP class is
	// negotiated.
	Worklist *Worklist
	// Rejections is the rule for rejection notes it applies
	// (receiver_rejection.go), nil for none: a note is then archived as an
	// ordinary document.
	Rejections *RejectionPolicy
}

// CallerRule admits callers by calling AE title, address range, or both,
// and, for a Query/Retrieve block only, by client certificate.
type CallerRule struct {
	// CallingAETitle is the AE title a caller must give, empty for any.
	CallingAETitle string
	// AddressRange is a range in CIDR form with its host bits zero, empty
	// for any address.
	AddressRange string
	// CertificateSHA256 is the SHA-256 of the DER of the certificate the
	// caller must present over TLS, the leaf of a chain the receiver
	// verified against its client CA file, in lowercase hexadecimal; empty
	// for none. Only a Query/Retrieve block's rule names one: an AE title
	// is a label any program may send, a certificate is proof.
	CertificateSHA256 string
}

// Admits reports whether the receiver admits a caller that gives the
// Calling AE Title aeTitle from addr (receiver.proto, allowed_callers):
// every caller when it says any caller; otherwise a caller that matches at
// least one rule, where a rule matches when each part it names matches (the
// title compared exactly, case and spaces included, since PS3.8 9.3.2 makes
// it a fixed field the caller fills; the address inside the range). An
// empty list admits nobody, so a receiver is closed until a person lists a
// caller, and an address that is not valid matches no range. An IPv4
// address carried as IPv6 (::ffff:a.b.c.d, as a listener on both families
// sees an IPv4 caller) is compared as the IPv4 address it is.
func (d DIMSEReceiver) Admits(aeTitle string, addr netip.Addr) bool {
	if d.AnyCaller {
		return true
	}
	addr = addr.Unmap().WithZone("")
	for _, rule := range d.Callers {
		if rule.CallingAETitle != "" && rule.CallingAETitle != aeTitle {
			continue
		}
		if rule.AddressRange != "" {
			p, err := netip.ParsePrefix(rule.AddressRange)
			if err != nil || !addr.IsValid() || !p.Contains(addr) {
				continue
			}
		}
		return true
	}
	return false
}

// isZero reports whether d holds nothing, as a receiver of another type
// keeps it.
func (d DIMSEReceiver) isZero() bool {
	return d.Port == 0 && d.BindAddress == "" && d.AETitle == "" && !d.AnyCaller && len(d.Callers) == 0 &&
		d.TLS == nil && len(d.SOPClasses) == 0 && len(d.TransferSyntaxes) == 0 && d.QueryRetrieve == nil &&
		d.Commitment == nil && d.Worklist == nil && d.Rejections == nil && !d.AcceptUnknownClasses && !d.AcceptUnknownSyntaxes
}

func (d DIMSEReceiver) validate() error {
	if d.Port < 1 || d.Port > 65535 {
		return invalid("a port is 1 to 65535")
	}
	if d.BindAddress != "" {
		a, err := netip.ParseAddr(d.BindAddress)
		if err != nil || a.Zone() != "" || a.String() != d.BindAddress {
			return invalid("a bind address is an IPv4 address in dotted form or an IPv6 address in the form of RFC 5952, without a zone")
		}
		if a.Is4In6() {
			// One address, two spellings: kept in its IPv4 form only, so
			// the clash rule sees one address.
			return invalid("an IPv4-mapped IPv6 address is written in its IPv4 form, such as 192.0.2.1")
		}
	}
	if err := ValidateAETitle(d.AETitle); err != nil {
		return err
	}
	if d.AnyCaller && len(d.Callers) > 0 {
		return invalid("a receiver admits any caller or the callers it lists, not both")
	}
	if err := validateCallerRules(d.Callers, false); err != nil {
		return err
	}
	if d.TLS != nil {
		files := []string{d.TLS.CertificateFile, d.TLS.PrivateKeyFile}
		if d.TLS.ClientCAFile != "" {
			files = append(files, d.TLS.ClientCAFile)
		}
		for _, f := range files {
			if f == "" || len(f) > MaxTLSFileLength || f[0] == '.' || !allBytes(f, pathByte) {
				return invalid("a TLS file's name is 1 to 255 of A-Z, a-z, 0-9, ., _ and -, not starting with a dot")
			}
		}
	}
	if q := d.QueryRetrieve; q != nil {
		if err := q.validate(); err != nil {
			return err
		}
		if err := q.validateOn(d.TLS); err != nil {
			return err
		}
	}
	if c := d.Commitment; c != nil {
		if err := c.validate(); err != nil {
			return err
		}
		if err := c.validateOn(d.TLS); err != nil {
			return err
		}
	}
	if w := d.Worklist; w != nil {
		if err := w.validate(); err != nil {
			return err
		}
		if err := w.validateOn(d.TLS); err != nil {
			return err
		}
	}
	if p := d.Rejections; p != nil {
		if err := p.validate(ReceiverDIMSE); err != nil {
			return err
		}
		if err := p.validateOn(d.TLS); err != nil {
			return err
		}
	}
	if len(d.SOPClasses) > MaxSOPClasses {
		return invalid("a receiver accepts at most 512 SOP classes")
	}
	for _, u := range d.SOPClasses {
		if err := validateUID("SOP Class UID", u); err != nil {
			return err
		}
	}
	if len(d.TransferSyntaxes) > MaxTransferSyns {
		return invalid("a receiver accepts at most 64 transfer syntaxes")
	}
	for _, u := range d.TransferSyntaxes {
		if err := validateUID("Transfer Syntax UID", u); err != nil {
			return err
		}
	}
	return nil
}
