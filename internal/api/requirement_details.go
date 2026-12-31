// SPDX-License-Identifier: Apache-2.0

package api

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The keys of the details of the correction methods' entries.
const (
	// detailValidateOnly says whether a delete asked for a preview only.
	detailValidateOnly = "validate_only"
	// detailToLabel is the new label a relabel names.
	detailToLabel = "to_label"
	// detailMembers is how many (instance, revision) pairs a resolve asks
	// about; never the instance ids, which hold UIDs as received.
	detailMembers = "members"
	// detailAbandonPurges says whether a replica's detach abandons the
	// purges that still count it.
	detailAbandonPurges = "abandon_purges"
	// detailOverrideRetention says whether a delete overrides a retention
	// rule's keep_at_least; the reason is the handler's to record.
	detailOverrideRetention = "override_retention"
	// detailSkipVerification says whether a switch passes over the checks
	// of its replica; the reason is the handler's to record.
	detailSkipVerification = "skip_verification"
	// detailFindings is how many scrub findings a repair names, or "all";
	// never their ids.
	detailFindings = "findings"
)

// The keys of the details of the profile methods' entries.
const (
	// detailVersion is the version a request names.
	detailVersion = "version"
	// detailFromVersion and detailToVersion are the versions a comparison
	// names; detailToName the other profile it names, when it names one.
	detailFromVersion = "from_version"
	detailToVersion   = "to_version"
	detailToName      = "to_name"
)

// profileOrEmpty is profileObject that leaves an empty name empty.
func profileOrEmpty(name string) string {
	if name == "" {
		return ""
	}
	return profileObject(name)
}

// trialObject returns the profile a trial run, an explanation or a check
// names, as an audit entry's object: "name@version" ("name@latest" for
// version 0) when the name passes the name rule, "document" for an unsaved
// document (whose checksum the handler adds), "invalid" otherwise.
func trialObject(p *v1.TrialProfile) string {
	switch k := p.GetKind().(type) {
	case *v1.TrialProfile_Version:
		name, version := k.Version.GetName(), k.Version.GetVersion()
		if !profile.ValidName(name) || version < 0 {
			return invalidValue
		}
		if version == 0 {
			return name + "@latest"
		}
		return name + "@" + strconv.Itoa(int(version))
	case *v1.TrialProfile_Document:
		return "document"
	}
	return invalidValue
}

// profileObject returns a profile's name as an audit entry's object: as
// given when it passes the name rule, and "invalid" otherwise.
func profileObject(name string) string {
	if profile.ValidName(name) {
		return name
	}
	return invalidValue
}

// The keys of the details the reading methods put in audit entries.
const (
	detailLabelPrefix       = "label_prefix"
	detailOrder             = "order"
	detailStudyDateStart    = "study_date_start"
	detailStudyDateEnd      = "study_date_end"
	detailChangedSince      = "changed_since"
	detailModality          = "modality"
	detailWithoutDefacing   = "without_defacing_record"
	detailDescriptionPrefix = "series_description_prefix"
	detailInstance          = "instance"
	detailStartAfter        = "start_after"
	detailAnnounceOnly      = "announce_only"
	detailRanged            = "range"
	detailWindow            = "window"
)

// The labels a stable id stood for when the request was answered, in the
// entry of a read that named its row by id. The object stays the id, which
// names no patient or study by itself, and the DICOM export of the entry
// names both (PS3.15 A.5.3.6). Two details rather than one path: a label is
// as long as 128, and two joined would pass a detail's bound.
const (
	detailPatientLabel = "patient_label"
	detailStudyLabel   = "study_label"
)

// namedByID returns the facts of an entry of a request that named its row by
// id: the request's details and the labels of path, the patient's and, when
// the path has one, the study's. For a request that named labels it is zero,
// which leaves the entry as the check made it, its object the labels.
func namedByID(id string, details map[string]string, path label.Path) access.Facts {
	if id == "" {
		return access.Facts{}
	}
	named := map[string]string{detailPatientLabel: path.Patient}
	if path.Study != "" {
		named[detailStudyLabel] = path.Study
	}
	return access.Facts{Details: withDetails(details, named)}
}

// invalidValue is what an audit entry records in place of a value the
// request gave that does not pass its rule: the entry still says the
// field was given, and nothing malformed, of any length or content,
// reaches the log.
const invalidValue = "invalid"

