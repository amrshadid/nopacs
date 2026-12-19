// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
)

// The bounds of a dataset snapshot.
const (
	// MaxDatasetMembers is the most instances one snapshot may ever hold,
	// whatever the tenant's dataset.members says: a download package of it
	// holds no more.
	MaxDatasetMembers = MaxPackageMembers
	// MaxDatasetUIDs is the most UIDs one snapshot is made from: as many as a
	// request of the API holds in its 4 MiB, each of 64 characters, the
	// longest a UID may be (PS3.5 9.1), in JSON too.
	MaxDatasetUIDs = 60_000
	// MaxDatasetDescription is the longest description, in bytes.
	MaxDatasetDescription = 256
)

// NewDataset is a dataset snapshot as its maker asks for it: which instances,
// and the bounds it is held to. The members themselves are read by the port,
// in the transaction that stores them.
type NewDataset struct {
	// ID names the snapshot, made by the caller (master.ValidateID).
	ID string
	// By is the id of the key that makes it, empty for the local operator.
	By string
	// Masked says a masked key makes it: only instances de-identified by a
	// profile, in a series that holds none archived as received, are members.
	Masked bool
	// Description says in a person's words what the snapshot is for.
	Description string
	// UIDs are Study, Series and SOP Instance UIDs as archived; each adds the
	// instances it names. A UID the tenant holds nothing under refuses the
	// snapshot.
	UIDs []string
	// Level and Condition are a search, resolved for Level (query.Registry),
	// whose rows' instances are members. Level is empty for no search.
	Level     query.Level
	Condition query.Node
	// MaxMembers bounds the instances; MaxDatasets the snapshots the tenant
	// holds once this one is made, counted in the transaction that makes it.
	MaxMembers, MaxDatasets int64
	// Now answers the time. It is asked once before the transaction, for the
	// count that only refuses, and once in it, as soon as what the transaction
	// reads of the catalog is fixed, so the time recorded is the moment the
	// members were those of the catalog however long the change waited for its
	// turn. It is asked again when the transaction is run again.
	Now func() time.Time
}

// Dataset is a dataset snapshot as the tenant keeps it: the list, never
// changed once made, of the instances a search or a list of UIDs named at one
// moment, with the bytes of each by SHA-256. It holds no file and keeps none:
// a delete or a purge of a member goes on as if the snapshot did not exist.
type Dataset struct {
	// ID, By, Masked and Description are what NewDataset gave.
	ID, By      string
	Masked      bool
	Description string
	// Created is the moment whose catalog the members are.
	Created time.Time
	// Members is how many instances it holds and Bytes the sum of their
	// sizes.
	Members, Bytes int64
	// Digest is the SHA-256 of the members' lines (DatasetMember.Line) in
	// order, so anyone who holds the lines checks them without the archive.
	Digest SHA256
}

// DatasetMember is one instance of a snapshot, as it was at its moment. It
// names the patient by the stable id of the archive and not by a label: a
// label may be changed because it named a person, and a snapshot that kept it
// would bring it back.
type DatasetMember struct {
	// Ord is the member's place, from 0, in ascending byte order of the SOP
	// Instance UIDs.
	Ord int
	// SOPInstanceUID, SeriesUID and StudyUID are the UIDs as archived.
	SOPInstanceUID, SeriesUID, StudyUID string
	// PatientID is the stable id of the patient (CatalogPatient.ID).
	PatientID string
	// Revision is the revision the archive served.
	Revision int
	// SHA256 and Size are the checksum and length of its bytes as archived.
	SHA256 SHA256
	Size   int64
	// Profile is the profile version that de-identified it, zero for an
	// instance archived as received.
	Profile ProfileRef
}

// Line writes the member as one line of the snapshot's list, its fields
// separated by a tab and ended by a line feed: the SHA-256 in lowercase
// hexadecimal, the size, the SOP Instance UID, the revision, the Series and
// Study Instance UIDs, the patient's id, and the profile version as
// name@version or "-". The lines of every member in order are what
// Dataset.Digest is of, so this form never changes. A value withheld from a
// reader, which no stored member lacks, is written "-" too.
func (m DatasetMember) Line() string {
	var sum, profile string
	if !m.SHA256.IsZero() {
		sum = m.SHA256.String()
	}
	if !m.Profile.IsZero() {
		profile = m.Profile.String()
	}
	return DatasetLine(sum, m.Size, m.SOPInstanceUID, m.Revision, m.SeriesUID, m.StudyUID, m.PatientID, profile)
}

