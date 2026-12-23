// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// ReceiverType is a receiver's type. Its text is what a store keeps.
type ReceiverType string

// The receiver types.
const (
	// ReceiverDIMSE is a DICOM listener on one port (PS3.8, PS3.7).
	ReceiverDIMSE ReceiverType = "dimse"
	// ReceiverSTOW takes instances stored over HTTP into the tenant's
	// DICOMweb service, STOW-RS (PS3.18 10.5), from the keys it lists.
	ReceiverSTOW ReceiverType = "stow"
)

// The bounds of a receiver's configuration, the API contract's.
const (
	MinQuietPeriod   = 5 * time.Second
	MaxQuietPeriod   = time.Hour
	MinMaxOpenTime   = time.Minute
	MaxMaxOpenTime   = 24 * time.Hour
	MinMaxFileBytes  = 1024
	MaxMaxFileBytes  = 1 << 38
	MaxCallerRules   = 256
	MaxSOPClasses    = 512
	MaxTransferSyns  = 64
	MaxTLSFileLength = 255
	MaxAddressRange  = 64
	// MaxSTOWKeys bounds the keys one stow receiver lists.
	MaxSTOWKeys = 256
	// MaxForwardTo is the most senders a receiver forwards to.
	MaxForwardTo = 16
	// MinMaxRequestBytes and MaxMaxRequestBytes bound a stow receiver's
	// largest request: at least its smallest largest file, at most 1 TiB.
	MinMaxRequestBytes = MinMaxFileBytes
	MaxMaxRequestBytes = 1 << 40
)

// The defaults the contract gives a receiver that leaves them out; the
// caller fills them before a receiver reaches a store, which stores what it
// is given.
const (
	DefaultQuietPeriod  = 60 * time.Second
	DefaultMaxOpenTime  = time.Hour
	DefaultMaxFileBytes = 1 << 32
	// DefaultMaxRequestBytes is a stow receiver's largest request when it
	// names none: 16 GiB, a large study in one request.
	DefaultMaxRequestBytes = 1 << 34
)

// Receiver is a way for data to arrive at a tenant, and how what arrives is
// handled.
type Receiver struct {
	// Name is the receiver's name, under the rule of a tenant's name.
	Name string
	// Type is its type; DIMSE, STOW or Import holds that type's
	// configuration, and the others are their zero values.
	Type ReceiverType
	// DIMSE is a DIMSE receiver's configuration.
	DIMSE DIMSEReceiver
	// STOW is a stow receiver's configuration.
	STOW STOWReceiver
	// Import is an import receiver's configuration (receiver_import.go).
	Import ImportReceiver
	// Enabled says it accepts data.
	Enabled bool
	// Storage names the storage what it receives is archived to.
	Storage string
	// Naming is its naming rule, nil for the default (naming.DefaultSpec).
	Naming *naming.Spec
	// Namespace is the namespace of the patient identity of a file it
	// receives that names no issuer of its Patient ID
	// (naming.PatientIdentity): empty for the tenant's default, or a name
	// under the rule of a tenant's name. Two receivers of two namespaces
	// make two patients of one Patient ID that comes with no issuer.
	Namespace string
	// QuietPeriod is how long without a file before a reception is
	// complete: whole seconds, 5 seconds to 1 hour.
	QuietPeriod time.Duration
	// MaxOpenTime is the longest a reception stays receiving: whole
	// seconds, 1 minute to 24 hours, not less than QuietPeriod.
	MaxOpenTime time.Duration
	// MaxFileBytes is the largest file it accepts, 1024 to 2^38.
	MaxFileBytes int64
	// ForwardTo names the senders each reception it completes is sent to,
	// one job per sender when the reception reaches done; at most
	// MaxForwardTo, each once, each a sender the tenant has (the store's
	// to check).
	ForwardTo []string
	// Profile is the de-identification profile version every file it
	// receives is de-identified with before any byte of it reaches a
	// storage; the zero ref archives what it receives as received. The
	// version must be one the tenant has (the caller checks, since a
	// version is never removed), and an as-received receiver may exist
	// only where the tenant's setting receiver.allow-as-received allows it
	// (the caller's to check too).
	Profile ProfileRef
	// Routing is the rule set version the receiver runs (Routing.Version),
	// which chooses for each study the storage and profile version in
	// place of Storage and Profile, and forwards copies besides ForwardTo;
	// its zero value chooses nothing, and every study goes as those say.
	// It is set only by a rule set's creation or activation (Routing,
	// the store's), never by UpdateReceiver.
	Routing RuleSet
	// Deface is whether the head MR and CT series it archives have their
	// face and ears removed (deface.go); DefaceFollow follows the tenant's
	// setting.
	Deface DefaceMode
	// DefaceByInstallation says an admin of the installation set Deface:
	// only then does an off or on below the tenant's required count
	// (EffectiveDeface). The API sets it with each change of the mode,
	// cleared when the caller is anyone else.
	DefaceByInstallation bool
	// JoinArchived says a file holding this tenant's archived, de-identified
	// study UID joins that study, keeping the archive's UIDs it names
	// (receive's join), in place of being filed as a new study; only on a
	// receiver that de-identifies (validateJoin).
	JoinArchived bool
	// JoinUnknown is what a receiver with JoinArchived does with a file it
	// cannot join.
	JoinUnknown JoinUnknownMode
	// Created is when it was added; Updated when it last changed.
	Created, Updated time.Time
	// IfUpdated, in a change given to ApplyReceiver, when not zero, is the
	// update time its etag named (ETag): the change is made only while the
	// stored receiver still has it. A field of its own, never Updated, so a
	// caller that changes a receiver it read is not held to that read unasked.
	IfUpdated time.Time
}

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