// idOr returns the labels written by labelPath, or, for a request that
// names its row by a stable id instead, the first id given, as an audit
// entry's object; an id that is not one is written as invalidValue.
func idOr(path string, ids ...string) string {
	if path != "" {
		return path
	}
	for _, id := range ids {
		if id == "" {
			continue
		}
		if tenant.ValidateCatalogID("", id) != nil {
			return invalidValue
		}
		return id
	}
	return ""
}

// labelPath returns the path of labels a request names, "<patient>",
// "<patient>/<study>" or "<patient>/<study>/<series>", as an audit
// entry's object writes it: the labels given from the top, up to the first
// empty one, so a level named without the one above it (which the handler
// refuses as invalid) is not recorded as if it were placed. A label that
// does not pass the label rule is written "invalid": what a caller sent
// that is not a label can be anything, a patient's name included. Three
// valid labels fit an entry's field, which holds 256 bytes, only up to
// about 84 bytes each, so the path is clipped.
func labelPath(labels ...string) string {
	var parts []string
	for _, l := range labels {
		if l == "" {
			break
		}
		if label.Check(l) != nil {
			l = invalidValue
		}
		parts = append(parts, l)
	}
	return clip(strings.Join(parts, "/"), master.MaxAuditFieldLength-8)
}

// labelPrefix returns a label prefix as an audit entry records it: as
// given when it is a label or the start of one, and "invalid" otherwise. A
// start of a label may end where a whole label may not (in a "."), or be
// a name reserved on Windows that a longer label is not, so a prefix
// passes when it, or it with one more character that is valid anywhere
// in a label, passes the label rule.
func labelPrefix(p string) string {
	if label.Check(p) == nil || label.Check(p+"_") == nil {
		return p
	}
	return invalidValue
}

// studyDate returns a study date bound as an audit entry records it: as
// given when it has the form of a DICOM date, "YYYYMMDD", and "invalid"
// otherwise.
func studyDate(s string) string {
	if len(s) != 8 || strings.Trim(s, "0123456789") != "" {
		return invalidValue
	}
	return s
}

// modality returns a Modality filter as an audit entry records it: as
// given when it is a value of the CS value representation (PS3.5 6.2), 1
// to 16 of A-Z, 0-9, space and "_", and "invalid" otherwise.
func modality(s string) string {
	if s == "" || len(s) > 16 || strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 _") != "" {
		return invalidValue
	}
	return s
}

// receiverName returns a receiver filter as an audit entry records it: as
// given when it follows the rule of a receiver's name, and "invalid"
// otherwise.
func receiverName(s string) string {
	if master.ValidateTenantName(s) != nil {
		return invalidValue
	}
	return s
}

// catalogFilterDetails returns the details every catalog listing records:
// its label prefix and its order, when given.
func catalogFilterDetails(prefix string, order v1.CatalogOrder) map[string]string {
	d := map[string]string{}
	if prefix != "" {
		d[detailLabelPrefix] = labelPrefix(prefix)
	}
	if order != v1.CatalogOrder_CATALOG_ORDER_UNSPECIFIED {
		d[detailOrder] = clip(order.String(), 64)
	}
	return d
}

// studyFilterDetails returns the filters of a listing of studies, as
// its entry's details record them (catalog.proto, ListStudies).
func studyFilterDetails(r *v1.ListStudiesRequest) map[string]string {
	d := catalogFilterDetails(r.GetLabelPrefix(), r.GetOrder())
	if r.GetStudyDateStart() != "" {
		d[detailStudyDateStart] = studyDate(r.GetStudyDateStart())
	}
	if r.GetStudyDateEnd() != "" {
		d[detailStudyDateEnd] = studyDate(r.GetStudyDateEnd())
	}
	if r.GetModality() != "" {
		d[detailModality] = modality(r.GetModality())
	}
	if r.GetReceiver() != "" {
		d[detailReceiver] = receiverName(r.GetReceiver())
	}
	timeDetails(d, r.GetStartTime().AsTime(), r.GetStartTime() != nil, r.GetEndTime().AsTime(), r.GetEndTime() != nil)
	if r.GetChangedSince() != nil {
		d[detailChangedSince] = r.GetChangedSince().AsTime().UTC().Format(time.RFC3339Nano)
	}
	return d
}

