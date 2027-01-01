// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/deface"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// What a caller reads may leave the site: an AI agent sends whatever a
// command prints to the model's vendor. So the values a preview or a trial
// holds (what the sender sent, before de-identification) are answered only
// when asked for (show_values, audited), and a masked key, the key such a
// service holds (access.Principal.Masked), is never answered a value that
// is not in its archived, de-identified form. A request that holds
// originals whatever it names says so in its requirement
// (access.Requirement.AnswersOriginals) and the check refuses it; what only
// the handler can tell holds originals goes through
// access.Decision.RefuseOriginals, here and in each handler.

// A masked key is also refused what decides where the archive's bytes go
// (access.Requirement.ChoosesDestination): a send, a replica, a storage, a
// sender, a receiver's forwarding. The service that holds such a key is
// outside the site; where data goes is a person's choice.

// receiverChangeNeed returns the requirement of adding the receiver rcv
// (paths nil) or of changing the fields paths name to rcv's values, on the
// tenant named name: admin, refused to a masked key when the change makes
// the receiver forward by forward_to, or sets or changes its Query/Retrieve
// block, which names who may read the archive and where a C-MOVE may send
// it, or its client CA file, whose CAs vouch for the block's callers. A change that empties either, or does not name it, is not; a rule
// set's forward rules are RouteService's.
func receiverChangeNeed(name string, rcv *v1.Receiver, paths []string) access.Requirement {
	need := onTenantNamed(name, master.RoleAdmin)
	names := func(p string) bool { return paths == nil || slices.Contains(paths, p) }
	if names("forward_to") && len(rcv.GetForwardTo()) > 0 {
		need = need.ChoosesDestination()
	}
	if names(string(tenant.FieldDIMSEQueryRetrieve)) && rcv.GetDimse().GetQueryRetrieve() != nil {
		need = need.ChoosesDestination()
	}
	// A worklist block opens the order's original values (patients' names
	// and identifiers) to the callers it lists: a person's choice, never a
	// masked key's.
	if names(string(tenant.FieldDIMSEWorklist)) && rcv.GetDimse().GetWorklist() != nil {
		need = need.ChoosesDestination()
	}
	// A storage commitment block names who may ask whether the archive
	// holds a UID and the senders its reports go to; removing one ends the
	// requests it holds open. Each is a person's choice, as a
	// Query/Retrieve block is.
	if (paths != nil && slices.Contains(paths, string(tenant.FieldDIMSECommitment))) ||
		(paths == nil && rcv.GetDimse().GetCommitment() != nil) {
		need = need.ChoosesDestination()
	}
	// The client CA file decides whose certificates a block's callers are
	// verified against: changing it, or setting TLS with one, is choosing
	// who may read.
	if (paths != nil && slices.Contains(paths, string(tenant.FieldDIMSETLSClientCA))) ||
		(names(string(tenant.FieldDIMSETLS)) && rcv.GetDimse().GetTls().GetClientCaFile() != "") {
		need = need.ChoosesDestination()
	}
	// A receiver that keeps files as received, or loses its profile, lets
	// identified data into the archive: a person's decision, never a
	// masked key's.
	if names(string(tenant.FieldDeidentification)) && (rcv.GetAsReceived() != nil || rcv.GetProfile() == nil) {
		need = need.KeepsIdentified()
	}
	// Joining a result to an archived study keeps UIDs the profile would
	// remap, and files the result under the study's patient: how data
	// enters the archive, a person's decision, as the profile is. Turning
	// it off narrows what is kept and stays open.
	if (names(string(tenant.FieldJoinArchived)) && rcv.GetJoinArchived()) ||
		(names(string(tenant.FieldJoinUnknown)) && rcv.GetJoinUnknown() != v1.JoinUnknown_JOIN_UNKNOWN_UNSPECIFIED) {
		need = need.KeepsIdentified()
	}
	// A given label is archived as it is, whatever the profile removes from the
	// files: taking them is a person's decision. Turning it off stays open.
	if names(string(tenant.FieldAcceptGivenLabels)) && rcv.GetAcceptGivenLabels() {
		need = need.KeepsIdentified()
	}
	// A receiver open to any caller takes data from whoever reaches its
	// port: "open to all" is something a person writes down, whatever the
	// receiver does with what it gets.
	if names(string(tenant.FieldDIMSEAnyCaller)) && rcv.GetDimse().GetAnyCaller() {
		need = need.PersonsDecision()
	}
	// What arrives on a receiver's wire is always the sender's original,
	// de-identified only once it lands, whatever the profile: clearing TLS
	// lets it travel in clear, and its certificate and key files are the
	// server's identity toward its callers and name files of the host. Each
	// is a person's decision on every receiver, as plain transport is for
	// senders and webhooks (the *.allow-plain-http settings). A receiver
	// added without TLS is not refused: it is how every receiver starts.
	if paths == nil && rcv.GetDimse().GetTls() != nil {
		need = need.PersonsDecision()
	}
	for _, p := range paths {
		switch tenant.ReceiverField(p) {
		case tenant.FieldDIMSETLS, tenant.FieldDIMSETLSCert, tenant.FieldDIMSETLSKey:
			need = need.PersonsDecision()
		}
	}
	return need
}

