// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// ApplyReceiver returns stored with the fields named set to their values in
// change, checked by the contract's rules of a partial change and then as a
// whole. A driver calls it inside its transaction with the row it read.
func ApplyReceiver(stored, change Receiver, fields []ReceiverField) (Receiver, error) {
	if len(fields) == 0 {
		return stored, invalid("a change of a receiver names at least one field")
	}
	if len(fields) > maxReceiverFieldCount {
		return stored, invalid("a change of a receiver names each field once")
	}
	if err := CheckUpdated("receiver", change.IfUpdated, stored.Updated); err != nil {
		return stored, err
	}
	out := stored
	out.DIMSE.Callers = slices.Clone(stored.DIMSE.Callers)
	out.DIMSE.SOPClasses = slices.Clone(stored.DIMSE.SOPClasses)
	out.DIMSE.TransferSyntaxes = slices.Clone(stored.DIMSE.TransferSyntaxes)
	out.DIMSE.QueryRetrieve = stored.DIMSE.QueryRetrieve.Clone()
	out.DIMSE.Commitment = stored.DIMSE.Commitment.Clone()
	out.DIMSE.Worklist = stored.DIMSE.Worklist.Clone()
	out.DIMSE.Rejections = stored.DIMSE.Rejections.Clone()
	out.STOW.Keys = slices.Clone(stored.STOW.Keys)
	out.STOW.Rejections = stored.STOW.Rejections.Clone()
	out.ForwardTo = slices.Clone(stored.ForwardTo)
	out.Routing = stored.Routing.Clone()
	out.Import = cloneImport(stored.Import)
	if stored.DIMSE.TLS != nil {
		t := *stored.DIMSE.TLS
		out.DIMSE.TLS = &t
	}
	if stored.Naming != nil {
		n := *stored.Naming
		out.Naming = &n
	}
	tlsPart := func() *ReceiverTLS {
		if out.DIMSE.TLS == nil {
			out.DIMSE.TLS = &ReceiverTLS{}
		}
		return out.DIMSE.TLS
	}
	for _, f := range fields {
		if typ, _, typed := strings.Cut(string(f), "."); typed && ReceiverType(typ) != stored.Type {
			return stored, invalid("a change of a " + string(stored.Type) + " receiver names a field of another type: " + strconv.Quote(string(f)))
		}
		switch f {
		case FieldEnabled:
			out.Enabled = change.Enabled
		case FieldStorage:
			out.Storage = change.Storage
		case FieldNaming:
			out.Naming = nil
			if change.Naming != nil {
				n := *change.Naming
				out.Naming = &n
			}
		case FieldNamespace:
			out.Namespace = change.Namespace
		case FieldQuietPeriod:
			out.QuietPeriod = change.QuietPeriod
		case FieldMaxOpenTime:
			out.MaxOpenTime = change.MaxOpenTime
		case FieldMaxFileBytes:
			out.MaxFileBytes = change.MaxFileBytes
		case FieldDIMSEPort:
			out.DIMSE.Port = change.DIMSE.Port
		case FieldDIMSEBindAddress:
			out.DIMSE.BindAddress = change.DIMSE.BindAddress
		case FieldDIMSEAETitle:
			out.DIMSE.AETitle = change.DIMSE.AETitle
		case FieldDIMSECallers:
			out.DIMSE.AnyCaller = false
			out.DIMSE.Callers = slices.Clone(change.DIMSE.Callers)
		case FieldDIMSEAnyCaller:
			if !change.DIMSE.AnyCaller {
				return stored, invalid("any_caller, when named, is true")
			}
			out.DIMSE.AnyCaller, out.DIMSE.Callers = true, nil
		case FieldDIMSETLS:
			out.DIMSE.TLS = nil
			if change.DIMSE.TLS != nil {
				t := *change.DIMSE.TLS
				out.DIMSE.TLS = &t
			}
		case FieldDIMSETLSCert:
			cert := ""
			if change.DIMSE.TLS != nil {
				cert = change.DIMSE.TLS.CertificateFile
			}
			tlsPart().CertificateFile = cert
		case FieldDIMSETLSKey:
			key := ""
			if change.DIMSE.TLS != nil {
				key = change.DIMSE.TLS.PrivateKeyFile
			}
			tlsPart().PrivateKeyFile = key
		case FieldDIMSETLSClientCA:
			ca := ""
			if change.DIMSE.TLS != nil {
				ca = change.DIMSE.TLS.ClientCAFile
			}
			tlsPart().ClientCAFile = ca
		case FieldDIMSESOPClasses:
			out.DIMSE.SOPClasses = slices.Clone(change.DIMSE.SOPClasses)
		case FieldDIMSESyntaxes:
			out.DIMSE.TransferSyntaxes = slices.Clone(change.DIMSE.TransferSyntaxes)
		case FieldDIMSEUnknownClasses:
			out.DIMSE.AcceptUnknownClasses = change.DIMSE.AcceptUnknownClasses
		case FieldDIMSEUnknownSyntaxes:
			out.DIMSE.AcceptUnknownSyntaxes = change.DIMSE.AcceptUnknownSyntaxes
		case FieldDIMSEQueryRetrieve:
			out.DIMSE.QueryRetrieve = change.DIMSE.QueryRetrieve.Clone()
		case FieldDIMSECommitment:
			out.DIMSE.Commitment = change.DIMSE.Commitment.Clone()
		case FieldDIMSEWorklist:
			out.DIMSE.Worklist = change.DIMSE.Worklist.Clone()
		case FieldDIMSERejections:
			out.DIMSE.Rejections = change.DIMSE.Rejections.Clone()
		case FieldSTOWRejections:
			out.STOW.Rejections = change.STOW.Rejections.Clone()
		case FieldSTOWKeys:
			out.STOW.Keys = slices.Clone(change.STOW.Keys)
		case FieldSTOWMaxRequest:
			out.STOW.MaxRequestBytes = change.STOW.MaxRequestBytes
		case FieldForwardTo:
			out.ForwardTo = slices.Clone(change.ForwardTo)
		case FieldDeidentification:
			out.Profile = change.Profile
		case FieldDeface:
			out.Deface, out.DefaceByInstallation = change.Deface, change.DefaceByInstallation
		case FieldJoinArchived:
			out.JoinArchived = change.JoinArchived
		case FieldJoinUnknown:
			out.JoinUnknown = change.JoinUnknown
		case FieldAcceptGivenLabels:
			out.AcceptGivenLabels = change.AcceptGivenLabels
		case FieldImporter:
			if stored.Type != ReceiverImport {
				return stored, invalid("a change of a " + string(stored.Type) + " receiver names a field of another type: " + strconv.Quote(string(f)))
			}
			out.Import = cloneImport(change.Import)
		default:
			return stored, invalid("a change of a receiver names a field it does not have: " + strconv.Quote(string(f)))
		}
	}
	if out.Deidentifies() && !stored.Deidentifies() && !slices.Contains(fields, FieldAcceptGivenLabels) {
		// Turned on for files whose identity is kept anyway, it says nothing of
		// files whose identity is to be removed.
		out.AcceptGivenLabels = false
	}
	if err := out.Validate(); err != nil {
		return stored, err
	}
	return out, nil
}

