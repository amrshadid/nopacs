// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"errors"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/search"
)

// The bounds of the catalog's operations.
const (
	// MaxClaimBatch is the most instances one ClaimInstances claims.
	MaxClaimBatch = 1000
	// MaxSeriesCommit is the most instances one CommitSeries confirms. A series
	// with more is committed in several calls, each its own transaction,
	// so no transaction holds the writer for long: on a database whose
	// event feed waits for the oldest open transaction, a long one stalls
	// every reader of the feed.
	MaxSeriesCommit = 1000
	// MaxSeriesLookup is the most series one CatalogLabels looks up.
	MaxSeriesLookup = 1000
	// MaxReceptionSeries is the most series ReceptionSeries returns, the
	// contract's 10000.
	MaxReceptionSeries = 10000
)

// ConfirmedInstance is one claimed instance, written to the storage and
// read back, that a reception confirms (CommitSeries).
type ConfirmedInstance struct {
	// SOPInstanceUID names the instance; this reception must claim it.
	SOPInstanceUID string
	// Key is where the file is on the storage, a key of the layout
	// (package layout) for this series' labels and this UID.
	Key string
	// Offset and Length are where the instance is inside the object at
	// Key: 0 and its size while each instance is one object.
	Offset, Length int64
	// Size is the file's size in bytes.
	Size int64
	// ArchivedSHA256 is the checksum of what was written and read back.
	ArchivedSHA256 SHA256
	// CRC32 is the CRC-32 of the same bytes, computed in the pass that read
	// them back; unknown when the committer did not read them (it is
	// then filled later, FillInstanceCRC32).
	CRC32 CRC32
	// Profile is the profile version that de-identified the file, which
	// the tenant must have; the zero ref for a file archived as received.
	Profile ProfileRef
	// PixelRiskAccepted says the file's image was at risk of burned-in text
	// and a pixel rule of Profile accepted it as it is; only with Profile.
	PixelRiskAccepted bool
	// KeptUIDs is how many UIDs the file kept as the archive gave them, for
	// a file joined to its archived study (Receiver.JoinArchived): at least
	// its Study Instance UID, so 0 is a file that joined nothing. The
	// reception counts it (Reception.Joined); only with Profile.
	KeptUIDs int
	// Search is what the instance search table holds of the instance, read
	// from its line of the series' metadata file written with this commit
	// (search.ExtractInstanceJSON). The commit writes it with the instance's
	// catalog row; the zero row gives the row the catalog's columns only, as
	// a line that keeps no data set does.
	Search search.InstanceRow
}

// SeriesCommit is the catalog rows of one series, or of a part of one, that a
// reception writes in one transaction, with the confirmation of the
// instances it archived into the series.
type SeriesCommit struct {
	// ReceptionID names the reception confirming.
	ReceptionID string
	// StudyUID and SeriesUID are the study's and the series', as
	// received.
	StudyUID, SeriesUID string
	// PatientLabel, StudyLabel and SeriesLabel are the labels. Those of a
	// study or series that exists are its own, found with CatalogLabels
	// before any naming rule runs; others are refused.
	PatientLabel, StudyLabel, SeriesLabel string
	// IDs are the ids of the series, its study and its patient as the
	// series' metadata file written with this commit names them: each row
	// the commit makes takes its id, and a row it meets must hold it, or
	// the commit is refused with ErrCatalogIDsMoved and nothing written.
	// Zero gives each row the commit makes a new id, and checks none.
	IDs CatalogIDs
	// Storage names the storage the files are on: the study's own once
	// it has one.
	Storage string
	// ManifestSHA256 is the checksum of the series' manifest as written
	// with this commit; zero keeps the series'.
	ManifestSHA256 SHA256
	// SidecarSHA256 is the checksum of the series' metadata file as written
	// with that manifest, kept with it (CatalogSeries.SidecarSHA256); zero,
	// with a manifest given, keeps none, and the metadata file is then not
	// checked against a digest. Ignored when ManifestSHA256 is zero.
	SidecarSHA256 SHA256
	// Values are what the series' files say of it and of its study
	// (SeriesValues), read from one of them: a series or study made by this
	// commit takes them, and one already there fills only those it holds
	// empty.
	Values SeriesValues
	// Search is what the search table holds of the series, read from the
	// header of the commit's instance with the lowest SOP Instance UID
	// (search.Extract). The commit writes it when the series has no row, or
	// has one read from a file with a higher UID; the zero Row leaves the
	// series' row as it is, and gives a series made by this commit a row with
	// no values.
	Search search.Row
	// Instances are the instances confirmed, at most MaxSeriesCommit.
	Instances []ConfirmedInstance
	// Notes are the rejection notes among Instances (RejectionNote): each
	// is recorded (Rejections) in the commit's transaction when the commit
	// confirms its instance, with its event, so a note and its rejection
	// are archived together or not at all.
	Notes []RejectionNote
	// Defacing, when not nil, is what defacing did to the series, kept in
	// the commit's transaction in place of what the series had (a later
	// part of it defaced again); nil leaves the series' record as it is.
	Defacing *SeriesDefacing
	// Identity is the patient identity the files were de-identified by, zero
	// for files archived as received.
	Identity CommitIdentity
	// At is when the commit is made.
	At time.Time
	// Fence, when not nil, is the lease of the worker committing: the
	// commit is made only while it holds.
	Fence *WorkFence
}

