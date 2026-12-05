// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
)

// Scrubbing is what the tenant's database keeps for scrubs: the findings a
// scrub believed, and the marks on the instances whose bytes are missing or
// damaged. A scrub job itself is a job (Job, kind JobScrub), made with
// CreateJob and worked through JobWork like a deid job: a listing unit that
// queues one unit per series of its storage, then each series' unit, fenced by
// its attempt, its counts and tallies written by RecordJobProgress and
// EndJobSeries.
//
// # Findings
//
// A finding is one object of one storage found wrong in one way
// (ScrubFindingKind). At most one finding holds per object and kind: one
// found again by a later scrub is the same finding, seen again (LastJob,
// LastSeen), so the findings that hold are counted once whatever number of
// scrubs found them. A finding is recorded by the unit that found it, fenced
// by its lease, in one transaction with its job's tally "finding|<kind>"
// (counted once per job and finding, so a write sent again counts nothing
// twice), the tally "orphan_objects" for an orphan, the mark of its
// instance for a missing or damaged one, and an EventScrubFinding. A
// finding read good later is cleared by a unit of a later scrub, in one
// transaction with the job's tally "cleared", the removal of its instance's
// mark (when this finding made it), and its event; its row stays, with when
// and by which job.
//
// # Marks
//
// An instance is marked while a finding of kind missing or damaged holds of
// it. The catalog's reads of instances answer the mark (SeriesInstance.Damaged),
// so every reader of archived bytes fails it as data loss before its first
// byte, without reading the storage: a download, a read of files, a
// DICOMweb retrieve of an instance or a frame, a send. Nothing is deleted,
// moved or rewritten on a storage by any of this.
//
// # Keys
//
// A finding's key is the object's key on its storage, which holds a SOP
// Instance UID as received: the store keeps it in its own rows only, and no
// error, log or event carries it. A list's cursor holds a finding's id,
// never its key.
type Scrubbing interface {
	// RecordScrubFinding records what f says the unit of the fence found,
	// unless a finding of the same storage, key and kind holds already, in
	// which case it is seen again by the unit's job; it returns the finding
	// as it is after, and whether this call made it. The unit must be one of
	// a scrub job's (a precondition failure otherwise); a fence that no
	// longer holds is ErrLeaseLost. A finding of a kind that marks
	// (ScrubFindingKind.Marks) with an instance marks that instance, unless
	// another finding marks it already. f.ID is the id a new finding takes
	// (ScrubFindingID), unless a finding cleared already has that id (the
	// same job found the object wrong again after a later attempt read it
	// good): then it takes ScrubFindingIDAgain(f.ID, the fence), so a unit
	// never fails on an id its own job used.
	RecordScrubFinding(ctx context.Context, f ScrubFindingRecord) (ScrubFinding, bool, error)
	// RecordReadDamage records an instance's object that a read found, and a
	// second read of the whole object confirmed, not to be what was
	// archived (ReadDamageRecord): the same finding, mark and event a scrub
	// makes for it, under the job ReadFindingJob since no scrub's unit is
	// there to fence it, so a repair can mend it before the next scrub. It
	// returns the finding as it is after, and whether this call made it. A
	// finding of the object that holds already is returned as it stands and
	// nothing is written, however often the damaged object is read. Nothing
	// is recorded, and the answer is made false, for an instance the catalog
	// no longer holds at that key on that storage, for a storage that is a
	// replica (its damage is RecordReplicaDamage's), and for an object whose
	// finding of that kind was cleared after r.Since; a later scrub that reads
	// the object whole clears the finding as it clears its own.
	RecordReadDamage(ctx context.Context, r ReadDamageRecord) (ScrubFinding, bool, error)
	// ClearScrubFinding clears the finding of that id, which the unit of the
	// fence read good again, and removes the mark it made; it returns the
	// finding as it is after, and whether this call cleared it. A finding
	// cleared already is answered as it stands; one the tenant does not have
	// is NotFound; a unit not of a scrub job is a precondition failure.
	ClearScrubFinding(ctx context.Context, fence WorkFence, id string, now time.Time) (ScrubFinding, bool, error)
	// ClearObjectFindings clears, in one transaction, every finding of the
	// kinds given that holds of the object at key on storage, which the unit
	// of the fence read good (or, for a kind it no longer is, read as
	// something else), and removes the marks they made; it returns how many
	// it cleared. What a series' unit calls on an instance it reads whole
	// while the catalog answers it marked, so the mark goes with the read
	// that disproves it, whatever the unit's cursor and however many
	// findings the series has. A unit not of a scrub job is a precondition
	// failure.
	ClearObjectFindings(ctx context.Context, fence WorkFence, storage, key string, kinds []ScrubFindingKind, now time.Time) (int, error)
	// SeriesScrubFindings returns the findings that hold of the series at path
	// on storage and are about its files rather than its instances' bytes
	// (kinds that do not mark), at most MaxSeriesFindings, by key then kind,
	// after the key and kind given ("" for the first page): what a series'
	// unit reads, page by page, to clear those it reads good again at the
	// series' end. A finding of a kind that marks is cleared by the read of
	// its instance (ClearObjectFindings).
	SeriesScrubFindings(ctx context.Context, storage string, path label.Path, afterKey string, afterKind ScrubFindingKind) ([]ScrubFinding, error)
	// AddScrubTallies adds to the tallies of the scrub job whose unit holds
	// the fence (a job not taking progress any more adds nothing): for what
	// a listing unit finds, which rides on no instance's write. A unit not
	// of a scrub job is a precondition failure.
	AddScrubTallies(ctx context.Context, fence WorkFence, tallies map[string]int64) error
	// SetScrubTallies sets each tally named to the count given, in place of
	// what the job holds under that key, and removes a tally set to 0 (a tally
	// of zero is absent): for what a listing unit counts over its whole look,
	// so a unit given back and worked again, or one claimed again after its
	// lease was lost, counts the same things once and leaves the job with its
	// last look's numbers. A job not taking progress any more changes
	// nothing. A unit not of a scrub job is a precondition failure.
	SetScrubTallies(ctx context.Context, fence WorkFence, tallies map[string]int64) error
	// LastScrub returns the scrub job of the whole storage named, or of
	// every storage, made last, and whether there is one: the scrub a
	// scheduled one follows. A scrub of one series is never it, so a storage
	// whose reads ask for a series' scrub each interval is still scrubbed
	// whole on time.
	LastScrub(ctx context.Context, storage string) (Job, bool, error)
	// ListScrubFindings returns a page of the findings the filter keeps, by
	// storage, then key, then kind, then id.
	ListScrubFindings(ctx context.Context, filter ScrubFindingFilter, page master.Page) ([]ScrubFinding, string, error)
	// OpenScrubFindings counts the findings that hold, by kind; a kind
	// with none is absent.
	OpenScrubFindings(ctx context.Context) (map[ScrubFindingKind]int64, error)
	// DamagedInstances returns, of the SOP Instance UIDs given (at most
	// MaxDamageLookup), those marked, each with the id of the finding that
	// marked it.
	DamagedInstances(ctx context.Context, uids []string) (map[string]string, error)
	// VerificationRecorder records when each series was last read whole on
	// each storage, and VerificationSource answers it: the ground of a
	// storage's coverage.
	VerificationRecorder
	VerificationSource
}

