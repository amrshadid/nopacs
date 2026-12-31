// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/master"
)

// The bounds of what one call of Discarding takes.
const (
	// MaxDiscardBatch is the most files one RecordDiscards or
	// RecordUnjudged takes, and the most places one ForgetDiscarded or
	// DiscardedPlaces does.
	MaxDiscardBatch = 1000
	// maxIncomingPlace bounds a place in the incoming area, in bytes: a
	// receiver's name and a file's id.
	maxIncomingPlace = 512
	// DiscardTraceKeep is how long the trace of a dropped instance is kept
	// for the MPPS that may name it (DiscardedFile.Trace), and past it while
	// a completed MPPS of its study still waits: a modality closes its step
	// well within it.
	DiscardTraceKeep = 7 * 24 * time.Hour
)

// DiscardedFile is a file a discard rule holds for, landed in the incoming
// area and not yet let go.
type DiscardedFile struct {
	// Receiver, Version and Rule name the rule that dropped it, and Reason
	// is the rule's own.
	Receiver string
	Version  int32
	Rule     string
	Reason   string
	// StudyUID is its Study Instance UID in the form a reception of the
	// receiver keeps it in: remapped at a receiver that de-identifies.
	StudyUID string
	// SeriesUID and SOPInstanceUID are its other placing UIDs in the same
	// form, kept only when Trace says so: a receiver of the tenant takes MPPS (PS3.4
	// Annex F), and the step that names the file is complete without it. No
	// other list of the instances dropped is kept.
	SeriesUID, SOPInstanceUID string
	Trace                     bool
	// Size is its size in bytes.
	Size int64
	// Incoming is its place in the incoming area.
	Incoming string
	// Import, when not nil, is the arrival of a file an import handed in,
	// counted and its unit's cursor moved in the same transaction.
	Import *ImportArrival
}

// Validate returns an Invalid error unless f can be recorded.
func (f DiscardedFile) Validate() error {
	if err := validateDiscardRef(f.Receiver, f.Version, f.Rule); err != nil {
		return err
	}
	if err := (DiscardRule{When: "-", Reason: f.Reason}).validate("discard rule " + f.Rule); err != nil {
		return err
	}
	if err := ValidateStudyUID(f.StudyUID); err != nil {
		return err
	}
	if f.Trace {
		if err := ValidateSeriesUID(f.SeriesUID); err != nil {
			return err
		}
		if err := ValidateInstanceUID(f.SOPInstanceUID); err != nil {
			return err
		}
	}
	if f.Size < 0 {
		return invalid("a file's size is not negative")
	}
	if err := validateText("place in the incoming area", f.Incoming, 1, maxIncomingPlace); err != nil {
		return err
	}
	if f.Import != nil {
		return f.Import.Validate()
	}
	return nil
}

// UnjudgedFile is a file kept though a discard rule could not be evaluated
// over it.
type UnjudgedFile struct {
	// Receiver, Version and Rule name the rule.
	Receiver string
	Version  int32
	Rule     string
	// StudyUID is the file's study, as DiscardedFile keeps it.
	StudyUID string
}

// Validate returns an Invalid error unless f can be counted.
func (f UnjudgedFile) Validate() error {
	if err := validateDiscardRef(f.Receiver, f.Version, f.Rule); err != nil {
		return err
	}
	return ValidateStudyUID(f.StudyUID)
}

// validateDiscardRef returns an Invalid error unless the three name a rule
// of a stored rule set version.
func validateDiscardRef(receiver string, version int32, rule string) error {
	if err := ValidateName("receiver", receiver); err != nil {
		return err
	}
	if version < 1 || version > MaxRuleSetVersion {
		return invalid("a rule set's version is from 1 to " + strconv.Itoa(MaxRuleSetVersion))
	}
	return ValidateName("rule", rule)
}

// Discarding keeps the record of the files discard rules dropped: counts by
// receiver, rule set version, rule and study, with the first and the last
// time, kept as reception records are. No instance is listed.
type Discarding interface {
	// RecordDiscards counts files dropped, all or none, before their bytes
	// are let go: the counts of each rule and study, the audit entry and the
	// event of each rule (DiscardGroup), and a trace of each file's place
	// that says its bytes may go (IncomingTrace.Dropped). A file whose place
	// has a trace was recorded before and changes nothing, so a call made
	// again after an answer that was lost counts nothing twice. A file of an
	// import is counted skipped by its job (SkipDroppedByRule) under the
	// rules of ImportArrival: a lease lost or a job ended refuses the whole
	// call. now is when they were dropped.
	RecordDiscards(ctx context.Context, tenantName string, files []DiscardedFile, now time.Time) error
	// RecordUnjudged counts files kept though a discard rule could not be
	// evaluated over them. Unlike a drop, such a count holds nothing up: one
	// lost with a crash is not made again.
	RecordUnjudged(ctx context.Context, files []UnjudgedFile, now time.Time) error
	// ForgetDiscarded removes the traces of places whose bytes are gone.
	ForgetDiscarded(ctx context.Context, places []string) error
	// DiscardedPlaces returns the places that have a trace, in order, after
	// the one given, at most limit.
	DiscardedPlaces(ctx context.Context, after string, limit int) ([]string, error)
	// StudyDiscards returns what the discard rules of the receiver did with
	// the files of one study, by version and rule.
	StudyDiscards(ctx context.Context, receiver, studyUID string) ([]RouteHit, error)
}