// Validate returns an Invalid error unless the commit is well formed: every
// key is the layout's key of this series and its instance's UID.
func (c SeriesCommit) Validate() error {
	if err := master.ValidateID("reception id", c.ReceptionID); err != nil {
		return err
	}
	if err := validateUID("Study Instance UID", c.StudyUID); err != nil {
		return err
	}
	if err := validateUID("Series Instance UID", c.SeriesUID); err != nil {
		return err
	}
	path := label.Path{Patient: c.PatientLabel, Study: c.StudyLabel, Series: c.SeriesLabel}
	if err := path.Check(); err != nil {
		return fault.Wrap(fault.Invalid, err, "a series' labels are valid labels: "+err.Error())
	}
	if err := ValidateName("storage", c.Storage); err != nil {
		return err
	}
	if err := c.IDs.Validate(); err != nil {
		return err
	}
	if err := c.Values.Validate(); err != nil {
		return err
	}
	if err := c.Identity.Validate(c.StudyUID); err != nil {
		return err
	}
	if len(c.Instances) == 0 {
		return invalid("a commit confirms at least one instance: a series is made with what it holds")
	}
	if len(c.Instances) > MaxSeriesCommit {
		return invalid("at most " + strconv.Itoa(MaxSeriesCommit) + " instances are confirmed in one commit")
	}
	seen := make(map[string]bool, len(c.Instances))
	for _, in := range c.Instances {
		if err := validateUID("SOP Instance UID", in.SOPInstanceUID); err != nil {
			return err
		}
		if seen[in.SOPInstanceUID] {
			return invalid("a commit confirms an instance once")
		}
		if !in.Profile.IsZero() {
			if err := in.Profile.Validate(); err != nil {
				return err
			}
		} else if in.PixelRiskAccepted {
			return invalid("an instance records an accepted pixel risk only with the profile version that accepted it")
		} else if in.KeptUIDs != 0 {
			return invalid("an instance keeps the archive's UIDs only with the profile version that de-identified it")
		}
		if in.KeptUIDs < 0 || in.KeptUIDs > MaxArchivedLookup {
			return invalid("an instance keeps between none and the bound of a look-up of archived UIDs")
		}
		seen[in.SOPInstanceUID] = true
		k, err := layout.Parse(in.Key)
		if err != nil || k.Kind != layout.Instance || k.Path != path || k.SOPInstanceUID != in.SOPInstanceUID {
			return invalid("an instance's key is the layout's key of its series and its SOP Instance UID")
		}
		if in.Size < 0 || in.Offset < 0 || in.Length < 0 {
			return invalid("an instance's size, offset and length are not negative")
		}
		if in.ArchivedSHA256.IsZero() {
			return invalid("a confirmed instance has its archived checksum")
		}
	}
	for _, n := range c.Notes {
		if err := n.Validate(); err != nil {
			return err
		}
		if !seen[n.SOPInstanceUID] {
			return invalid("a rejection note is one of the instances its commit confirms")
		}
	}
	if c.Defacing != nil {
		if err := c.Defacing.Validate(); err != nil {
			return err
		}
	}
	if err := master.ValidateTime("commit time", c.At); err != nil {
		return err
	}
	if c.Fence != nil {
		return c.Fence.Validate()
	}
	return nil
}