// ReadFindingJob is the job id of a finding that a read recorded
// (RecordReadDamage) rather than a scrub's unit: it names no row of jobs.
const ReadFindingJob = "read"

// JobScrub is the kind of a scrub job (scrub.go).
const JobScrub JobKind = "scrub"

// ScrubWorkKind is the kind of every unit of work of the tenant's scrub
// jobs: one kind, since a scrub waits for no sender.
const ScrubWorkKind = "scrub-jobs"

// ScrubFindingKind is what a scrub found wrong with a stored object, the
// contract's ScrubFindingKind in lowercase without its prefix.
type ScrubFindingKind string

// The kinds.
const (
	// FindingMissing is an object the catalog and the manifest name that
	// the storage does not hold.
	FindingMissing ScrubFindingKind = "missing"
	// FindingOrphan is an object under the tenant's keys that no series, no
	// manifest and no claim names.
	FindingOrphan ScrubFindingKind = "orphan"
	// FindingDamaged is an object whose length or SHA-256 is not what was
	// archived.
	FindingDamaged ScrubFindingKind = "damaged"
	// FindingDisagreeing is a series whose manifest or sidecar is whole but
	// says of an instance what the catalog does not.
	FindingDisagreeing ScrubFindingKind = "disagreeing"
	// FindingManifestDamaged is a series' manifest missing, unreadable, or
	// not of the SHA-256 the catalog holds.
	FindingManifestDamaged ScrubFindingKind = "manifest_damaged"
	// FindingRecordUnauthenticated is a correction record whose MAC is
	// missing or does not verify under the installation key, named by its
	// key: no instance's bytes are wrong, so it marks none, and a repair
	// does not mend it (a record is never rewritten from a copy the scrub
	// cannot trust).
	FindingRecordUnauthenticated ScrubFindingKind = "record_unauthenticated"
)

