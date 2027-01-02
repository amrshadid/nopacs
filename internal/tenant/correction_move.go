// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/record"
)

// Moves is what the tenant's database answers of a move before it is made:
// a study filed under another patient, or a patient merged into another
// (record.KindMove). The move itself is a correction like the others
// (Corrections): PrepareCorrection with Kind record.KindMove, the target's
// study (a study's move) or patient (a merge), ToLabel the patient it
// goes under and Confirm the preview's token; the caller copies every
// object to its key under the new patient (CorrectionSeries' NewPath) and
// CommitCorrection publishes it.
//
// # What a move does
//
// Its publishing transaction files each study it moves under the
// destination patient at once: the study's row and the copies of the
// patient's label in its series, the keys of the instances whose revision is
// past the first, each series' manifest digest, the two patients' counts.
// A merge's emptied patient is hidden: its row leaves the catalog, and its
// label is held for arrivals until the merge ends; a lookup by its labels
// answers where the data is now (RelabeledTo). It writes an
// EventCatalogChanged and an EventStudyMoved (or EventPatientMerged).
// Its purge removes the old tree, as a relabel's does.
//
// UndoCorrection takes a committed move back before its purge: every
// study filed under its patient again, the merged patient shown again,
// the manifests and metadata digests it had; the copies under the
// destination are the caller's to sweep (MarkSwept), as an abandoned
// relabel's are. An undo is refused while an active hold covers what it
// moved, and once anything changed in what it moved since its publish (an
// instance or a series arrived, another correction touched a series): the old
// tree would no longer be what the catalog names.
//
// # What a move refuses
//
// The prepare refuses (precondition, nothing written) a move whose token
// does not match the preview made now, a destination that is the source,
// a source or destination an active hold covers (HELD), a source or
// destination a correction not ended covers, a reception of the source
// not ended; and as a label conflict a study label the destination
// holds already, compared case folded (relabel it first). A study's
// move of its patient's last study is refused: that is a merge.
//
// While a move is committed an edit may be made of what it moved (the
// identity rewrite a move asks for is one): it is the one correction
// allowed to overlap a move not ended, and the move's undo is refused
// while it, or any later correction of its series, exists.
type Moves interface {
	// PreviewMove answers what a move of target (a patient, or a study
	// of it) under the patient labeled to would do, as the catalog holds it
	// now, and the token a move must carry (MoveConfirm): a digest of the
	// answer and of now. A target or destination the tenant does not hold
	// is NotFound.
	PreviewMove(ctx context.Context, target CorrectionTarget, to string, now time.Time) (MovePreview, error)
	// IdentityRewritten records that the identity rewrite a move asked
	// for (CorrectionPrepare.RewriteIdentity) was made, whatever became of
	// the edits it made: it is not made again. A correction that asked none
	// is left as it is; one that is not a move is a precondition failure.
	IdentityRewritten(ctx context.Context, id string) error
	// IdentityRefused records that the identity rewrite a move asked for
	// is refused for good, for one of the fixed phrases (IdentityRefusedProfile,
	// IdentityRefusedCharset, IdentityRefusedNoID, IdentityRefusedTooLarge,
	// IdentityRefusedUnreadable): the rewrite is owed no more, and the phrase is answered with the correction. Any other
	// phrase is Invalid; a correction that is not a move is a precondition
	// failure.
	IdentityRefused(ctx context.Context, id, why string) error
	// OwedIdentityRewrites lists, in id order after the id given, up to
	// limit committed moves whose identity rewrite is asked and not yet
	// made: what the pass tries again.
	OwedIdentityRewrites(ctx context.Context, after string, limit int) ([]Correction, error)
	// IdentityEdit answers the latest edit made for the move's identity
	// rewrite (CorrectionPrepare.IdentityMove) of the study and series given
	// (the series empty for an edit of the whole study), in any state, and
	// false when none was made. It is found by the move's id and the labels,
	// by an index, never by reading the tenant's other corrections; an edit
	// made for another move is never answered.
	IdentityEdit(ctx context.Context, move, study, series string) (Correction, bool, error)
}