// ValidateDiscardBatch returns an Invalid error unless n is a number of files
// or places Discarding takes at once.
func ValidateDiscardBatch(n int) error {
	if n > MaxDiscardBatch {
		return invalid("at most " + strconv.Itoa(MaxDiscardBatch) + " dropped files are recorded at once")
	}
	return nil
}

// DiscardGroup is the files of one batch one rule dropped: what one audit
// entry and one event say.
type DiscardGroup struct {
	// Receiver, Version, Rule and Reason are the rule's.
	Receiver string
	Version  int32
	Rule     string
	Reason   string
	// Files, Bytes and Studies are how many files, their size together, and
	// how many studies they are of.
	Files, Bytes, Studies int64
	// first is the place of its first file, which no other batch holds: the
	// audit entry's id is made from it.
	first string
}

// DiscardGroups returns the groups of files, in the order of receiver,
// version and rule each first comes in.
func DiscardGroups(files []DiscardedFile) []DiscardGroup {
	type key struct {
		receiver string
		version  int32
		rule     string
	}
	at := map[key]int{}
	studies := map[key]map[string]bool{}
	var out []DiscardGroup
	for _, f := range files {
		k := key{f.Receiver, f.Version, f.Rule}
		i, ok := at[k]
		if !ok {
			i = len(out)
			at[k], studies[k] = i, map[string]bool{}
			out = append(out, DiscardGroup{Receiver: f.Receiver, Version: f.Version, Rule: f.Rule, Reason: f.Reason, first: f.Incoming})
		}
		out[i].Files++
		out[i].Bytes += f.Size
		studies[k][f.StudyUID] = true
		out[i].Studies = int64(len(studies[k]))
	}
	return out
}

// Audit returns the group's audit entry, the server's own: which rule of
// which version dropped how much, and the rule's reason; never a value or a
// UID of a file.
func (g DiscardGroup) Audit(tenantName string, now time.Time) master.AuditEntry {
	sum := sha256.Sum256([]byte(g.first + "\x00" + g.Rule))
	return master.AuditEntry{ID: "drop-" + hex.EncodeToString(sum[:])[:55], Time: now, LocalUser: "server",
		Method: reception.AuditMethodDropped, TenantName: tenantName, Object: g.Receiver + "@" + strconv.Itoa(int(g.Version)),
		Outcome: master.OutcomeDone, Reason: g.Reason, Details: map[string]string{
			reception.AuditDetailReceiver: g.Receiver,
			reception.AuditDetailRule:     g.Rule,
			reception.AuditDetailFiles:    strconv.FormatInt(g.Files, 10),
			reception.AuditDetailBytes:    strconv.FormatInt(g.Bytes, 10),
			reception.AuditDetailStudies:  strconv.FormatInt(g.Studies, 10),
		}}
}

// Event returns the group's event.
func (g DiscardGroup) Event(now time.Time) (EventRecord, error) {
	return NewEvent(&FilesDropped{Receiver: g.Receiver, RuleSet: g.Version, Rule: g.Rule, Reason: g.Reason, Files: g.Files, Bytes: g.Bytes,
		Studies: g.Studies}, now)
}

// EventFilesDropped is files a receiver's discard rule dropped as they
// arrived (FilesDropped), one event for each rule of a batch.
const EventFilesDropped EventType = "files_dropped"

// FilesDropped is files a discard rule dropped, the contract's message of
// that name: the rule and counts only.
type FilesDropped struct {
	// Receiver names the receiver, RuleSet the version it runs and Rule the
	// rule.
	Receiver string `json:"receiver"`
	RuleSet  int32  `json:"rule_set"`
	Rule     string `json:"rule"`
	// Reason is the rule's own reason.
	Reason string `json:"reason"`
	// Files, Bytes and Studies are how many files, their size together, and
	// how many studies they are of.
	Files   int64 `json:"files"`
	Bytes   int64 `json:"bytes"`
	Studies int64 `json:"studies"`
}

// EventType implements EventPayload.
func (*FilesDropped) EventType() EventType { return EventFilesDropped }

// validate implements EventPayload.
func (p *FilesDropped) validate() error {
	if err := validateDiscardRef(p.Receiver, p.RuleSet, p.Rule); err != nil {
		return err
	}
	if err := (DiscardRule{When: "-", Reason: p.Reason}).validate("discard rule " + p.Rule); err != nil {
		return err
	}
	if p.Files < 1 || p.Bytes < 0 || p.Studies < 1 || p.Studies > p.Files {
		return invalid("files dropped are at least one file, of at least one study")
	}
	return nil
}