// ReceiversClash reports whether two receivers of one tenant would contend
// for what only one may have. Two stow receivers clash when they list a key
// in common, since a request names no receiver and is taken by the one
// receiver that lists its key. Two DIMSE receivers clash when they would
// contend for one port at the operating system: on the same port, two bind
// addresses clash when they are equal, when either is empty (every
// address), when either is "::" (every IPv6 address, and on a dual-stack
// system every IPv4 address too, so the rule is the strict one), and when
// either is "0.0.0.0" and the other is an IPv4 address (every IPv4
// address). A specific IPv4 and a specific IPv6 address do not clash.
// IPv4-mapped IPv6 addresses are refused by Validate, so each address has
// one spelling here.
func ReceiversClash(a, b Receiver) bool {
	if a.Type == ReceiverSTOW && b.Type == ReceiverSTOW {
		return slices.ContainsFunc(a.STOW.Keys, func(k string) bool { return slices.Contains(b.STOW.Keys, k) })
	}
	if a.Type != ReceiverDIMSE || b.Type != ReceiverDIMSE || a.DIMSE.Port != b.DIMSE.Port {
		return false
	}
	x, y := a.DIMSE.BindAddress, b.DIMSE.BindAddress
	if x == "" || y == "" || x == y || x == "::" || y == "::" {
		return true
	}
	ipv4 := func(s string) bool { ad, err := netip.ParseAddr(s); return err == nil && ad.Is4() }
	return (x == "0.0.0.0" && ipv4(y)) || (y == "0.0.0.0" && ipv4(x))
}

// ClashError is the refusal of a receiver that clashes with other
// (ReceiversClash), in the words of what the two contend for.
func ClashError(other Receiver) error {
	if other.Type == ReceiverSTOW {
		return Precondition("the receiver " + other.Name + " already takes requests from one of these keys; a key is listed by one stow receiver of a tenant")
	}
	return Precondition("the receiver " + other.Name + " listens on the same port and an overlapping address")
}