// The fixed phrases a refused identity rewrite is recorded with: never a
// value of the data.
const (
	// IdentityRefusedProfile is a rewrite whose new revisions the
	// profile's hold or its de-identification check refused.
	IdentityRefusedProfile = "the profile or the de-identification check refused the rewritten files"
	// IdentityRefusedCharset is a rewrite of files whose character set
	// would not be kept.
	IdentityRefusedCharset = "a file's character set would not be kept"
	// IdentityRefusedNoID is a rewrite whose destination's files hold no
	// Patient ID to give.
	IdentityRefusedNoID = "the destination's files hold no Patient ID"
	// IdentityRefusedTooLarge is a rewrite of a series that holds more
	// instances than one edit changes (MaxEditInstances); a study of
	// several series is rewritten a series at a time.
	IdentityRefusedTooLarge = "a series holds more instances than one edit changes"
	// IdentityRefusedUnreadable is a rewrite for which a file's header had
	// to be read, its line of the metadata keeping no data set for its
	// length, and the file gives none (missing, damaged, its header past the
	// bound, or held in a tier that cannot be read at once).
	IdentityRefusedUnreadable = "a file's header cannot be read for the patient's identity"
)

// MovePreview is what a move would do.
type MovePreview struct {
	// Target is what moves: a patient (a merge) or a study of it; To the
	// label of the patient it goes under.
	Target CorrectionTarget
	To     string
	// Counts are what moves: its studies, series, instances and bytes.
	Counts CorrectionCounts
	// Studies are the labels of the studies that move, in order.
	Studies []string
	// Storages are the storages that hold any of it, by name; Replicas
	// their replicas, by primary then name: the copy reaches each.
	Storages []string
	Replicas []ReplicaCopy
	// Holds are the ids of the active holds that cover the target or the
	// destination, in order; a move is refused while any is.
	Holds []string
	// Clashes are the labels of the studies that move which the
	// destination holds already (case folded), archived or prepared and
	// waiting for its files; and, for a merge, those of the studies prepared
	// under the patient merged, still waiting, that the destination has, by
	// files arriving there too. In order; a move is refused while any is.
	Clashes []string
	// Series are the catalog's id and manifest SHA-256 of every series that
	// moves, and ToID the destination's id: what names the rows and their
	// content, so a token of one set never matches another with the same
	// labels and counts. In the digest only; never answered.
	Series []SeriesIdentity
	ToID   int64
	// Issued is when the preview was made; Confirm its token.
	Issued  time.Time
	Confirm string
}

// MoveConfirm returns the confirm token of a move's preview: the time it
// was issued, then a digest of everything the person saw, so a move
// carrying it moves what they saw. The digest's form is the move's own,
// so a delete's or an edit's token never confirms a move.
func MoveConfirm(p MovePreview) string {
	issued := strconv.FormatInt(p.Issued.UnixMicro(), 10)
	var b strings.Builder
	w := func(parts ...string) {
		for _, s := range parts {
			b.WriteString(strconv.Itoa(len(s)))
			b.WriteByte(':')
			b.WriteString(s)
		}
	}
	n := func(v int64) string { return strconv.FormatInt(v, 10) }
	t, c := p.Target, p.Counts
	w("nopacs-move-preview-1", issued, t.Patient, t.Study, p.To, n(p.ToID), n(c.Studies), n(c.Series), n(c.Instances), n(c.Bytes))
	for _, list := range [][]string{p.Studies, p.Storages, p.Holds, p.Clashes} {
		w(n(int64(len(list))))
		w(list...)
	}
	w(n(int64(len(p.Replicas))))
	for _, r := range p.Replicas {
		w(r.Primary, r.Replica)
	}
	seriesList := slices.Clone(p.Series)
	slices.SortFunc(seriesList, func(a, b SeriesIdentity) int { return cmp.Compare(a.ID, b.ID) })
	w(n(int64(len(seriesList))))
	for _, s := range seriesList {
		w(n(s.ID), s.Manifest.String())
	}
	sum := sha256.Sum256([]byte(b.String()))
	return "c1." + issued + "." + hex.EncodeToString(sum[:])
}

// ValidateMove returns an Invalid error unless target and to can name a
// move: a patient, or a study of it, by valid labels, and another
// patient's valid label (case folded).
func ValidateMove(target CorrectionTarget, to string) error {
	if err := target.Validate(); err != nil {
		return err
	}
	if target.Series != "" || target.Instance != "" {
		return invalid("a move names a study, or a patient to merge")
	}
	if !label.Valid(to) {
		return invalid("a move's destination patient label passes the label rule")
	}
	if label.Fold(to) == label.Fold(target.Patient) {
		return invalid("the studies are already under this patient: name another one")
	}
	return nil
}

// The events of a move's publish and of its undo.
const (
	// EventStudyMoved is a study filed under another patient, or taken
	// back (StudyMoved).
	EventStudyMoved EventType = "study_moved"
	// EventPatientMerged is a patient merged into another, or taken back
	// (PatientMerged).
	EventPatientMerged EventType = "patient_merged"
)

