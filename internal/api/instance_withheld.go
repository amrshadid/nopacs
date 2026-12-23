// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// An instance id is the SOP Instance UID the archive holds an instance
// under, and an object's storage key is made from it. For an instance a
// receiver archived as received that UID is the sender's own, an original
// value that can be traced to the site and the scanner, which a masked key
// is never answered (the catalog withholds the same series' values,
// catalog_withheld.go; a job's report its missing UIDs; a reception its
// Study UID). A list that answers instance ids or keys beside the labels of
// their series (a job's failures, scrub findings, corrections and their
// holds, a sample of a storage, an instance's resolution) asks an
// idWithholder, built once per request, whether to leave them out. What it
// leaves empty it marks withheld, so a client tells a value withheld from
// one the record never had; a resolution is the exception, answered unknown
// with no mark, since a mark there would tell, UID by UID, that the tenant
// holds the sender's original.
//
// These records outlive what they name: a failure, a finding or a
// correction stays after its instance is deleted, and a delete recounts the
// series' mark (a series whose last instance archived as received is deleted
// is no longer marked). So a record that names an instance is judged by
// that instance, which must still be held with the profile version that
// de-identified it, and never by its series' mark alone: an instance the
// catalog no longer holds is withheld, failing closed. An instance's
// provenance does not change under its UID: de-identification gives every
// instance a UID of its own (2.25, keyed by the tenant's UID key), a re-run
// passes over what was archived as received, and a replace takes a file
// held under the same UID, so a UID held with a profile was never the
// sender's.

// idWithholder judges, for the caller of one request, whether instance ids
// and storage keys are withheld. For every other caller than a masked key
// nothing is withheld and the catalog is never read. Each series and each
// instance is read once per request.
type idWithholder struct {
	ctx    context.Context
	masked bool
	// totals is set when the tenant's totals are withheld from the caller
	// (correctionWithholder), so a correction's counts may be too.
	totals    bool
	reads     catalogPlaces
	judged    map[label.Path]bool
	instances map[instanceAt]bool
}

// instanceAt names one instance by its series and its SOP Instance UID.
type instanceAt struct {
	path label.Path
	uid  string
}

// catalogPlaces is what an idWithholder reads of the catalog.
type catalogPlaces interface {
	tenant.StudyReads
	tenant.SeriesReads
	tenant.InstanceReads
}

// withholderFor returns the idWithholder of the request d is the decision
// of, reading the tenant's catalog through reads.
func withholderFor(ctx context.Context, d access.Decision, reads catalogPlaces) *idWithholder {
	return &idWithholder{ctx: ctx, masked: d.Masked(), reads: reads, judged: map[label.Path]bool{}, instances: map[instanceAt]bool{}}
}

// withholds reports whether the ids under path, a record that names no one
// instance, are withheld from a masked key: those of a series or study the
// catalog marks as holding an instance archived as received
// (tenant.CatalogSeries.AsReceived, mixed series included), and, failing
// closed, of any place the catalog cannot vouch for: a series or study it
// no longer holds, a patient or nothing at all (the catalog keeps no such
// mark for a patient), or a read that fails.
func (w *idWithholder) withholds(path label.Path) bool {
	if w == nil || !w.masked {
		return false
	}
	if v, ok := w.judged[path]; ok {
		return v
	}
	v := true
	switch {
	case path.Patient != "" && path.Study != "" && path.Series != "":
		if s, err := w.reads.CatalogSeries(w.ctx, path); err == nil {
			v = s.AsReceived
		}
	case path.Patient != "" && path.Study != "":
		if s, err := w.reads.CatalogStudy(w.ctx, path.Patient, path.Study); err == nil {
			v = s.AsReceived
		}
	}
	w.judged[path] = v
	return v
}

// withholdsInstance reports whether the id of the instance uid in the series
// path, and the keys made from it, are withheld from a masked key: unless
// the catalog holds that instance there now with the profile version that
// de-identified it, and its series' mark does not withhold the series' ids
// (withholds). An instance deleted, moved, or never held is withheld.
func (w *idWithholder) withholdsInstance(path label.Path, uid string) bool {
	if w == nil || !w.masked {
		return false
	}
	at := instanceAt{path: path, uid: uid}
	if v, ok := w.instances[at]; ok {
		return v
	}
	v := true
	if uid != "" && !w.withholds(path) {
		if in, err := w.reads.HeldInstance(w.ctx, path, uid); err == nil {
			v = in.Profile.IsZero()
		}
	}
	w.instances[at] = v
	return v
}