// ScrubFindingKinds returns every kind, in the contract's order.
func ScrubFindingKinds() []ScrubFindingKind {
	return []ScrubFindingKind{FindingMissing, FindingOrphan, FindingDamaged, FindingDisagreeing, FindingManifestDamaged,
		FindingRecordUnauthenticated}
}

// Valid reports whether k is one of ScrubFindingKinds.
func (k ScrubFindingKind) Valid() bool { return slices.Contains(ScrubFindingKinds(), k) }

// Marks reports whether a finding of kind k marks its instance: its bytes
// cannot be answered as archived.
func (k ScrubFindingKind) Marks() bool { return k == FindingMissing || k == FindingDamaged }

// ScrubTally returns the tally key a job counts a finding of kind k under.
func ScrubTally(k ScrubFindingKind) string { return "finding|" + string(k) }

// The other tallies of a scrub job, the contract's.
const (
	// TallyCleared counts the findings a job cleared.
	TallyCleared = "cleared"
	// TallyOrphanObjects counts the objects no series names.
	TallyOrphanObjects = "orphan_objects"
	// TallyNotOnline counts the objects the storage answered as not
	// readable at once (held in a tier it cannot read now).
	TallyNotOnline = "unreadable|not_online"
	// TallySidecarMissing counts the series whose metadata file is not on
	// their storage: a series archived before metadata files were written has
	// none, which is not a finding.
	TallySidecarMissing = "sidecar|missing"
	// TallyStorageUnreadable counts the storages whose keys could not be
	// listed for objects outside every series: that look was not made on
	// them in this job.
	TallyStorageUnreadable = "unreadable|storage"
	// TallyCorrectionRecordOnly counts the correction records on a storage
	// whose correction the tenant's database holds no row of: each explains
	// only objects nothing names, never a difference.
	TallyCorrectionRecordOnly = "correction|record_only"
	// TallyCorrectionUnauthenticated counts those of them in the form whose
	// MAC is missing or does not verify under the installation key for the
	// tenant: each explains nothing.
	TallyCorrectionUnauthenticated = "correction|unauthenticated"
)

// The bounds of scrubs.
const (
	// MaxScrubKeyLength is the longest key a finding names, the contract's.
	MaxScrubKeyLength = 1024
	// MaxSeriesFindings is the most findings SeriesScrubFindings answers.
	MaxSeriesFindings = 1000
	// MaxDamageLookup is the most UIDs one DamagedInstances looks up.
	MaxDamageLookup = 1000
	// MaxFindingKinds is the most kinds a list's filter names, the
	// contract's.
	MaxFindingKinds = 16
)

// ScrubFinding is one difference a scrub found and believed.
type ScrubFinding struct {
	// ID names it, unique in the tenant.
	ID string
	// Kind is what was found.
	Kind ScrubFindingKind
	// Storage is the storage the object is on; Key its key there, at most
	// MaxScrubKeyLength bytes.
	Storage, Key string
	// Path is the series it belongs to; zero for an orphan whose key names no
	// series the catalog holds.
	Path label.Path
	// SOPInstanceUID is the instance of an instance's object, as the
	// catalog holds it; empty for a manifest, a sidecar or an orphan.
	SOPInstanceUID string
	// Revision is the revision the catalog or the manifest says the
	// instance's object holds; 0 for any other object.
	Revision int
	// ExpectedSize is the size the catalog or the manifest holds, nil for
	// an orphan; FoundSize the size found, nil for an object missing.
	ExpectedSize, FoundSize *int64
	// ExpectedSHA256 is the checksum the catalog or the manifest holds,
	// zero for an orphan; FoundSHA256 the checksum of the bytes found, zero
	// for an object missing.
	ExpectedSHA256, FoundSHA256 SHA256
	// Job is the scrub job that found it, Found when. Answered by a store.
	Job   string
	Found time.Time
	// LastJob is the latest job that found it, LastSeen when. Answered by a
	// store.
	LastJob  string
	LastSeen time.Time
	// Cleared is when a later scrub read the object good, ClearJob the job
	// that did; zero and empty while it holds. A finding of a replica's
	// damage is cleared with that damage, and its ClearJob is empty when
	// the replicator's verified copy cleared it rather than a scrub.
	// Answered by a store.
	Cleared  time.Time
	ClearJob string
	// ReplicaOf names, when Storage was a replica when the finding was
	// made, its primary; empty for a primary. A finding on a replica never
	// marks its instance: reads keep going to the primary, and the
	// replicator copies the object again from it. Answered by a store.
	ReplicaOf string
}