// maskedPlainNaming returns the refusal of a masked key's receiver r, added
// or with its naming rule changed, whose rule puts a received value into a
// label as it is (tenant.Receiver.PlainPlaceholders: {PatientID},
// {StudyDate}, a path part of an import); nil when none does, and for any
// other caller. Labels are never withheld: they go into the storage's keys,
// every list, search and event, and so to the masked key itself. A receiver
// that de-identifies refuses such a rule for everyone; one that archives as
// received may hold it only when a person wrote it. Hashed placeholders
// carry no value and stay allowed.
func maskedPlainNaming(d access.Decision, r tenant.Receiver) error {
	if d.Masked() && len(r.PlainPlaceholders()) > 0 {
		return fault.New(fault.Denied, access.MessageMaskedIdentified)
	}
	return nil
}

// asReceivedWidening returns the fields of fields that would widen what a
// receiver that archives as received lets in: turning it on, or its taking
// of SOP classes and transfer syntaxes the server does not know, its callers
// (who may send, or anyone) and the AE title they call (a caller rule may
// name it, so another title admits callers set up for it), its STOW-RS
// keys, its storage, where it listens, what kinds and sizes of file it
// takes, and an import receiver's fields (what it reads). Each lets
// identified data into the archive that a person did not let in; a masked
// key is refused them. Turning it off is not among them, nor its namespace,
// which only feeds the hash a patient's label is made from and lets nothing
// more in.
func asReceivedWidening(stored, result tenant.Receiver, fields []tenant.ReceiverField) []string {
	var out []string
	for _, f := range fields {
		switch f {
		case tenant.FieldEnabled:
			if result.Enabled && !stored.Enabled {
				out = append(out, string(f))
			}
		// Taking classes or syntaxes the server does not know lets in what
		// was refused at negotiation, kept as sent; turning it off is not.
		case tenant.FieldDIMSEUnknownClasses:
			if result.DIMSE.AcceptUnknownClasses && !stored.DIMSE.AcceptUnknownClasses {
				out = append(out, string(f))
			}
		case tenant.FieldDIMSEUnknownSyntaxes:
			if result.DIMSE.AcceptUnknownSyntaxes && !stored.DIMSE.AcceptUnknownSyntaxes {
				out = append(out, string(f))
			}
		case tenant.FieldStorage, tenant.FieldDIMSECallers, tenant.FieldDIMSEAnyCaller, tenant.FieldDIMSEBindAddress,
			tenant.FieldDIMSEPort, tenant.FieldDIMSESOPClasses, tenant.FieldDIMSESyntaxes, tenant.FieldSTOWKeys,
			tenant.FieldSTOWMaxRequest, tenant.FieldMaxFileBytes, tenant.FieldImporter, tenant.FieldDIMSEAETitle:
			out = append(out, string(f))
		}
	}
	return out
}

// blockMarks reports whether a change of a receiver's Query/Retrieve block
// from before to after needs what a sender's allow_identified needs
// (mayMark): it sets or clears allow_identified, or changes a block that
// has it, whose callers then read, and whose destinations then receive,
// what the tenant archived as received.
func blockMarks(before, after *tenant.QueryRetrieve) bool {
	identified := (before != nil && before.AllowIdentified) || (after != nil && after.AllowIdentified)
	return identified && !before.Equal(after)
}

// detailShowValues is the detail of a request that asked for values a
// preview hides by default.
const detailShowValues = "show_values"

// showValuesDetails returns details with show_values recorded when the
// request asked for values; a copy, never details itself, and nil for nil
// details when it did not.
func showValuesDetails(show bool, details map[string]string) map[string]string {
	if !show {
		return maps.Clone(details)
	}
	out := maps.Clone(details)
	if out == nil {
		out = map[string]string{}
	}
	out[detailShowValues] = "true"
	return out
}

// refuseAsReceived returns the refusal of a masked key reading in, an
// instance the catalog holds as it was received (no profile version
// de-identified it), so its header and bytes are the sender's originals;
// nil for an instance archived de-identified, and for any other caller.
func refuseAsReceived(d access.Decision, in tenant.SeriesInstance) error {
	if in.Profile.IsZero() {
		return d.RefuseOriginals()
	}
	return nil
}

// recordFor returns the quarantine record f as the contract writes it for
// the caller of d: the path an import read for a caller who may read paths
// (mayReadPaths), and, for a masked key, without what holds an original
// value: the UIDs as received and every detail that holds one.
func recordFor(d access.Decision, f tenant.QuarantinedFile) *v1.QuarantinedFile {
	m := fileMessage(f)
	if mayReadPaths(d) {
		m.ImportPath = f.ImportPath
	}
	if d.Masked() {
		maskRecord(m)
	}
	return m
}