// seriesFilterDetails returns the filters of a listing of series, as its
// entry's details record them (catalog.proto, ListSeries). A series
// description is recorded only as present: it is text the sender wrote,
// which can hold anything, a name included.
func seriesFilterDetails(r *v1.ListSeriesRequest) map[string]string {
	d := catalogFilterDetails(r.GetLabelPrefix(), r.GetOrder())
	if r.GetModality() != "" {
		d[detailModality] = modality(r.GetModality())
	}
	if r.GetSeriesDescriptionPrefix() != "" {
		d[detailDescriptionPrefix] = presentValue
	}
	if r.GetReceiver() != "" {
		d[detailReceiver] = receiverName(r.GetReceiver())
	}
	if r.GetWithoutDefacingRecord() {
		d[detailWithoutDefacing] = strconv.FormatBool(true)
	}
	timeDetails(d, r.GetStartTime().AsTime(), r.GetStartTime() != nil, r.GetEndTime().AsTime(), r.GetEndTime() != nil)
	return d
}

// readFilesDetails returns the details of the entry a stream of files
// opens with (data.proto, ReadFiles): whether an instance and a position
// to resume from were given, never which, since an instance id is an
// identifier as received in this version; and whether only the
// announcements were asked for.
func readFilesDetails(r *v1.ReadFilesRequest) map[string]string {
	d := map[string]string{detailAnnounceOnly: strconv.FormatBool(r.GetAnnounceOnly())}
	if r.GetInstanceId() != "" {
		d[detailInstance] = presentValue
	}
	if r.GetStartAfter() != nil {
		d[detailStartAfter] = presentValue
	}
	return d
}

// builtinSettings is the list of settings the binary ships, which the
// table reads a setting's kind from: the table has no other list, and the
// handlers check the kind again against theirs (settingsService).
var builtinSettings = settings.MustBuiltin()

// settingChange returns the requirement of a change of the setting named
// name on scope: admin on the scope, except for a setting a tenant's value
// of which the installation's admin alone sets, which needs admin on the
// installation whatever the scope (settings.proto, SetSetting).
func settingChange(name string, scope *v1.Scope) access.Requirement {
	if def, ok := builtinSettings.Lookup(name); ok && def.TenantSetByInstallation {
		return installationAdmin
	}
	return onScope(scope, master.RoleAdmin)
}

// settingFacts returns the audit facts of a request about one setting.
func settingFacts(name string, scope *v1.Scope) access.Request {
	return access.Request{Object: name, Details: map[string]string{detailScope: scopeDetail(scope)}}
}

// auditFilterDetails returns the filters of a listing of the audit log, as
// its entry's details record them (audit.proto, ListAuditEntries).
func auditFilterDetails(r *v1.ListAuditEntriesRequest) map[string]string {
	d := map[string]string{detailScope: scopeDetail(r.GetScope())}
	if r.GetKeyId() != "" {
		d[detailKeyID] = master.KeyObject(r.GetKeyId())
	}
	if o, ok := masterOutcome(r.GetOutcome()); ok && o != "" {
		d[detailOutcome] = string(o)
	}
	if r.GetStartTime() != nil {
		d[detailStart] = r.GetStartTime().AsTime().UTC().Format(time.RFC3339Nano)
	}
	if r.GetEndTime() != nil {
		d[detailEnd] = r.GetEndTime().AsTime().UTC().Format(time.RFC3339Nano)
	}
	if r.GetExcludeReads() {
		d[detailExcludeReads] = "true"
	}
	if r.GetRequestId() != "" {
		d[detailRequestID] = clip(r.GetRequestId(), 64)
	}
	if r.GetObjectPrefix() != "" {
		// Labels of the archive, which a log may carry; one that is not
		// valid is recorded only as such.
		p := r.GetObjectPrefix()
		if auditObjectPrefix("", p) != nil {
			p = invalidValue
		}
		d[detailObjectPrefix] = p
	}
	if r.GetMethod() != "" {
		m, err := auditMethod("", r.GetMethod())
		if err != nil {
			m = invalidValue
		}
		d[detailMethod] = clip(m, 128)
	}
	return d
}

// attributeObject returns the attribute a forward lookup names as an audit
// entry's object: its tag in eight digits when it names a standard
// element, "invalid" otherwise. The value is never an object.
func attributeObject(attr string) string {
	t, _, err := codeAttribute(attr)
	if err != nil {
		return invalidValue
	}
	return fmt.Sprintf("%08X", t)
}

// webhookReader is the requirement of reading webhooks of the tenant named
// name: reader on that tenant; for the installation's (no tenant), admin on
// the installation, since they deliver the changes of every key and grant.
func webhookReader(name string) access.Requirement {
	if name == "" {
		return installationAdmin
	}
	return onTenantNamed(name, master.RoleReader)
}