// Holds reports whether the finding holds: no scrub cleared it.
func (f ScrubFinding) Holds() bool { return f.Cleared.IsZero() }

// ScrubFindingRecord is a finding a unit records (RecordScrubFinding).
type ScrubFindingRecord struct {
	// Fence is the unit's lease; its job is the finding's.
	Fence WorkFence
	// Finding is what was found; its Job, Found, LastJob, LastSeen,
	// Cleared and ClearJob are the store's and ignored.
	Finding ScrubFinding
	// Now is when it was found.
	Now time.Time
}

// ReadDamageRecord is a finding a read records (RecordReadDamage): a
// damaged instance's object, read whole twice with the same difference.
type ReadDamageRecord struct {
	// Finding is what was found: kind damaged, the instance, its series' path,
	// the size and SHA-256 archived, and the size and SHA-256 found. Its ID,
	// Job, Found, LastJob, LastSeen, Cleared, ClearJob and ReplicaOf are the
	// store's and ignored.
	Finding ScrubFinding
	// Now is when it was found.
	Now time.Time
	// Since, when not zero, is when the second read began, at or before
	// Now: a finding of the object and kind cleared after it (a repair
	// mended the object, or a scrub read it good) means the bytes read may
	// be the ones mended since, and nothing is recorded.
	Since time.Time
}

// Validate returns an Invalid error unless r can be recorded: a damaged
// instance's object, with the size and checksum archived and those found.
func (r ReadDamageRecord) Validate() error {
	if !r.Since.IsZero() && r.Since.After(r.Now) {
		return invalid("a read's second read cannot begin after it is recorded")
	}
	f := r.Finding
	if f.Kind != FindingDamaged || f.SOPInstanceUID == "" {
		return invalid("a read records only a damaged instance's object")
	}
	if f.FoundSize == nil || f.FoundSHA256.IsZero() || f.ExpectedSHA256.IsZero() {
		return invalid("a read's finding states the checksum archived and the size and checksum found")
	}
	// The scrub's own rules for a finding hold here too; its id is made by
	// the store.
	f.ID = ReadFindingJob
	return ScrubFindingRecord{Finding: f, Now: r.Now}.validateFinding()
}

// ScrubFindingID returns the id a finding of job takes when it is new: made
// from the job, the storage, the key and the kind, so a write sent again
// names the same finding.
func ScrubFindingID(job, storage, key string, kind ScrubFindingKind) string {
	return "sf-" + digest(job+"\x00"+storage+"\x00"+key+"\x00"+string(kind))
}

// ScrubFindingIDAgain returns the id a new finding takes when the id it was
// given (ScrubFindingID) names a finding cleared already: made from that id
// and the unit's attempt, so a write sent again by the same attempt names
// the same finding, and a later attempt that finds the object wrong once
// more makes a finding of its own.
func ScrubFindingIDAgain(id string, fence WorkFence) string {
	return "sf-" + digest(id+"\x00"+fence.ID+"\x00"+strconv.Itoa(fence.Attempt))
}

// ValidateScrubTallies returns an Invalid error unless t is a batch
// AddScrubTallies takes: at least one tally, each as a progress write's.
func ValidateScrubTallies(t map[string]int64) error {
	if len(t) == 0 {
		return invalid("a write of tallies adds to at least one")
	}
	return validateTallies(t)
}

// ValidateSetScrubTallies returns an Invalid error unless t is a batch
// SetScrubTallies takes: at least one tally, each with a valid key and a
// count of 0 or more.
func ValidateSetScrubTallies(t map[string]int64) error {
	if len(t) == 0 {
		return invalid("a write of tallies sets at least one")
	}
	if len(t) > MaxJobTallyBatch {
		return invalid("a write of tallies sets at most " + strconv.Itoa(MaxJobTallyBatch))
	}
	for k, n := range t {
		if err := ValidateTallyKey(k); err != nil {
			return err
		}
		if n < 0 {
			return invalid("a tally cannot count below 0")
		}
	}
	return nil
}

