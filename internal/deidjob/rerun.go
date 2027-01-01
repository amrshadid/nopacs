// SPDX-License-Identifier: Apache-2.0

package deidjob

import (
	"context"
	"errors"
	"slices"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A profile re-run runs a newer profile version over archived files that an
// older version de-identified (receive.TightenFile) and gives each file it
// changes a new revision through the corrections' own path (Reviser). The
// job's units, cursors, pauses and cancels are those of every deid job, so
// a restart goes on after the last batch written; an instance revised but
// not yet recorded is met again at its new revision, which already names
// the newer version, is compared with what that version makes of it and
// found unchanged, never revised twice. A re-run to the version that made a
// file is the same comparison: this build may take out what the build that
// archived the file let through.

// The words of a re-run's tallies and refusals.
const (
	tallyRerun         = "rerun"
	detailHeldByHold   = "held_by_hold"
	detailChangedSince = "changed_since_judged"
	// detailHeldByCorrection is an instance another correction not ended
	// holds (tenant.ErrOverlap), most often a relabel or an edit still
	// undoable, which keeps its target until it is purged: the file is
	// not rewritten, and a re-run after the purge rewrites it. It is a
	// refusal, never a note, so the job ends partial and "job failures"
	// lists it without --warnings: a person who reads only the job's
	// state must not believe the file was rewritten.
	detailHeldByCorrection = "held_by_correction"
	detailRevisionNoWay    = "revision_refused"
	detailKeyRefused       = "key_refused"
	detailPixelRules       = "deid_failed/" + receive.TightenPixelRules
)

// Revision is a new revision of one archived instance a re-run asks to
// publish: made and checked, and about to be written.
type Revision struct {
	// JobID and KeyID name the job and the key that made it, which the
	// publish is audited and guarded by.
	JobID, KeyID string
	// Target names the instance: its series' labels and its UID.
	Target tenant.CorrectionTarget
	// OldSHA256 is the archived checksum of the revision File was made from.
	OldSHA256 tenant.SHA256
	// File is the new revision's bytes; Profile the version that made it.
	File    []byte
	Profile tenant.ProfileRef
	// Catalog are the series' catalog values the file changes.
	Catalog []receive.CatalogValue
	// ProfileSHA256 is the checksum of the newer version's expanded text and
	// Base the tenant's base profile in force, "name@version", empty for
	// none; Unnamed and UnnamedOver the elements no rule of the newer
	// version named: what the new revision's line says of how it was made.
	ProfileSHA256, Base string
	Unnamed             []sidecar.UnnamedElement
	UnnamedOver         int
	// Pixels marks a revision a pixel re-run made: only the image's pixels
	// (and the elements of group 0028 that describe them) differ from the
	// revision it replaces, which Profile still names. The publisher keeps
	// the replaced revision's line of how it was made (version, checksum,
	// base, elements no rule named), which ProfileSHA256, Base and Unnamed
	// then repeat as well as this unit knows them, and says in the audit
	// entry and the correction's reason that pixels were blanked.
	Pixels bool
}

// Reviser publishes the new revisions of a re-run: the server's is the
// corrections engine's (correct.Engine.Revise), which refuses an instance a
// hold covers, one another correction is working on and one that changed
// since the file was made.
type Reviser interface {
	// Revise publishes r. A hold is answered with an error that is
	// tenant.ErrHeld, a change since with tenant.ErrTargetChanged or
	// tenant.ErrOverlap, and a key that may no longer ask with
	// ErrKeyRefused; an error that is none of these and a temporary kind
	// (unavailable, exhausted, internal) is tried again later.
	Revise(ctx context.Context, r Revision) error
}

// SeriesReviser is a Reviser that also publishes many revisions of one
// series as one correction (correct.Engine.ReviseSeries): one rewrite of
// the series' manifest and metadata for the batch, not one per instance.
// A re-run whose Reviser is one publishes its revisions in batches
// (MaxRevisionBatch, MaxRevisionBatchBytes).
type SeriesReviser interface {
	Reviser
	// ReviseSeries publishes rs, revisions of instances of one series, all
	// or none, answered as Revise is; on any refusal the re-run publishes
	// them one by one, so one instance changed since, or held, costs the
	// batch nothing more than its own refusal.
	ReviseSeries(ctx context.Context, rs []Revision) error
}

// ErrKeyRefused is a Reviser's answer for the key that made the job when it
// may no longer change the tenant: revoked, expired or no longer an admin.
var ErrKeyRefused = errors.New("deidjob: the key that made the re-run may no longer change the tenant")

// rerunState is what a unit of a re-run holds besides a dry run's.
type rerunState struct {
	reviser Reviser
	// batcher is reviser as a SeriesReviser, nil when it is not one;
	// pending are the revisions judged and not yet published, in the
	// stream's order, and pendingBytes their files' bytes.
	batcher      SeriesReviser
	pending      []pendingRevision
	pendingBytes int64
	jobID        string
	keyID        string
	series       label.Path
	// givenPatient and givenStudy say which labels of the series a person
	// gave (receive.GivenLabelsAt), read once for the series givenFor names.
	givenPatient, givenStudy bool
	givenFor                 label.Path
	// loosening caches, by the pair of versions, the problem code that
	// refuses the newer over the older, "" for none.
	loosening map[[2]tenant.ProfileRef]string
}

// asReceivedUIDs returns those of uids the catalog holds for a study, series
// or instance archived as received (receive.TightenOptions.AsReceivedUIDs).
func (j *judge) asReceivedUIDs(ctx context.Context, uids []string) (map[string]bool, error) {
	held := map[string]bool{}
	// A value that is no UID is none the catalog holds, and no lookup takes it.
	uids = slices.DeleteFunc(slices.Clone(uids), func(u string) bool { return !validUID(u) })
	for part := range slices.Chunk(uids, tenant.MaxSeenUIDs) {
		seen, err := j.p.SeenUIDs(ctx, nil, part)
		if err != nil {
			return nil, err
		}
		for _, u := range seen.AsReceived {
			held[u] = true
		}
	}
	return held, nil
}

// loosens returns the code of the problem that refuses the newer version
// over files the older made (profile.Supersede: a rule that lets through
// more than the older decides, or that cannot be compared with it, or a text
// list that lost a term), and "" when the newer is at least as strict
// everywhere; a list that gained terms is. A looser version
// would need the original, which de-identified data does not keep.
//
// The newer version's pixel rules are left out of the comparison: the
// stack's rule that a layer above the first has none says that a layer's
// rule would replace the fill of the layers below, and a newer version with
// pixel rules is asked here only over an older one with none
// (receive.TightenPixelRules), which fills nothing; its rules are then made
// over the pixels as received, as a reception under it makes them
// (pixelsAsReceived). The older version's stay in the first layer.
func (j *judge) loosens(older, newer tenant.ProfileRef) string {
	key := [2]tenant.ProfileRef{older, newer}
	if c, ok := j.rr.loosening[key]; ok {
		return c
	}
	code := ""
	problems := profile.Supersede(
		profile.Layer{Kind: profile.LayerTenant, Name: older.String(), Expanded: j.expanded[older]},
		profile.Layer{Kind: profile.LayerReceiver, Name: newer.String(), Expanded: withoutPixelRules(j.expanded[newer])})
	if len(problems) > 0 {
		code = string(problems[0].Code)
	}
	j.rr.loosening[key] = code
	return code
}

// rerun judges one archived file of a re-run, and for a re-run proper
// publishes its new revision. An error is a cause that is not the file's.
func (j *judge) rerun(ctx context.Context, in tenant.SeriesInstance, file []byte, facts receptionFacts, v *verdict) error {
	refuse := func(detail string, tally ...string) {
		v.kind, v.code, v.detail = resultRefused, tenant.FailureWouldHold, detail
		v.tallies[tallyKey(append([]string{tallyHold}, tally...)...)]++
	}
	older, newer := in.Profile, j.profile
	if older.IsZero() {
		v.kind, v.code, v.detail = resultNoted, tenant.FailureNotDeidentified, detailAsReceived
		v.tallies[tallyAsReceived]++
		return nil
	}
	newEn, err := j.engineFor(ctx, newer)
	if err != nil {
		return err
	}
	oldEn, err := j.engineFor(ctx, older)
	if err != nil {
		return err
	}
	if newEn == nil || oldEn == nil {
		refuse(detailUnusable, "deid_failed", "profile_unusable")
		return nil
	}
	// The pixel rules of the version that made the file were applied when
	// it was archived, so its pixels are not those received: a newer
	// version's rules, stacked over the base as a reception runs them, are
	// made over the archived pixels only when the older version has none of
	// its own (pixelsAsReceived).
	if older != newer && len(j.pixelRules[newer]) > 0 && len(j.expanded[older].GetPixelRules()) > 0 {
		refuse(detailPixelRules, "deid_failed", receive.TightenPixelRules)
		return nil
	}
	// The version that made the file is no looser than itself, whatever its
	// rules look like side by side.
	code := ""
	if older != newer {
		code = j.loosens(older, newer)
	}
	if code != "" {
		refuse(code, "layer", code)
		return nil
	}
	if j.rr.givenFor != j.rr.series {
		if j.rr.givenPatient, j.rr.givenStudy, err = receive.GivenLabelsAt(ctx, j.p, j.rr.series); err != nil {
			return err
		}
		j.rr.givenFor = j.rr.series
	}
	newCheck := func(maxFileBytes int64) receive.Checker { return check.New(check.Options{MaxFileBytes: maxFileBytes}) }
	t, err := receive.TightenFile(ctx, newEn, oldEn, file, facts.rec, receive.TightenOptions{HeaderLimit: j.headerLimit, Check: newCheck,
		Memory: j.memory, Keyed: j.keyed, PatientLabel: j.patient, StudyLabel: j.rr.series.Study, SeriesLabel: j.rr.series.Series,
		GivenPatient: j.rr.givenPatient, GivenStudy: j.rr.givenStudy,
		Rules: j.rules[newer], OlderRules: j.rules[older], PixelLimit: j.pixelLimit,
		PixelsAsReceived: func(ctx context.Context, a receive.ArchivedImage) (string, error) {
			return j.pixelsAsReceived(ctx, in, older, newer, facts, a)
		},
		AsReceivedUIDs: j.asReceivedUIDs,
		Judgeable:      func(subject v1.ConditionSubject, kept map[uint32]bool) bool { return judgeable(subject, facts, kept) },
		DefacingMethod: j.defacingMethod})
	if err != nil {
		return fault.New(fault.KindOf(err), fault.Message(err))
	}
	if t.Hold != nil {
		cause := holdCause(t.Hold)
		refuse(string(t.Hold.Reason)+"/"+cause, string(t.Hold.Reason), cause)
		return nil
	}
	for _, act := range t.Unjudged {
		v.tallies[tallyKey(tallyRerun, tallyUndecidable, act)]++
	}
	if len(t.Changes) == 0 {
		v.kind = resultPassed
		v.tallies[tallyKey(tallyRerun, "unchanged")]++
		return nil
	}
	for _, c := range t.Changes {
		v.tallies[tallyKey(tallyRerun, "element", tagWord(c.Tag), c.Action)]++
	}
	v.kind = resultPassed
	if j.mode == tenant.DeidRerunPreview {
		v.tallies[tallyKey(tallyRerun, "would_change")]++
		return nil
	}
	return j.publish(ctx, in, Revision{File: t.Written, Profile: newer, Catalog: t.Catalog,
		ProfileSHA256: j.sums[newer], Base: baseText(j.base), Unnamed: t.Unnamed, UnnamedOver: t.UnnamedOver}, tallyRerun, v)
}

// publish hands a re-run's new revision of in to the Reviser, r naming the
// file and how it was made (publish fills in the job, the key, the target
// and the checksum it replaces), and records the answer in v (answer). With
// a SeriesReviser it only queues the revision, for the unit to publish with
// the series' others and answer in v then. An error is a cause that is not
// the file's, tried again later.
func (j *judge) publish(ctx context.Context, in tenant.SeriesInstance, r Revision, prefix string, v *verdict) error {
	r.JobID, r.KeyID, r.OldSHA256 = j.rr.jobID, j.rr.keyID, archivedSum(in)
	r.Target = tenant.CorrectionTarget{Patient: j.rr.series.Patient, Study: j.rr.series.Study, Series: j.rr.series.Series, Instance: in.SOPInstanceUID}
	v.kind = resultPassed
	if j.rr.batcher != nil {
		// Answered when the batch is published (unitRun.publishPending),
		// before this verdict or any after it is recorded.
		j.rr.pending = append(j.rr.pending, pendingRevision{r: r, prefix: prefix})
		j.rr.pendingBytes += int64(len(r.File))
		return nil
	}
	return answer(ctx, j.rr.reviser.Revise(ctx, r), prefix, v)
}

// answer records in v, under the tallies of prefix, the Reviser's answer
// err to one revision: revised, or the fixed refusal of a hold, of another
// correction not ended or of a key that may no longer ask, or the note of
// an instance changed since. An error is a
// cause that is not the file's, tried again later.
func answer(ctx context.Context, err error, prefix string, v *verdict) error {
	refuse := func(detail string, tally ...string) {
		v.kind, v.code, v.detail = resultRefused, tenant.FailureWouldHold, detail
		v.tallies[tallyKey(append([]string{tallyHold}, tally...)...)]++
	}
	switch {
	case err == nil:
		v.tallies[tallyKey(prefix, "revised")]++
	case errors.Is(err, tenant.ErrHeld):
		refuse(detailHeldByHold, "skipped", "held")
	case errors.Is(err, ErrKeyRefused):
		refuse(detailKeyRefused, "skipped", "key_refused")
	case errors.Is(err, tenant.ErrOverlap):
		refuse(detailHeldByCorrection, "skipped", "correction")
	case errors.Is(err, tenant.ErrTargetChanged):
		v.kind, v.code, v.detail = resultNoted, tenant.FailureUndecided, detailChangedSince
		v.tallies[tallyKey(prefix, "skipped", "changed")]++
	case temporary(ctx, err):
		return err
	default:
		refuse(detailRevisionNoWay, "skipped", "refused")
	}
	return nil
}

// temporary reports whether a Reviser's error err is a cause that is not
// the file's, tried again later: the unit stopping, or a kind that passes
// (unavailable, exhausted, internal).
func temporary(ctx context.Context, err error) bool {
	k := fault.KindOf(err)
	return ctx.Err() != nil || k == fault.Unavailable || k == fault.Exhausted || k == fault.Internal
}

// tagWord writes a tag as eight upper-case hexadecimal digits, as a tally
// names an element.
func tagWord(t uint32) string {
	const digits = "0123456789ABCDEF"
	b := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		b[i] = digits[t&0xf]
		t >>= 4
	}
	return string(b)
}

// expandedOf is the expanded text of a version compiled for a unit, kept so
// the layer rule can be run over two versions.
type expandedOf map[tenant.ProfileRef]*v1.ExpandedProfile

// archivedSum is the checksum of the revision an instance holds now: what
// was archived, or what was received when the two are the same file.
func archivedSum(in tenant.SeriesInstance) tenant.SHA256 {
	if !in.ArchivedSHA256.IsZero() {
		return in.ArchivedSHA256
	}
	return in.SHA256
}

// baseText writes the tenant's base profile as a line records it: its
// "name@version", or nothing when the tenant has none.
func baseText(b tenant.ProfileRef) string {
	if b.IsZero() {
		return ""
	}
	return b.String()
}