// StudyMoved is a study's move published or undone, the contract's
// message of that name. It names labels and counts only.
type StudyMoved struct {
	// Correction is the move's id; State committed or undone.
	Correction string       `json:"correction"`
	State      record.State `json:"state"`
	// FromPatient and ToPatient are the patients' labels; StudyLabel the
	// study's.
	FromPatient string `json:"from_patient"`
	ToPatient   string `json:"to_patient"`
	StudyLabel  string `json:"study_label"`
	// FromPatientID, ToPatientID and StudyID are the patients' and the
	// study's ids (the study keeps its own), as the move recorded them
	// when it was prepared (Correction.TargetIDs and ToID).
	FromPatientID string `json:"from_patient_id,omitempty"`
	ToPatientID   string `json:"to_patient_id,omitempty"`
	StudyID       string `json:"study_id,omitempty"`
	// Series and Instances count what moved.
	Series    int64 `json:"series"`
	Instances int64 `json:"instances"`
}

// EventType implements EventPayload.
func (*StudyMoved) EventType() EventType { return EventStudyMoved }

// validate implements EventPayload.
func (p *StudyMoved) validate() error {
	if err := validateEventIDs(p.FromPatientID, p.StudyID, "", p.ToPatientID); err != nil {
		return err
	}
	if err := validateMoveEvent(p.Correction, p.State, p.FromPatient, p.ToPatient, p.Series, p.Instances); err != nil {
		return err
	}
	if !label.Valid(p.StudyLabel) {
		return invalid("a moved study's label passes the label rule")
	}
	return nil
}

// PatientMerged is a merge published or undone, the contract's message of
// that name. It names labels and counts only.
type PatientMerged struct {
	// Correction is the merge's id; State committed or undone.
	Correction string       `json:"correction"`
	State      record.State `json:"state"`
	// FromPatient is the patient merged; ToPatient the one it merged into.
	FromPatient string `json:"from_patient"`
	ToPatient   string `json:"to_patient"`
	// FromPatientID is the id of the patient merged, which then answers
	// MERGED; ToPatientID the id of the one it merged into, which the data
	// keeps; as the merge recorded them when it was prepared.
	FromPatientID string `json:"from_patient_id,omitempty"`
	ToPatientID   string `json:"to_patient_id,omitempty"`
	// Studies, Series and Instances count what moved.
	Studies   int64 `json:"studies"`
	Series    int64 `json:"series"`
	Instances int64 `json:"instances"`
}

// EventType implements EventPayload.
func (*PatientMerged) EventType() EventType { return EventPatientMerged }

// validate implements EventPayload.
func (p *PatientMerged) validate() error {
	if err := validateEventIDs(p.FromPatientID, "", "", p.ToPatientID); err != nil {
		return err
	}
	if p.Studies < 0 {
		return invalid("a merge's counts are not negative")
	}
	return validateMoveEvent(p.Correction, p.State, p.FromPatient, p.ToPatient, p.Series, p.Instances)
}

// validateMoveEvent checks what both events of a move carry.
func validateMoveEvent(id string, state record.State, from, to string, seriesList, instances int64) error {
	if err := ValidateCorrectionID(id); err != nil {
		return err
	}
	if state != record.StateCommitted && state != record.StateUndone {
		return invalid("a move's event is of its publish or its undo")
	}
	if !label.Valid(from) || !label.Valid(to) {
		return invalid("a move's patient labels pass the label rule")
	}
	if seriesList < 0 || instances < 0 {
		return invalid("a move's counts are not negative")
	}
	return nil
}

// MoveEvent returns the event of a move c reaching its state (committed or
// undone) at the time given: StudyMoved for a study's move,
// PatientMerged for a merge.
func MoveEvent(c Correction, at time.Time) (EventRecord, error) {
	if c.Level == record.LevelStudy {
		return NewEvent(&StudyMoved{Correction: c.ID, State: c.State, FromPatient: c.Target.Patient, ToPatient: c.ToLabel,
			StudyLabel: c.Target.Study, Series: c.Counts.Series, Instances: c.Counts.Instances, FromPatientID: c.TargetIDs.Patient,
			ToPatientID: c.ToID, StudyID: c.TargetIDs.Study}, at)
	}
	return NewEvent(&PatientMerged{Correction: c.ID, State: c.State, FromPatient: c.Target.Patient, ToPatient: c.ToLabel,
		Studies: c.Counts.Studies, Series: c.Counts.Series, Instances: c.Counts.Instances, FromPatientID: c.TargetIDs.Patient,
		ToPatientID: c.ToID}, at)
}

// MovedPath returns p as a move from the patient labeled from to the one
// labeled to leaves it: the patient's label replaced, the study's and
// series' kept.
func MovedPath(p label.Path, to string) label.Path {
	p.Patient = to
	return p
}