// DatasetLine writes a member's line (DatasetMember.Line) from its values as
// an answer of the API gives them, "" for one that is absent or withheld. The
// size of a member whose checksum is withheld is withheld with it.
func DatasetLine(sha256 string, size int64, sop string, revision int, series, study, patient, profile string) string {
	bytes := ""
	if sha256 != "" {
		bytes = strconv.FormatInt(size, 10)
	}
	fields := []string{sha256, bytes, sop, strconv.Itoa(revision), series, study, patient, profile}
	for i, f := range fields {
		if f == "" {
			fields[i] = "-"
		}
	}
	return strings.Join(fields, "\t") + "\n"
}

// DatasetEntry returns the audit entry of a snapshot made, with how many
// members it holds, which only the transaction that makes it knows.
func DatasetEntry(e master.AuditEntry, members int64) master.AuditEntry {
	details := maps.Clone(e.Details)
	if details == nil {
		details = map[string]string{}
	}
	details["members"] = strconv.FormatInt(members, 10)
	e.Details = details
	return e
}

// DatasetMemberState is what became of a member since its snapshot.
type DatasetMemberState string

// The states of a member as the catalog answers them. Whether the bytes of a
// current one can be read at once is its storage's to say, not the catalog's.
const (
	// DatasetCurrent says the tenant serves the bytes the snapshot names.
	DatasetCurrent DatasetMemberState = "current"
	// DatasetSuperseded says the tenant serves other bytes under the UID: a
	// replace or an edit made another revision.
	DatasetSuperseded DatasetMemberState = "superseded"
	// DatasetWithdrawn says the tenant serves nothing under the UID.
	DatasetWithdrawn DatasetMemberState = "withdrawn"
)

// DatasetMemberNow is a member with what the catalog holds of it now.
type DatasetMemberNow struct {
	DatasetMember
	// State is what became of it.
	State DatasetMemberState
	// CurrentRevision is the revision served now, 0 for a withdrawn member.
	CurrentRevision int
	// Correction is the correction that replaced or deleted it, when the
	// tenant holds one.
	Correction string
	// Path holds the labels of its series now, empty for a withdrawn member.
	Path label.Path
	// NowSeriesUID and NowStudyUID are the UIDs of the series and the study
	// that hold it now.
	NowSeriesUID, NowStudyUID string
	// NowPatientID is the stable id of the patient that holds it now, another
	// once its study was moved or its patient merged.
	NowPatientID string
	// StudyAsReceived says its study now holds an instance archived as
	// received, whose values a masked key is not given.
	StudyAsReceived bool
	// Instance is the catalog's row of the instance served now: where its
	// bytes are. Zero for a withdrawn member.
	Instance SeriesInstance
}

// Datasets keeps a tenant's dataset snapshots. They are in the tenant's
// database and its backup, in no storage: a rebuild of the catalog leaves them
// as they are.
type Datasets interface {
	// CreateDataset reads the members d names and stores them with the
	// snapshot and the audit entry in one transaction that sees one state of
	// the catalog from its first read to its last, so the members are exactly
	// those of the moment recorded (Dataset.Created). A change that commits
	// meanwhile is wholly in or wholly out. More members than d.MaxMembers is
	// a Precondition failure saying how many there are, judged before the
	// transaction begins and again in it; as many snapshots as d.MaxDatasets
	// is a Precondition failure; a UID that names nothing is NotFound; no
	// member at all is Invalid. Nothing is stored unless it answers nil.
	CreateDataset(ctx context.Context, d NewDataset, audit master.AuditEntry) (Dataset, error)
	// Dataset returns the snapshot of the id; NotFound when there is none.
	Dataset(ctx context.Context, id string) (Dataset, error)
	// ListDatasets returns a page of the snapshots, newest first, and the
	// cursor of the next page, empty after the last.
	ListDatasets(ctx context.Context, page master.Page) ([]Dataset, string, error)
	// ListDatasetMembers returns a page of the members in order, each with
	// what the catalog holds of it at the moment of the page, and the cursor
	// of the next page. With masked, a member a masked key may not read now (a
	// withdrawn one, one archived as received, one whose series holds such an
	// instance) is left out in the query, so no page is short for it, and the
	// cursor names the last member answered and never its place, which would
	// count those left out.
	// NotFound when there is no such snapshot.
	ListDatasetMembers(ctx context.Context, id string, masked bool, page master.Page) ([]DatasetMemberNow, string, error)
	// DatasetWithheld reports whether the snapshot holds a member of which a
	// masked key may not read every value now: what its totals and its digest
	// are of would then be more than such a key is given.
	DatasetWithheld(ctx context.Context, id string) (bool, error)
	// DeleteDataset removes the snapshot and its members, with the audit
	// entry, in one transaction. It touches no instance. NotFound when there
	// is none.
	DeleteDataset(ctx context.Context, id string, audit master.AuditEntry) error
}

