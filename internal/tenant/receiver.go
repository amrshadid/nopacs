// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/fault"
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
	// AcceptGivenLabels says the files of a prepared study are archived under
	// the labels it was prepared with (PreparedStudy). False, as for every
	// receiver made before the field, they are held until it is turned on: a
	// label a person gave may name a patient, and labels go into storage
	// keys, lists and events, so a person decides it for each receiver. A
	// change that makes the receiver de-identify turns it off unless the change
	// names it (ApplyReceiver): it was turned on for files kept as received.
	AcceptGivenLabels bool
	// Created is when it was added; Updated when it last changed.
	Created, Updated time.Time
	// IfUpdated, in a change given to ApplyReceiver, when not zero, is the
	// update time its etag named (ETag): the change is made only while the
	// stored receiver still has it. A field of its own, never Updated, so a
	// caller that changes a receiver it read is not held to that read unasked.
	IfUpdated time.Time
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
	// certificate is verified against (mutual TLS), empty for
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
// can name (FieldImporter, FieldDeface, the join fields and
// FieldAcceptGivenLabels among them).
const maxReceiverFieldCount = 34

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