// STOWReceiver is the configuration of a receiver that takes instances
// stored over HTTP (PS3.18 10.5). It is closed by default: a request is
// taken only from a key it lists, and that key must also hold writer or
// more on the tenant, which the request's check asks before anything else.
type STOWReceiver struct {
	// Keys are the ids of the keys whose requests it takes; an empty list
	// takes none. A key is listed by at most one stow receiver of a
	// tenant, so which receiver a request comes to is never a choice. The
	// route also takes a key rotated from one listed (the master holds the
	// line of rotations, master.FindRotatedFrom); Accepts asks only the
	// list.
	Keys []string
	// MaxRequestBytes is the largest request body it reads, from 1024 to
	// 2^40; each part is also bounded by the receiver's MaxFileBytes.
	MaxRequestBytes int64
	// Rejections is the rule for rejection notes stored through it, as
	// DIMSEReceiver.Rejections; its callers are key ids or "@CIDR".
	Rejections *RejectionPolicy
}

// Accepts reports whether the receiver takes a request made with the key
// whose id is keyID. An empty id, the local operator's, is never listed.
func (s STOWReceiver) Accepts(keyID string) bool {
	return keyID != "" && slices.Contains(s.Keys, keyID)
}

// isZero reports whether s holds nothing, as a receiver of another type
// keeps it.
func (s STOWReceiver) isZero() bool {
	return len(s.Keys) == 0 && s.MaxRequestBytes == 0 && s.Rejections == nil
}

func (s STOWReceiver) validate() error {
	if len(s.Keys) > MaxSTOWKeys {
		return invalid("a stow receiver lists at most 256 keys")
	}
	seen := make(map[string]bool, len(s.Keys))
	for _, k := range s.Keys {
		if err := validateKeyID(k); err != nil {
			return err
		}
		if seen[k] {
			return invalid("a stow receiver lists each key once")
		}
		seen[k] = true
	}
	if s.MaxRequestBytes < MinMaxRequestBytes || s.MaxRequestBytes > MaxMaxRequestBytes {
		return invalid("a largest request is 1024 to 2^40 bytes")
	}
	if s.Rejections != nil {
		return s.Rejections.validate(ReceiverSTOW)
	}
	return nil
}