// ValidateFindingKey returns an Invalid error unless key is a key a finding
// can name.
func ValidateFindingKey(key string) error {
	return validateText("finding key", key, 1, MaxScrubKeyLength)
}

// ValidateObjectKinds returns an Invalid error unless kinds are at least one
// valid kind, each once.
func ValidateObjectKinds(kinds []ScrubFindingKind) error {
	if len(kinds) == 0 || len(kinds) > len(ScrubFindingKinds()) {
		return invalid("a clear of an object names one to five finding kinds")
	}
	for i, k := range kinds {
		if !k.Valid() || slices.Contains(kinds[:i], k) {
			return invalid("a clear of an object names each finding kind once")
		}
	}
	return nil
}

// Validate returns an Invalid error unless r can be recorded.
func (r ScrubFindingRecord) Validate() error {
	if err := r.Fence.Validate(); err != nil {
		return err
	}
	return r.validateFinding()
}

// validateFinding returns an Invalid error unless the record's finding and
// time can be recorded.
func (r ScrubFindingRecord) validateFinding() error {
	f := r.Finding
	if err := master.ValidateID("finding id", f.ID); err != nil {
		return err
	}
	if !f.Kind.Valid() {
		return invalid("a finding's kind is one of missing, orphan, damaged, disagreeing, manifest_damaged")
	}
	if err := ValidateName("storage", f.Storage); err != nil {
		return err
	}
	if err := validateText("finding key", f.Key, 1, MaxScrubKeyLength); err != nil {
		return err
	}
	// An orphan and a correction record are no series' objects; every
	// other finding is of a series.
	noSeries := f.Kind == FindingOrphan || f.Kind == FindingRecordUnauthenticated
	switch {
	case f.Path != (label.Path{}) && f.Kind == FindingRecordUnauthenticated:
		return invalid("a correction record's finding names no series")
	case f.Path != (label.Path{}):
		if err := ValidateSeriesPath(f.Path); err != nil {
			return err
		}
	case !noSeries:
		return invalid("only an orphan's or a correction record's finding names no series")
	}
	if f.SOPInstanceUID != "" {
		if err := ValidateInstanceUID(f.SOPInstanceUID); err != nil {
			return err
		}
		if f.Path == (label.Path{}) {
			return invalid("a finding of an instance names its series")
		}
	}
	if f.Kind.Marks() && f.ExpectedSize == nil {
		return invalid("a missing or damaged object's finding states the size that was archived")
	}
	if f.Revision < 0 || f.Revision > maxFindingRevision {
		return invalid("a finding's revision is 0 to " + strconv.Itoa(maxFindingRevision))
	}
	for _, n := range []*int64{f.ExpectedSize, f.FoundSize} {
		if n != nil && *n < 0 {
			return invalid("a finding's sizes are not negative")
		}
	}
	switch f.Kind {
	case FindingMissing:
		if f.FoundSize != nil || !f.FoundSHA256.IsZero() {
			return invalid("a missing object's finding states nothing found")
		}
	case FindingOrphan:
		if f.ExpectedSize != nil || !f.ExpectedSHA256.IsZero() || f.SOPInstanceUID != "" || f.Revision != 0 {
			return invalid("an orphan's finding states nothing expected and no instance")
		}
	}
	return master.ValidateTime("finding time", r.Now)
}

// maxFindingRevision is the highest revision a finding names: the layout's.
const maxFindingRevision = 1000000

// ScrubFindingFilter keeps the findings a list answers; every filter given
// must hold.
type ScrubFindingFilter struct {
	// Kinds keeps the findings of these kinds, at most MaxFindingKinds;
	// empty keeps every kind.
	Kinds []ScrubFindingKind
	// Storage keeps the findings on the storage of this name.
	Storage string
	// Path, when not zero, keeps the findings of the series with these
	// labels.
	Path label.Path
	// IncludeCleared keeps the findings cleared too; false keeps only those
	// that hold.
	IncludeCleared bool
}

// Validate returns an Invalid error unless f can be applied.
func (f ScrubFindingFilter) Validate() error {
	if len(f.Kinds) > MaxFindingKinds {
		return invalid("a filter names at most " + strconv.Itoa(MaxFindingKinds) + " finding kinds")
	}
	for _, k := range f.Kinds {
		if !k.Valid() {
			return invalid("a finding's kind is one of missing, orphan, damaged, disagreeing, manifest_damaged")
		}
	}
	if f.Path != (label.Path{}) {
		if err := ValidateSeriesPath(f.Path); err != nil {
			return err
		}
	}
	if f.Storage != "" {
		return ValidateName("storage", f.Storage)
	}
	return nil
}