// jobFailure returns f as the contract writes it for the caller: without
// its instance id when withheld, and always for a masked key when the
// failure itself says the instance was archived as received.
func (w *idWithholder) jobFailure(f tenant.JobFailure) *v1.JobFailure {
	m := jobFailureMessage(f)
	if m.InstanceId != "" && w != nil && w.masked && (f.Code == tenant.FailureAsReceived || w.withholdsInstance(f.Path, f.SOPInstanceUID)) {
		m.InstanceId, m.Withheld = "", true
	}
	return m
}

// finding returns a scrub finding as the contract writes it for the caller:
// without its instance id and key when withheld. A finding with no series or
// no instance (an object the catalog does not hold) fails closed.
func (w *idWithholder) finding(f tenant.ScrubFinding) *v1.ScrubFinding {
	m := findingMessage(f)
	if (m.InstanceId != "" || m.Key != "") && w.withholdsInstance(f.Path, f.SOPInstanceUID) {
		m.InstanceId, m.Key, m.Withheld = "", "", true
	}
	return m
}

// sampled returns one object of a sample as the contract writes it for the
// caller: without its key and instance id when withheld.
func (w *idWithholder) sampled(o tenant.StoredObject) *v1.SampledObject {
	m := sampledMessage(o)
	if (m.Key != "" || m.InstanceId != "") && w.withholdsInstance(o.Path, o.SOPInstanceUID) {
		m.Key, m.InstanceId, m.Withheld = "", "", true
	}
	return m
}

// targetWithheld reports whether the ids a correction of target holds are
// withheld: judged by the instance it names, or by its series or study when
// it names none.
func (w *idWithholder) targetWithheld(t tenant.CorrectionTarget) bool {
	path := label.Path{Patient: t.Patient, Study: t.Study, Series: t.Series}
	if t.Instance != "" {
		return w.withholdsInstance(path, t.Instance)
	}
	return w.withholds(path)
}

// target returns a correction's target as the contract writes it for the
// caller: without its instance id when withheld.
func (w *idWithholder) target(t tenant.CorrectionTarget) *v1.CorrectionTarget {
	m := targetMessage(t)
	if m.InstanceId != "" && w.targetWithheld(t) {
		m.InstanceId, m.Withheld = "", true
	}
	return m
}

// correction returns a correction as the contract writes it for the caller
// (correctionMessage): when its target's ids are withheld, without the
// target's instance id and without the UIDs it holds arrivals by, which are
// those the tenant archived under; the labels it holds stay.
func (w *idWithholder) correction(c tenant.Correction, withHolds bool) *v1.Correction {
	m := correctionMessage(c, withHolds)
	if w.correctionCountsWithheld(c) {
		withholdCorrectionCounts(m)
	}
	if !w.targetWithheld(c.Target) {
		return m
	}
	if m.Target.GetInstanceId() != "" {
		m.Target.InstanceId, m.Target.Withheld = "", true
	}
	kept := m.Holds[:0]
	for _, h := range m.Holds {
		if h.GetKind() == v1.HeldValueKind_HELD_VALUE_KIND_PATIENT {
			kept = append(kept, h)
		}
	}
	m.Holds = kept
	// Set whenever the holds are answered and filtered, not only when one
	// was dropped: a value left out and none held must read the same, or the
	// mark would tell whether a UID is held.
	m.HoldsWithheld = withHolds
	return m
}

// resolved returns what became of one pair as the contract writes it for
// the caller: an answer that would place a UID the caller named in a series
// as an instance whose id is withheld, or say it was deleted, which the
// catalog can no longer vouch for, is answered as unknown, as a UID the
// tenant never held is. Otherwise a masked key could learn, UID by UID,
// whether a sender's original is in the archive, as a search by UID would
// tell it.
func (w *idWithholder) resolved(r tenant.ResolvedInstance) *v1.ResolvedInstance {
	if w != nil && w.masked {
		switch r.Disposition {
		case tenant.ResolvedDeleted:
			r = tenant.ResolvedInstance{Ref: r.Ref, Disposition: tenant.ResolvedUnknown}
		case tenant.ResolvedCurrent, tenant.ResolvedSuperseded:
			if w.withholdsInstance(r.Path, r.Ref.UID) {
				r = tenant.ResolvedInstance{Ref: r.Ref, Disposition: tenant.ResolvedUnknown}
			}
		}
	}
	return resolvedMessage(r)
}
