// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/fault"
)

// What a correction owns, what its purge does with each object, and what a
// delete holds arrivals by.

// SeriesSnapshot is what was read of a series' manifest and metadata: the
// SHA-256 and size of each, zero for one not there.
type SeriesSnapshot struct {
	Manifest, Metadata         SHA256
	ManifestSize, MetadataSize int64
}

// ObjectReader reads an object of a storage (blob.Store's Read).
type ObjectReader interface {
	Read(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error)
}

// ReadSeriesSnapshot reads the manifest and metadata of the series at p on a
// storage: what a delete's purge may remove of the series, and only while
// their bytes are these. One not there stays zero.
func ReadSeriesSnapshot(ctx context.Context, st ObjectReader, p label.Path) (SeriesSnapshot, error) {
	var snap SeriesSnapshot
	mk, err := layout.ManifestKey(p)
	if err != nil {
		return snap, err
	}
	sk, err := layout.MetadataKey(p)
	if err != nil {
		return snap, err
	}
	for _, x := range []struct {
		key  string
		sum  *SHA256
		size *int64
	}{{mk, &snap.Manifest, &snap.ManifestSize}, {sk, &snap.Metadata, &snap.MetadataSize}} {
		rc, err := st.Read(ctx, x.key, 0, -1)
		if fault.KindOf(err) == fault.NotFound {
			continue
		}
		if err != nil {
			return snap, err
		}
		h := sha256.New()
		n, err := io.Copy(h, rc)
		_ = rc.Close()
		if err != nil {
			return snap, fault.Wrap(fault.Unavailable, err, "an object cannot be read")
		}
		h.Sum(x.sum[:0])
		*x.size = n
	}
	return snap, nil
}

// The order of a correction's objects, the order a purge removes them in:
// the instances, then each series' metadata, then its manifest, which says
// what the series held.
const (
	TargetInstance = 1
	TargetMetadata = 2
	TargetManifest = 3
)

// PurgeTarget is one object a correction owns.
type PurgeTarget struct {
	// Ord is TargetInstance, TargetMetadata or TargetManifest.
	Ord int
	// Storage and Path place it; UID is an instance's SOP Instance UID and
	// StorageKey the key the catalog held whole ("" for the layout's).
	Storage    string
	Path       label.Path
	UID        string
	StorageKey string
	// Size and SHA256 are what the catalog or the snapshot held of it.
	Size   int64
	SHA256 SHA256
	// Shared says a live row of the catalog resolves to it now: an
	// instance's object, or a live series' manifest or metadata.
	Shared bool
	// Done names the copies (Storage, or a replica of it) whose removal of
	// it is recorded already, while another copy has not answered
	// (OutcomePending): a purge run again asks only the rest.
	Done []string
}

// Key returns the target's key on its storage.
func (t PurgeTarget) Key() (string, error) {
	switch t.Ord {
	case TargetInstance:
		if t.StorageKey != "" {
			return t.StorageKey, nil
		}
		return layout.InstanceKey(t.Path, t.UID)
	case TargetMetadata:
		return layout.MetadataKey(t.Path)
	}
	return layout.ManifestKey(t.Path)
}

// Validate returns an Invalid error unless t can be recorded.
func (t PurgeTarget) Validate() error {
	if t.Ord < TargetInstance || t.Ord > TargetManifest {
		return invalid("a purge target is an instance, a metadata or a manifest")
	}
	if err := ValidateName("storage", t.Storage); err != nil {
		return err
	}
	if t.Size < 0 {
		return invalid("an object's size is not negative")
	}
	if (t.Ord == TargetInstance) != (t.UID != "") || t.Ord != TargetInstance && t.StorageKey != "" {
		return invalid("an instance's target names its UID, and only an instance's")
	}
	if t.Ord == TargetInstance {
		if err := ValidateInstanceUID(t.UID); err != nil {
			return err
		}
	}
	if _, err := t.Key(); err != nil {
		return invalid("a purge target names no key of the layout")
	}
	return nil
}