// validateKeyID refuses what cannot be a key's id (master.ValidateKeyRef),
// a whole key included, so a key pasted in place of its id is never kept
// in a receiver's configuration and never repeated in the error.
func validateKeyID(id string) error {
	if err := master.ValidateKeyRef("key id", id); err != nil {
		return invalid(fault.Message(err))
	}
	return nil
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

// ReceiverTLS names the files of a receiver's certificate and key in the
// tenant's TLS directory, and of the CAs its callers' certificates are
// verified against.
type ReceiverTLS struct {
	// CertificateFile is the certificate chain's file name.
	CertificateFile string
	// PrivateKeyFile is the private key's file name.
	PrivateKeyFile string
	// ClientCAFile is the file of the CA certificates a caller's
	// certificate is verified against (mutual TLS, PS3.15 B.9), empty for
	// none: a caller then presents none that counts. A caller without a
	// certificate is still served what a rule without one admits (a
	// modality storing), so storing callers need not have one.
	ClientCAFile string
}

// ReceiverField names one field of a receiver a partial change sets, as the
// API contract's update mask names it.
type ReceiverField string

// The fields of a receiver a change can name.
const (
	FieldEnabled          ReceiverField = "enabled"
	FieldStorage          ReceiverField = "storage"
	FieldNaming           ReceiverField = "naming"
	FieldNamespace        ReceiverField = "namespace"
	FieldQuietPeriod      ReceiverField = "quiet_period"
	FieldMaxOpenTime      ReceiverField = "max_open_time"
	FieldMaxFileBytes     ReceiverField = "max_file_bytes"
	FieldDIMSEPort        ReceiverField = "dimse.port"
	FieldDIMSEBindAddress ReceiverField = "dimse.bind_address"
	FieldDIMSEAETitle     ReceiverField = "dimse.ae_title"
	FieldDIMSECallers     ReceiverField = "dimse.allowed_callers"
	FieldDIMSEAnyCaller   ReceiverField = "dimse.any_caller"
	FieldDIMSETLS         ReceiverField = "dimse.tls"
	FieldDIMSETLSCert     ReceiverField = "dimse.tls.certificate_file"
	FieldDIMSETLSKey      ReceiverField = "dimse.tls.private_key_file"
	FieldDIMSETLSClientCA ReceiverField = "dimse.tls.client_ca_file"
	FieldDIMSESOPClasses  ReceiverField = "dimse.sop_classes"
	FieldDIMSESyntaxes    ReceiverField = "dimse.transfer_syntaxes"
	// FieldDIMSEUnknownClasses and FieldDIMSEUnknownSyntaxes set whether the
	// receiver takes what the standard, as this version knows it, does not
	// hold.
	FieldDIMSEUnknownClasses  ReceiverField = "dimse.accept_unknown_classes"
	FieldDIMSEUnknownSyntaxes ReceiverField = "dimse.accept_unknown_syntaxes"
	FieldSTOWKeys             ReceiverField = "stow.key_ids"
	FieldSTOWMaxRequest       ReceiverField = "stow.max_request_bytes"
	FieldForwardTo            ReceiverField = "forward_to"
	// FieldDeidentification sets Profile: the profile version, or the zero
	// ref for as received.
	FieldDeidentification ReceiverField = "deidentification"
)

// maxReceiverFieldCount is how many fields a receiver has that a change
// can name (FieldImporter, FieldDeface and the join fields among them).
const maxReceiverFieldCount = 33

// NamespaceChanges reports whether a change from stored to next moves the
// receiver to another namespace. A store refuses such a change, with
// NamespaceFixed, once the receiver has received anything (a reception or
// a quarantined file names it).
func NamespaceChanges(stored, next Receiver) bool { return stored.Namespace != next.Namespace }

// NamespaceFixed is the refusal of a namespace change on a receiver that
// has received data. The namespace is who a Patient ID that comes with no
// issuer belongs to: changed under a receiver that has named patients by
// it, the same patient's next study would be a new patient, and a delete
// of the old patient would no longer hold a re-sent file. A receiver for
// another population is a new receiver.
func NamespaceFixed(receiver string) error {
	return Precondition("receiver.namespace: the receiver " + receiver + " has received data, so its namespace is fixed: " +
		"a Patient ID that comes with no issuer is named by it, and changed, the same patient's next study would become a new patient; " +
		"add a new receiver with the other namespace for the other population")
}

// Deidentifies reports whether the receiver de-identifies what it
// receives, rather than archiving it as received.
func (r Receiver) Deidentifies() bool { return !r.Profile.IsZero() }

// PlainPlaceholders returns the placeholders of r's naming rule that put a
// received value into a label as it is, not hashed (naming.Rule.Plain);
// none for the default rule. A label is kept in the reception's row when
// the reception is identified, before any file is de-identified, so a
// receiver that de-identifies may have no such placeholder: the caller
// refuses one that does. A rule that does not parse has none here, since
// Validate refuses it.
func (r Receiver) PlainPlaceholders() []string {
	if r.Naming == nil {
		return nil
	}
	rule, err := r.NamingRule()
	if err != nil {
		return nil
	}
	return rule.Plain()
}

// Validate returns an Invalid error unless r can be stored, by the
// contract's rule of each field, or a precondition failure for a receiver
// that de-identifies whose naming rule puts a value into a label unhashed,
// or for a receiver that archives as received one of whose routes names a
// profile version.
// Whether its storage, and its routes' storages and senders, exist and
// whether its port is free are the store's to check, in its transaction.
func (r Receiver) Validate() error {
	if err := ValidateName("receiver", r.Name); err != nil {
		return err
	}
	if err := ValidateName("storage", r.Storage); err != nil {
		return err
	}
	if r.Namespace != "" {
		if err := ValidateName("namespace", r.Namespace); err != nil {
			return err
		}
	}
	if r.QuietPeriod < MinQuietPeriod || r.QuietPeriod > MaxQuietPeriod || r.QuietPeriod%time.Second != 0 {
		return invalid("a quiet period is a whole number of seconds from 5 seconds to 1 hour")
	}
	if r.MaxOpenTime < MinMaxOpenTime || r.MaxOpenTime > MaxMaxOpenTime || r.MaxOpenTime%time.Second != 0 {
		return invalid("a longest open time is a whole number of seconds from 1 minute to 24 hours")
	}
	if r.MaxOpenTime < r.QuietPeriod {
		return invalid("a longest open time is not less than the quiet period")
	}
	if r.MaxFileBytes < MinMaxFileBytes || r.MaxFileBytes > MaxMaxFileBytes {
		return invalid("a largest file is 1024 to 2^38 bytes")
	}
	if len(r.ForwardTo) > MaxForwardTo {
		return invalid("a receiver forwards to at most 16 senders")
	}
	for i, f := range r.ForwardTo {
		if err := ValidateSenderName(f); err != nil {
			return err
		}
		if slices.Contains(r.ForwardTo[:i], f) {
			return invalid("a receiver names each sender it forwards to once")
		}
	}
	if !r.Profile.IsZero() {
		if err := r.Profile.Validate(); err != nil {
			return err
		}
	}
	if err := r.CheckRuleSet(r.Routing); err != nil {
		return err
	}
	if err := validateDeface("receiver.deface", r.Deface); err != nil {
		return err
	}
	if err := r.validateJoin(); err != nil {
		return err
	}
	if r.Naming != nil {
		// An import receiver's rule may also use the parts its layout
		// and map give (GivenParts); a part neither the rule's pattern nor
		// they give, or one both would fill, is refused here, not on a
		// file.
		rule, err := r.NamingRule()
		if err != nil {
			// New, not Wrap: the message carries the fault for the caller,
			// and a wrapped cause would be worded again in the log's text.
			return fault.Wrap(fault.Invalid, err, "the naming rule is not valid: "+err.Error())
		}
		// A label is kept with its reception before any file of it is
		// de-identified, so a receiver that de-identifies takes no value
		// into a label unhashed. A precondition, not a malformed request:
		// each field is valid, and the same rule is taken by a receiver
		// that archives as received.
		if plain := rule.Plain(); r.Deidentifies() && len(plain) > 0 {
			msg := "receiver.naming: a receiver that de-identifies makes its labels from hashed values only, and the naming rule puts " +
				strings.Join(plain, ", ") + " into a label as received; write each as {#...}"
			// The first such placeholder rides in the chain as a syntax error
			// does, so the API places the refusal under its template's field.
			if at := rule.PlainFault(); at != nil {
				return fault.Wrap(fault.Precondition, at, msg)
			}
			return Precondition(msg)
		}
	}
	switch r.Type {
	case ReceiverDIMSE:
		if !r.STOW.isZero() || !r.Import.isZero() {
			return invalid("a dimse receiver has no stow or import configuration")
		}
		return r.DIMSE.validate()
	case ReceiverSTOW:
		if !r.DIMSE.isZero() || !r.Import.isZero() {
			return invalid("a stow receiver has no dimse or import configuration")
		}
		return r.STOW.validate()
	case ReceiverImport:
		if !r.DIMSE.isZero() || !r.STOW.isZero() {
			return invalid("an import receiver has no dimse or stow configuration")
		}
		return r.Import.validate()
	case ReceiverJob:
		if !r.DIMSE.isZero() || !r.STOW.isZero() || !r.Import.isZero() {
			return invalid("a job receiver has no dimse, stow or import configuration")
		}
		return nil
	}
	return invalid("a receiver's type is dimse, stow, import or job")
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

// CheckRuleSet returns an error unless the receiver may run rs: a rule set
// of its own (rs.Validate), and an archive rule that names a profile only
// while the receiver de-identifies, a precondition failure otherwise. The
// zero rule set, none, it may always run.
func (r Receiver) CheckRuleSet(rs RuleSet) error {
	if rs.Version == 0 && rs.IsZero() {
		return nil
	}
	if rs.Receiver != r.Name {
		return invalid("a receiver runs a rule set of its own")
	}
	if err := rs.Validate(); err != nil {
		return err
	}
	for _, a := range rs.Archive {
		if a.Naming == nil {
			continue
		}
		rule, err := r.namingRuleOf(*a.Naming)
		if err != nil {
			return fault.Wrap(fault.Invalid, err, "rule set: archive rule "+a.Name+": the naming rule is not valid: "+err.Error())
		}
		// As for the receiver's own rule (Validate): a label is kept
		// before any file is de-identified.
		if plain := rule.Plain(); r.Deidentifies() && len(plain) > 0 {
			msg := "rule set: archive rule " + a.Name + ": a receiver that de-identifies makes its labels from hashed values only, " +
				"and the naming rule puts " + strings.Join(plain, ", ") + " into a label as received; write each as {#...}"
			if at := rule.PlainFault(); at != nil {
				return fault.Wrap(fault.Precondition, at, msg)
			}
			return Precondition(msg)
		}
	}
	if r.Deidentifies() {
		return nil
	}
	for _, a := range rs.Archive {
		// The receiver's choice decides how a file lands, its UIDs
		// remapped and its checksum keyed or not, before any rule is
		// evaluated; a rule cannot make a file landed as received into
		// one de-identified. A precondition: the same rule is taken once
		// the receiver de-identifies.
		if !a.Profile.IsZero() {
			return Precondition("rule set version " + strconv.Itoa(int(rs.Version)) + ": archive rule " + a.Name +
				" names a profile version, and the receiver archives as received; " +
				"an archive rule's profile replaces the profile of a receiver that de-identifies, so make the receiver de-identify first")
		}
	}
	return nil
}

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
		case FieldImporter:
			if stored.Type != ReceiverImport {
				return stored, invalid("a change of a " + string(stored.Type) + " receiver names a field of another type: " + strconv.Quote(string(f)))
			}
			out.Import = cloneImport(change.Import)
		default:
			return stored, invalid("a change of a receiver names a field it does not have: " + strconv.Quote(string(f)))
		}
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