// maskRecord removes from m what holds an original value: the Study,
// Series and SOP Instance UIDs as received, and each detail that holds one
// (a detail holds no value of the file but a UID as received,
// quarantine.proto). The SOP Class and Transfer Syntax UIDs name a kind of
// object and an encoding, never a person, and stay.
func maskRecord(m *v1.QuarantinedFile) {
	m.StudyInstanceUid, m.SeriesInstanceUid, m.SopInstanceUid = "", "", ""
	// The device's values are the file's as received, which a profile may
	// remove (Station Name among PS3.15 Annex E's), so not in their
	// archived form.
	m.DeviceManufacturer, m.DeviceModel, m.DeviceStation = "", "", ""
	for k := range m.Details {
		if strings.HasSuffix(k, "_instance_uid") {
			delete(m.Details, k)
		}
	}
	// A result refused because its study holds files archived as received
	// reads to a masked key as one whose study the tenant does not hold: the
	// cause would tell the key's holder that the archive keeps that study as
	// sent, which a masked key never learns (the sender's answer is the same
	// for both).
	if m.Reason == v1.QuarantineReason_QUARANTINE_REASON_JOIN_REFUSED && m.Details[detailCause] == tenant.JoinRefusedStudyAsReceived {
		m.Details[detailCause] = tenant.JoinRefusedStudyUnknown
	}
	if m.Reason == v1.QuarantineReason_QUARANTINE_REASON_DEFACE_FAILED && slices.Contains(maskedDefaceCauses[:], m.Details[detailCause]) {
		m.Details[detailCause] = causeNotAVolume
	}
}

// causeNotAVolume is the cause a masked key reads for maskedDefaceCauses.
// It is true of each, and no record holds it: the pipeline holds such a
// file for one of them.
const causeNotAVolume = string(deface.ReasonNotAVolume)

// maskedDefaceCauses are the causes of a deface_failed record that say what
// the held file's headers say it is: localizer its Image Type, and
// awaiting_series that it is a slice and no scout, or stands beside images
// of another modality. A masked key reads both as one cause, so neither
// tells it which.
var maskedDefaceCauses = [2]string{tenant.DefaceCauseLocalizer, tenant.DefaceCauseAwaiting}

// maskedFilter returns a listing's filter as a masked key reads the records
// (maskRecord): a filter by study_unknown also finds the join_refused
// records of cause study_as_received, which such a key reads as
// study_unknown; one by study_as_received finds none (none is false), as
// none reads so. So neither the records nor their count tells the key that
// the archive keeps a study as sent. The deface_failed records it reads as
// not_a_volume (maskedDefaceCauses) are found by that cause alone in the
// same way.
func maskedFilter(f tenant.QuarantineFilter) (tenant.QuarantineFilter, bool) {
	switch f.Cause {
	case causeNotAVolume:
		f.Cause, f.OrCause = maskedDefaceCauses[0], maskedDefaceCauses[1]
		return f, true
	case maskedDefaceCauses[0], maskedDefaceCauses[1]:
		return f, false
	}
	if f.Reason != "" && f.Reason != tenant.QuarantineJoinRefused {
		return f, true
	}
	switch f.Cause {
	case tenant.JoinRefusedStudyUnknown:
		f.OrCause = tenant.JoinRefusedStudyAsReceived
	case tenant.JoinRefusedStudyAsReceived:
		return f, false
	}
	return f, true
}

// headerWithoutValues returns a header in the DICOM JSON model (PS3.18
// F.2) with every attribute's value removed: each attribute keeps its "vr"
// and, for a sequence, its items, each stripped the same way; "Value",
// "InlineBinary" and "BulkDataURI" are dropped at every depth. The text is
// the server's own JSON, never a file's bytes: DICOM is read by the DICOM
// library before it. Members are written in the order of their tags, as
// the model orders them. A header that is not such JSON is an error, and
// the caller answers it as a header it cannot give.
func headerWithoutValues(text string) (string, error) {
	var ds map[string]map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &ds); err != nil {
		return "", err
	}
	b, err := json.Marshal(stripDataset(ds))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// stripDataset is headerWithoutValues for one data set. A member that does
// not read as the model writes it is left out, never kept as it is.
func stripDataset(ds map[string]map[string]json.RawMessage) map[string]any {
	out := make(map[string]any, len(ds))
	for tag, attr := range ds {
		a := map[string]any{}
		var vr string
		if raw, ok := attr["vr"]; ok && json.Unmarshal(raw, &vr) == nil {
			a["vr"] = vr
		}
		if raw, ok := attr["Value"]; ok && vr == "SQ" {
			var items []map[string]map[string]json.RawMessage
			if json.Unmarshal(raw, &items) == nil {
				stripped := make([]any, len(items))
				for i, it := range items {
					stripped[i] = stripDataset(it)
				}
				a["Value"] = stripped
			}
		}
		out[tag] = a
	}
	return out
}