// ValidateDatasetID returns an Invalid error unless id can name a snapshot.
func ValidateDatasetID(id string) error { return master.ValidateID("dataset id", id) }

// ValidateNewDataset returns an Invalid error unless d can be made.
func ValidateNewDataset(d NewDataset) error {
	if err := ValidateDatasetID(d.ID); err != nil {
		return err
	}
	if d.By != "" && !validKeyID(d.By) {
		return invalid("a dataset snapshot's maker is a key's id, or none for the local operator")
	}
	if err := validatePackageText("dataset description", d.Description, 0, MaxDatasetDescription); err != nil {
		return err
	}
	if len(d.UIDs) == 0 && d.Level == "" {
		return invalid("a dataset snapshot is made from a search or from UIDs")
	}
	if len(d.UIDs) > MaxDatasetUIDs {
		return invalid("a dataset snapshot is made from at most " + strconv.Itoa(MaxDatasetUIDs) + " UIDs")
	}
	for _, u := range d.UIDs {
		if err := validateUID("dataset member", u); err != nil {
			return err
		}
	}
	if d.MaxMembers < 1 || d.MaxMembers > MaxDatasetMembers {
		return invalid("a dataset snapshot is bounded to 1 to " + strconv.Itoa(MaxDatasetMembers) + " instances")
	}
	if d.MaxDatasets < 1 {
		return invalid("a tenant's dataset snapshots are bounded to at least one")
	}
	if d.Now == nil {
		return fault.New(fault.Internal, "a dataset snapshot is made with a clock")
	}
	return nil
}

// DatasetTooLarge is the answer for a snapshot of n instances where at most
// limit are allowed.
func DatasetTooLarge(n, limit int64) error {
	return Precondition("the snapshot would hold " + strconv.FormatInt(n, 10) + " instances and the tenant's dataset.members allows " +
		strconv.FormatInt(limit, 10) + ": narrow it, make several, or ask the tenant's admin to raise the setting")
}

// DatasetsFull is the answer for a snapshot of a tenant that holds limit
// already.
func DatasetsFull(limit int64) error {
	return Precondition("the tenant holds " + strconv.FormatInt(limit, 10) +
		" dataset snapshots, the most its dataset.snapshots allows: delete one, or ask the tenant's admin to raise the setting")
}

// DatasetUIDsMissing is the answer for UIDs the tenant holds nothing under,
// or nothing the caller may read: the same words for both, so a masked key
// does not learn that an instance archived as received is there. first is the
// place, from 1, of the first of them in the list given: the UID itself may be
// a hospital's own, and the refusal is recorded in the tenant's log.
func DatasetUIDsMissing(missing, asked, first int) error {
	return fault.New(fault.NotFound, "the tenant holds nothing the caller may read under "+strconv.Itoa(missing)+" of the "+strconv.Itoa(asked)+
		" UIDs given, first under number "+strconv.Itoa(first)+" of the list: no snapshot was made")
}

// DatasetEmpty is the answer for a snapshot that would hold nothing.
func DatasetEmpty() error {
	return invalid("the snapshot would hold no instance: the search finds none the caller may read")
}

// DatasetNotFound is the answer for a snapshot the tenant does not hold.
func DatasetNotFound() error {
	return fault.New(fault.NotFound, "the tenant has no dataset snapshot with that id")
}

// DatasetTaken is the answer for an id the tenant already holds.
func DatasetTaken() error {
	return fault.New(fault.Conflict, "the tenant already has a dataset snapshot with that id")
}