// Series is a series of the catalog as a commit leaves it.
type Series struct {
	// PatientLabel, StudyLabel and Label place it.
	PatientLabel, StudyLabel, Label string
	// StudyUID and SeriesUID are its study's and its own, as received.
	StudyUID, SeriesUID string
	// Storage is its study's storage.
	Storage string
	// Instances and Bytes count the instances held in it.
	Instances, Bytes int64
	// ManifestSHA256 is the checksum of its manifest as last written.
	ManifestSHA256 SHA256
}

// CatalogLabels are the labels the catalog already gives a study and its
// series, which a reception uses before any naming rule runs, so a later
// arrival lands beside the first.
type CatalogLabels struct {
	// Study is the Study Instance UID's study, nil when the catalog has none.
	Study *StudyLabels
	// Series maps the Series Instance UID of each series looked up that the
	// catalog holds to its label; a series it does not hold is absent.
	Series map[string]string
}

// StudyLabels are a study's labels and storage.
type StudyLabels struct {
	PatientLabel, StudyLabel, Storage string
	// Route is what the routing chose for the study, as the reception
	// whose commit made it kept it (Reception.Route): every later arrival
	// of the study goes by it. Zero for a study made before routing,
	// or by a reception that chose nothing of its own.
	Route ReceptionRoute
}

// CatalogCounts are the catalog's running totals, kept in the transaction
// of every commit, so they equal a count over the catalog after each.
type CatalogCounts struct {
	Patients, Studies, Series, Instances int64
}

// ReceptionSeries is one series a reception archived files into, with the
// instances it confirmed there.
type ReceptionSeries struct {
	// Label is the series' label; SeriesUID its Series Instance UID.
	Label, SeriesUID string
	// Instances and Bytes count what this reception confirmed in it.
	Instances, Bytes int64
}

// The faults of a label conflict, the words a quarantine record's details
// carry under "fault" for QuarantineLabelConflict.
const (
	// FaultHeldByAnotherStudy is a study label held by another study
	// in the same patient.
	FaultHeldByAnotherStudy = "held_by_another_study"
	// FaultTwoPatientsForOneStudy is a study whose files gave a patient
	// label other than its study's.
	FaultTwoPatientsForOneStudy = "two_patients_for_one_study"
	// FaultHeldByAnotherSeries is a series label held by another series in the
	// same study.
	FaultHeldByAnotherSeries = "held_by_another_series"
	// FaultCaseCollision is a label that differs from a label held at the
	// same level only in the case of its letters, which a file system that
	// ignores case would make one directory (label.Fold).
	FaultCaseCollision = "case_collision"
)

// LabelConflict is why a commit's labels are refused: the level ("patient",
// "study" or "series") and the fault, from the constants above. It is in the
// chain of a Conflict, for the quarantine record the caller makes.
type LabelConflict struct {
	Label, Fault string
	// Correction is the correction that holds the label, for
	// FaultHeldByCorrection; empty otherwise.
	Correction string
}

// Error returns the level and the fault, never a label.
func (e *LabelConflict) Error() string {
	return "the " + e.Label + " label conflicts: " + e.Fault
}

// LabelConflictError returns the Conflict of a label conflict.
func LabelConflictError(level, faultWord string) error {
	return fault.Wrap(fault.Conflict, &LabelConflict{Label: level, Fault: faultWord},
		"the "+level+"'s label conflicts with one the tenant already has ("+faultWord+")")
}

// ErrSeriesElsewhere is in the chain of a commit whose series belongs to a
// series of another study: a Series Instance UID is one series in a tenant.
var ErrSeriesElsewhere = errors.New("the series belongs to a series of another study")

// ValidateSeriesLookup returns an Invalid error unless the arguments of
// CatalogLabels are well formed.
func ValidateSeriesLookup(studyUID string, seriesUIDs []string) error {
	if err := validateUID("Study Instance UID", studyUID); err != nil {
		return err
	}
	if len(seriesUIDs) > MaxSeriesLookup {
		return invalid("at most " + strconv.Itoa(MaxSeriesLookup) + " series are looked up at once")
	}
	for _, s := range seriesUIDs {
		if err := validateUID("Series Instance UID", s); err != nil {
			return err
		}
	}
	return nil
}