// PurgeOutcome is what became of a target.
type PurgeOutcome string

// The outcomes.
const (
	// OutcomePurged: the storage was asked to remove it, and said what it
	// did (PurgedObject).
	OutcomePurged PurgeOutcome = "purged"
	// OutcomeKeptShared: a live row resolves to it; it stays.
	OutcomeKeptShared PurgeOutcome = "kept_shared"
	// OutcomeKeptChanged: its bytes are no longer the ones the correction
	// read; it stays.
	OutcomeKeptChanged PurgeOutcome = "kept_changed"
)

// Valid reports whether o is one of the outcomes.
func (o PurgeOutcome) Valid() bool {
	return o == OutcomePurged || o == OutcomeKeptShared || o == OutcomeKeptChanged
}

// PurgeSettled is what became of one target: its outcome and, when it was
// purged, what each of its copies did with each version (each
// PurgedObject's ID is the correction's, its Storage the copy's). With
// OutcomePending the target stays to settle, and the copies of its
// removals are added to its Done.
type PurgeSettled struct {
	Target   PurgeTarget
	Outcome  PurgeOutcome
	Removals []PurgedObject
}

// Validate returns an Invalid error unless s can be recorded for the
// correction id.
func (s PurgeSettled) Validate(id string) error {
	if !s.Outcome.Valid() && s.Outcome != OutcomePending {
		return invalid("a purge's outcome is purged, kept_shared or kept_changed, or pending")
	}
	if s.Outcome != OutcomePurged && s.Outcome != OutcomePending && len(s.Removals) > 0 {
		return invalid("only a purged object has removals")
	}
	if s.Outcome == OutcomePending && len(s.Removals) == 0 {
		return invalid("a pending object names the removals its copies answered")
	}
	for _, o := range s.Removals {
		if o.ID != id {
			return invalid("a removal names its correction")
		}
		if err := o.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// HeldValue is one value a delete holds arrivals by: Kind is patient (a
// label), study, series or instance (a UID).
type HeldValue struct {
	Kind, Value string
}

// The kinds of a HeldValue.
const (
	HeldPatient  = "patient"
	HeldStudy    = "study"
	HeldSeries   = "series"
	HeldInstance = "instance"
)

// Validate returns an Invalid error unless v names a value of its kind.
func (v HeldValue) Validate() error {
	switch v.Kind {
	case HeldPatient:
		if !label.Valid(v.Value) {
			return invalid("a held patient label passes the label rule")
		}
		return nil
	case HeldStudy, HeldSeries, HeldInstance:
		return validateUID("held UID", v.Value)
	}
	return invalid("a held value is a patient, a study, a series or an instance")
}

// CorrectionHold is a correction not ended that holds a path for
// arrivals, and at which level (patient, study, series or instance).
type CorrectionHold struct {
	Correction, Level string
}

// FaultHeldByCorrection is the fault of a label conflict whose label or
// UID a correction not ended holds; the quarantine record names it.
const FaultHeldByCorrection = "held_by_correction"

// ErrClock is in the chain of the precondition failure of a purge the
// server's clock does not allow (Corrections.CheckPurgeClock).
var ErrClock = errors.New("the server's clock does not allow a purge now")

// ClockError returns the precondition failure of a purge the clock does not
// allow, saying why.
func ClockError(why string) error {
	return fault.Wrap(fault.Precondition, ErrClock, why)
}

// HeldError returns the Conflict of an arrival whose labels or UIDs the
// correction h holds, as a label conflict naming the correction.
func HeldError(h CorrectionHold) error {
	return fault.Wrap(fault.Conflict, &LabelConflict{Label: h.Level, Fault: FaultHeldByCorrection, Correction: h.Correction},
		"the "+h.Level+" is held by a correction not ended ("+FaultHeldByCorrection+")")
}