// ValidateDamageLookup returns an Invalid error unless uids is a lookup
// DamagedInstances takes.
func ValidateDamageLookup(uids []string) error {
	if len(uids) > MaxDamageLookup {
		return invalid("at most " + strconv.Itoa(MaxDamageLookup) + " instances are looked up at once")
	}
	for _, u := range uids {
		if err := ValidateInstanceUID(u); err != nil {
			return err
		}
	}
	return nil
}

// validateScrubJob returns an Invalid error unless a scrub job's fields can
// be made: no sender, mode or profile; a storage by its name, or none for
// every storage; the whole tenant, or one series by its labels. A scrub of
// one series reads only that series, on the storage named or on every copy:
// what a request to scrub one instance makes, so a read that found its
// bytes wrong costs a series' read, not a whole storage's.
func validateScrubJob(j NewJob) error {
	if j.Sender != "" || j.Mode != "" || !j.Profile.IsZero() {
		return invalid("a scrub job names no sender, mode or profile")
	}
	if t := j.Target; !t.Whole() {
		if t.SeriesLabel == "" {
			return invalid("a scrub job names the whole tenant or one series")
		}
		if err := t.Validate(); err != nil {
			return err
		}
	}
	if j.Storage != "" {
		return ValidateName("storage", j.Storage)
	}
	return nil
}

// ScrubFindingChanged is a scrub finding recorded or cleared, the
// contract's message of that name. It names the series by labels, never the
// object's key or the instance's UID.
type ScrubFindingChanged struct {
	// Finding is the finding's id.
	Finding string `json:"finding"`
	// Kind is what was found.
	Kind ScrubFindingKind `json:"kind"`
	// Storage is the storage the object is on.
	Storage string `json:"storage"`
	// PatientLabel, StudyLabel and SeriesLabel place the series; empty for an
	// orphan that names none.
	PatientLabel string `json:"patient_label"`
	// StudyLabel is the series' study's label.
	StudyLabel string `json:"study_label"`
	// SeriesLabel is the series' label.
	SeriesLabel string `json:"series_label"`
	// PatientID, StudyID and SeriesID are the ids of the rows the labels
	// name, empty when the catalog holds none when the event is written (the
	// store fills them, FillEventIDs).
	PatientID string `json:"patient_id,omitempty"`
	StudyID   string `json:"study_id,omitempty"`
	SeriesID  string `json:"series_id,omitempty"`
	// Cleared says a later scrub read it good and cleared it.
	Cleared bool `json:"cleared"`
	// Job is the scrub job that recorded or cleared it.
	Job string `json:"job"`
}

// EventType implements EventPayload.
func (*ScrubFindingChanged) EventType() EventType { return EventScrubFinding }

// validate implements EventPayload.
func (p *ScrubFindingChanged) validate() error {
	if err := validateEventIDs(p.PatientID, p.StudyID, p.SeriesID); err != nil {
		return err
	}
	if err := master.ValidateID("finding id", p.Finding); err != nil {
		return err
	}
	if !p.Kind.Valid() {
		return invalid("a finding's kind is one of missing, orphan, damaged, disagreeing, manifest_damaged")
	}
	if err := ValidateName("storage", p.Storage); err != nil {
		return err
	}
	if p.PatientLabel != "" || p.StudyLabel != "" || p.SeriesLabel != "" {
		if err := ValidateSeriesPath(label.Path{Patient: p.PatientLabel, Study: p.StudyLabel, Series: p.SeriesLabel}); err != nil {
			return err
		}
	}
	return master.ValidateID("job id", p.Job)
}

// ScrubFindingEvent returns the event of finding f recorded, or cleared, by
// job, at the time given.
func ScrubFindingEvent(f ScrubFinding, cleared bool, job string, at time.Time) (EventRecord, error) {
	return NewEvent(&ScrubFindingChanged{Finding: f.ID, Kind: f.Kind, Storage: f.Storage, PatientLabel: f.Path.Patient,
		StudyLabel: f.Path.Study, SeriesLabel: f.Path.Series, Cleared: cleared, Job: job}, at)
}
