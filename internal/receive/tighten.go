// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// What it takes to run a newer profile version over a file already
// archived de-identified: the archived file is the only original there is,
// and what the version that made it decided is already done in it (a hash,
// a remapped UID, a shifted date). Running the newer version whole would do
// those again under other keys, so only what the newer version decides
// otherwise than the older one, and only where it lets through less, is
// done to the archived file.

// Tightening is one element a newer profile version takes more from.
type Tightening struct {
	// Path is where the element is, as engine.Entry.Path says.
	Path string
	// Tag is the element's tag.
	Tag uint32
	// Action is the newer version's action: a fixed word of the profile
	// language, never a value.
	Action string
}

// Tightened is what TightenFile worked out for one archived file.
type Tightened struct {
	// Written is the file with the tightenings made, its method record
	// naming the newer version, and read back by the check after; nil when
	// nothing changed or the file is held.
	Written []byte
	// Changes are the elements the newer version tightens, in the order the
	// data set is walked; empty when the file is as strict as the version
	// makes it.
	Changes []Tightening
	// Catalog are the values of the series' catalog (Series Description,
	// Modality, Series Number) the tightenings change, as the new file holds
	// them; an element removed or emptied is given with an empty Value.
	Catalog []CatalogValue
	// Unnamed and UnnamedOver are the elements no rule of the newer version
	// named, as its run over the file found them, for the line of the new
	// revision (sidecar.Instance.Unnamed); empty but not nil when written.
	Unnamed     []sidecar.UnnamedElement
	UnnamedOver int
	// Unjudged are the actions older takes of some element newer leaves,
	// whose archived value has no form that tells the archive's own from one
	// an earlier build left as received: "shift" (a date), "lookup" (a
	// code), "clean" (an overlay's bit in the pixels whose description a rule
	// keeps), "replace" (a value a template of hashes writes), "hash" (one of
	// a hash's form with no digit in it, as a word may be) and "label" (a
	// Patient ID that is not the patient's label, in a file nothing else
	// changes, where the label holds it, as after a patient renamed from
	// pat-1 to pat-12). Such a value is left as archived, and said here.
	Unjudged []string
	// Hold is why the file may not be rewritten: the quarantine reason and
	// details a reception would hold it with, or the cause of a rewrite the
	// archive cannot make; nil otherwise.
	Hold *TrialHold
}

// CatalogValue is a catalog value of a series as the new file holds it.
type CatalogValue struct {
	// Tag is the element's tag; Value its text, empty when it has none.
	Tag   uint32
	Value string
}

// TightenOptions are what TightenFile runs with besides its engines and file.
type TightenOptions struct {
	// HeaderLimit bounds the header, as receiver.header-limit does.
	HeaderLimit int64
	// Check makes the check after, as TrialOptions.Check does. Required.
	Check func(maxFileBytes int64) Checker
	// Memory is the server's bound on de-identification's memory, as
	// TrialOptions.Memory.
	Memory check.Memory
	// Keyed says newer was compiled under the tenant's own UID and hash
	// keys, so a hash or a UID remapping newer makes of an element older
	// kept as received is the value a reception under newer would have
	// written, made from the archived value, which is the value received
	// (keyedTightening). A caller that writes nothing (a preview) may set it
	// with keys of its own: the values it makes are thrown away. Without
	// it such an element holds the file (TightenNeedsOriginal).
	Keyed bool
	// PatientLabel is the patient label of the file's series. A file
	// rewritten carries it in a top-level Patient ID (0010,0020) left empty,
	// absent or a dummy, as a reception writes it (labelPatientID), and in
	// place of an earlier label a reception wrote there before a relabel
	// (withStaleLabel); empty leaves the Patient ID as newer makes it.
	PatientLabel string
	// StudyLabel and SeriesLabel are the series' other labels. With
	// PatientLabel they are searched for the values the rewrite takes out,
	// as a reception searches the labels it makes (labelResidual): one that
	// holds such a value holds the file.
	StudyLabel, SeriesLabel string
	// GivenPatient and GivenStudy say which of the labels a person gave
	// (GivenLabelsAt): those are searched as a reception searches them, for
	// the patient's values as a person writes them.
	GivenPatient, GivenStudy bool
	// Rules are newer's expanded rules, in the order engine.Entry.Rule
	// counts them, so a replace, set or create of a template is told from
	// one of a constant. A template's placeholders are keyed hashes of
	// values as received; a template action whose rule is not found here
	// holds the file (TightenNeedsOriginal). A template that writes only
	// the archive's labels, its visit number and literal text
	// (rec.Labels, from the catalog) reads nothing of the file and needs
	// no key: it is made over the archived file as a reception makes it.
	Rules []*v1.ExpandedRule
	// OlderRules are older's expanded rules, in the order its run's
	// engine.Entry.Rule counts them: a value older wrote by a replace or
	// set of its own (a label, a code, a constant) is the archive's, so a
	// label newer writes over it does not search the new file for it.
	OlderRules []*v1.ExpandedRule
	// PixelsAsReceived, when not nil, makes newer's work on the pixels
	// (engine.ApplyImage: a pixel rule's fill, an embedded overlay's bit
	// cleared) in the archived file, as a reception under newer makes it,
	// once it answers that the archived pixels are those received
	// (tightenPixels). It is asked of every file with an image: with
	// Changes false whether newer's pixel rules decide the archived image as
	// they decided the image received, and, when newer would change the
	// pixels, again with Changes true whether the pixels themselves are
	// those received (ArchivedImage). It answers "" when so, or the cause
	// of the hold; an error is a cause that is not the file's. Nil holds
	// every file whose pixels newer would change (TightenPixelRules,
	// TightenPixelChanged).
	PixelsAsReceived func(ctx context.Context, a ArchivedImage) (string, error)
	// DefacingMethod returns the defacing method the catalog's record of
	// the series of seriesUID names (tenant.SeriesDefacing.Method), "" for
	// none. It is asked only of a file whose method record says its face
	// was removed (engine.Defaced), which a rewrite records again
	// (keepArchivedRecord); nil, or no method, holds such a file
	// (TightenDefacingRecord). An error is a cause that is not the file's.
	DefacingMethod func(ctx context.Context, seriesUID string) (string, error)
	// AsReceivedUIDs returns those of uids the catalog holds for a study,
	// series or instance archived as received: a result filed in such a study
	// keeps its UIDs (engine.Reception.Archived), so they are no value a
	// build of the older version left. It is asked only of a file holding a
	// UID no remapping wrote where the older version remaps; nil takes every
	// such UID for one received. An error is a cause that is not the file's.
	AsReceivedUIDs func(ctx context.Context, uids []string) (map[string]bool, error)
	// Judgeable reports whether a condition's subject still reads from the
	// archive what it read from the file as received, kept being the
	// top-level elements the older version keeps as they came. An element
	// the archived file still holds, whose decision rests on a subject that
	// does not, is not taken out: the file is held (TightenNeedsOriginal). Nil
	// takes every subject as readable.
	Judgeable func(subject v1.ConditionSubject, kept map[uint32]bool) bool
	// PixelLimit bounds an image decoded that newer's pixel rules work on,
	// as deid.pixel-limit does at reception; zero or less is
	// DefaultPixelLimit. Read only with PixelsAsReceived.
	PixelLimit int64
}

// The causes of a hold TightenFile makes of its own (the quarantine reason
// is deid_failed).
const (
	// TightenNeedsOriginal: the newer version transforms an element with a
	// key in a way the archived value cannot give: a shifted date (keyed by
	// the patient's identity, which the archive no longer holds), a lookup
	// code, a hash of the top-level Patient ID (taken over the identity), or
	// a hash or remapped UID of an element the older version did not keep
	// as received (or of any element when TightenOptions.Keyed is not set),
	// or a template whose placeholders read such an element or the Patient
	// ID (templateTightening):
	// the value would have to be made from the original, which
	// de-identified data does not keep. So does an element the older version
	// hashes or remaps that still holds a value neither writes
	// (leftovers.original), a date older shifts in a file that records none
	// shifted, and one whose decision rests on a condition the
	// archive can no longer answer (undecided).
	TightenNeedsOriginal = "rerun_needs_original"
	// TightenCatalogElement: the newer version changes an element the
	// catalog is built on (a UID, the study date, the character set, how the
	// pixel data is laid out), which a rewrite of one revision never changes.
	TightenCatalogElement = "rerun_catalog_element"
	// TightenCharset: the file's character set would not be kept by a
	// rewrite (CheckRewritable).
	TightenCharset = "rerun_charset"
	// TightenOwnVersionFirst: the archived file still holds something the
	// version that made it takes out and the newer one leaves, as it has no
	// such rule any more. Run over it, the newer version would put its name
	// on a file no later run looks at for that value, so the older version
	// is run over the file first, which takes it out, and the newer after.
	TightenOwnVersionFirst = "rerun_run_own_version_first"
)

// tightening actions are those whose result does not depend on a key: what
// the older version already did, the newer one does over it. A replace, set
// or create is one only with a constant (templateTightening).
var tighteningActions = map[string]bool{"remove": true, "empty": true, "replace": true, "set": true, "dummy": true,
	"remove_unless_required": true, "generalize": true, "clean": true, "redact": true, "create": true}

// keyedActions are the keyed actions whose result depends on the element's
// own value and a tenant key alone: a keyed hash (HMAC-SHA-256 under the
// hash key) and a UID remapping (under the UID key). Over a value the older
// version kept as received they give what a reception under the newer
// version gives. A shifted date is keyed by the patient's identity, read
// from the Patient ID received, and a lookup assigns codes in the tenant's
// tables, so neither is among them.
var keyedActions = map[string]bool{"hash": true, "uid": true}

// keyedTightening reports whether the newer version's keyed action at path
// can be made from the archived value: the action is one of keyedActions,
// the older version kept the element as received (its action "keep", so
// the archived value is the value received), the caller's engine holds the
// tenant's keys (keyed), and the element is not the top-level Patient ID,
// whose hash is taken over the patient's identity (Patient ID and its
// issuer as received), which the archive no longer holds.
func keyedTightening(keyed bool, path string, t uint32, action, olderAction string) bool {
	topPatientID := t == uint32(patientIDTag) && !strings.Contains(path, "/")
	return keyed && keyedActions[action] && olderAction == "keep" && !topPatientID
}

// templateActions are the tightening actions whose value may be a template:
// a template's placeholders are keyed hashes of values as received
// (renderTemplate in the engine), so such an action is key-free only with a
// constant.
var templateActions = map[string]bool{"replace": true, "set": true, "create": true}

// templateTightening reports whether the newer version's replace, set or
// create decided by rule (an index into o.Rules) writes what a reception
// under it writes: a constant always does, and so does a template with no
// hashed placeholder (literal text, the archive's labels and visit number,
// given from the catalog, never made again); a template with hashed
// placeholders only when the engine holds the tenant's keys (o.Keyed) and
// each placeholder reads a top-level element the older version kept as
// received, other than the Patient ID, whose placeholder hashes the
// patient's identity (keyedTightening). A rule not found in o.Rules is not
// known to be a constant, and fails closed.
func templateTightening(o TightenOptions, rule int, was map[string]string) bool {
	if rule < 0 || rule >= len(o.Rules) {
		return false
	}
	act := o.Rules[rule].GetRule().GetAction()
	tmpl := act.GetReplace().GetTemplate() + act.GetSet().GetTemplate()
	hashed := engine.Placeholders(tmpl)
	if len(hashed) == 0 {
		return true
	}
	if !o.Keyed {
		return false
	}
	for _, p := range hashed {
		if p == uint32(patientIDTag) || was[fmt.Sprintf("%08X", p)] != "keep" {
			return false
		}
	}
	return true
}

// ruleWritesLabels reports whether rule (an index into rules) replaces or
// sets by a template that writes the archive's labels or visit number
// (profile.RuleReadsArchive).
func ruleWritesLabels(rules []*v1.ExpandedRule, rule int) bool {
	return rule >= 0 && rule < len(rules) && profile.RuleReadsArchive(rules[rule].GetRule())
}

// ruleWritesOwn reports whether rule (an index into rules) replaces or sets
// by a constant or a template: a value the archive wrote, never one
// received.
func ruleWritesOwn(rules []*v1.ExpandedRule, rule int) bool {
	if rule < 0 || rule >= len(rules) {
		return false
	}
	act := rules[rule].GetRule().GetAction()
	return act.GetReplace() != nil || act.GetSet() != nil
}

// archiveOwnPatientID reports whether an archived top-level Patient ID is
// the archive's own value, never the identifier received: the keyed hash
// the older version made of it (its action there "hash"), or one of the
// dummy texts the engine writes. Any other value is not known to be the
// archive's own, whatever the older version's action: the engine's floor
// never keeps a Patient ID, so a value that is not a hash, a dummy or the
// patient label (which a reception writes and a rewrite leaves unchanged)
// was written by something else, and is treated as received (PS3.15 E.1).
func archiveOwnPatientID(olderAction, archived string, dummies []string) bool {
	return olderAction == "hash" || slices.Contains(dummies, archived)
}

// labelWritingActions are the actions at the top-level Patient ID after
// which a reception writes the patient label in its place
// (labelPatientID): each leaves it removed, empty or a dummy. A profile
// that would keep, clean or redact it gets remove_unless_required from
// the engine's floor, so that action is the one recorded for those too.
var labelWritingActions = map[string]bool{"remove": true, "empty": true, "dummy": true, "remove_unless_required": true}

// rerunRecord are the elements the engine writes of itself; a rewrite takes
// them from the newer version's run and they are never a tightening.
var rerunRecord = map[uint32]bool{0x00120062: true, 0x00120063: true, 0x00120064: true, 0x00280303: true}

// catalogElements are the elements a rewrite of one revision never changes.
var catalogElements = map[uint32]bool{0x0020000D: true, 0x0020000E: true, 0x00080018: true, 0x00080016: true, 0x00080005: true,
	0x00080020: true, 0x00280002: true, 0x00280004: true, 0x00280006: true, 0x00280008: true, 0x00280010: true, 0x00280011: true,
	0x00280100: true, 0x00280101: true, 0x00280102: true, 0x00280103: true}

// TightenFile runs newer, a profile version compiled under keys of the
// caller's own, over file, an archived instance that older (the version its
// catalog row records) de-identified, and makes in the file what newer
// decides otherwise than older, where newer lets through less: elements it
// removes, empties, replaces by a constant, generalizes or cleans, and
// elements it adds. The check after runs over the new file, searching for
// the values taken out and for the version's text lists. An element newer
// transforms with a key, or one the catalog is built on, holds the file
// (Tightened.Hold) instead. Newer's work on the pixels (a pixel rule's fill,
// an embedded overlay cleared) is made only when o.PixelsAsReceived says
// the archived pixels are those received (tightenPixels), through the
// engine's own pixel step, as a reception under newer makes it; a frame
// that does not decode then holds the file, never written in part. A file
// newer changes nothing in comes back with no Changes and is not rewritten.
//
// What an earlier build of older let through and this one takes out is taken
// out too (leftovers), so newer may be older itself: a file is then compared
// with what this build makes of it. A value the archive made is never made
// again, and one the archive cannot decide holds the file.
func TightenFile(ctx context.Context, newer, older *engine.Engine, file []byte, rec engine.Reception, o TightenOptions) (Tightened, error) {
	var t Tightened
	unjudged := func(action string) {
		if action != "" && !slices.Contains(t.Unjudged, action) {
			t.Unjudged = append(t.Unjudged, action)
		}
	}
	held := func(reason tenant.QuarantineReason, details map[string]string) (Tightened, error) {
		t.Written, t.Changes, t.Catalog = nil, nil, nil
		t.Hold = &TrialHold{Reason: reason, Details: details}
		return t, nil
	}
	h, err := header.ReadWithin(bytes.NewReader(file), int64(len(file)), o.HeaderLimit)
	if err != nil {
		return held(tenant.QuarantineNotDICOM, map[string]string{"cause": "unreadable"})
	}
	if err := CheckRewritable(file, o.HeaderLimit); err != nil {
		return held(tenant.QuarantineDeidFailed, map[string]string{"cause": TightenCharset})
	}
	read := func() (*dataset.Dataset, error) {
		ds, _, _, err := h.Dataset(bytes.NewReader(file))
		return ds, err
	}
	ds, source, littleEndian, err := h.Dataset(bytes.NewReader(file))
	if err != nil {
		return held(tenant.QuarantineDeidFailed, map[string]string{"cause": "unreadable"})
	}
	// What the archived file's record says was done to it besides the
	// profile's run, read before any change (keepArchivedRecord).
	archivedRecord := archivedRecordOf(ds)
	old, err := read()
	if err != nil {
		return held(tenant.QuarantineDeidFailed, map[string]string{"cause": "unreadable"})
	}
	rec.CharacterSet = h.CharacterSet()
	if !rec.IdentityGiven {
		rec = withIdentity(rec, h, rec.Namespace)
	}
	// With PixelsAsReceived both versions judge the pixels as a reception
	// does (deidentify): their values left in the file, the frames read
	// from it, within the pixel limit. Without it they are judged as data
	// in memory, which a compressed image left in the file is not.
	apply := func(en *engine.Engine, ds *dataset.Dataset) (*engine.Record, error) {
		if o.PixelsAsReceived == nil {
			return en.Apply(ctx, ds, rec)
		}
		return en.ApplyImage(ctx, ds, rec, image(h, bytes.NewReader(file), source, pixelLimitOf(o.PixelLimit)))
	}
	oldRec, err := apply(older, old)
	var failure *engine.Failure
	switch {
	case errors.As(err, &failure):
		// The older version cannot be run over its own file: nothing of what
		// it did is known, so nothing is tightened.
		return held(tenant.QuarantineDeidFailed, map[string]string{"cause": "rerun_older_unusable"})
	case err != nil:
		return t, fault.New(fault.Unavailable, "a file could not be de-identified now")
	}
	left := leftoversOf(o, ds, old, oldRec)
	if err := left.forgetJoined(ctx, o); err != nil {
		return t, err
	}
	was := left.was
	// The archive's own values are told apart by now, so newer's clean reads
	// the text for what is left of the original alone.
	rec.Own = left.own
	newRec, scratch := oldRec, old
	if newer != older || left.cleaned {
		if scratch, err = read(); err != nil {
			return held(tenant.QuarantineDeidFailed, map[string]string{"cause": "unreadable"})
		}
		newRec, err = apply(newer, scratch)
		switch {
		case errors.As(err, &failure):
			return held(engineHold(failure))
		case err != nil:
			return t, fault.New(fault.Unavailable, "a file could not be de-identified now")
		}
	}
	if newer != older {
		c := coveredBy(o, oldRec, newRec, scratch)
		if path, missed := c.firstMissed(left.original); missed {
			return held(tenant.QuarantineDeidFailed, map[string]string{"cause": TightenNeedsOriginal, "action": was[path]})
		}
		_, missed := c.firstMissed(left.stale)
		if _, maybe := c.firstMissed(cleanedPaths(oldRec)); maybe && !missed {
			// The older run may have cut the archive's own values alone, so it
			// is run again knowing them.
			again, err := read()
			if err != nil {
				return held(tenant.QuarantineDeidFailed, map[string]string{"cause": "unreadable"})
			}
			sure, err := apply(older, again)
			if err != nil {
				return t, fault.New(fault.Unavailable, "a file could not be de-identified now")
			}
			_, missed = c.firstMissed(cleanedPaths(sure))
		}
		if missed {
			return held(tenant.QuarantineDeidFailed, map[string]string{"cause": TightenOwnVersionFirst})
		}
		for _, path := range slices.Sorted(maps.Keys(left.unsure)) {
			if !c.has(path) {
				unjudged(left.unsure[path])
			}
		}
	}
	// unchanged answers for a file newer changes nothing in, once the terms of
	// its text lists are looked for in it: one may stand where no rule cuts.
	unchanged := func() (Tightened, error) {
		reason, details, err := listedTerm(ctx, file, ds, archivedRecord, newRec, oldRec, o, h.CharacterSet())
		if err != nil {
			return t, err
		}
		if reason != "" {
			return held(reason, details)
		}
		return t, nil
	}
	px := tightenPixels{o: o, older: oldRec, newer: newRec, archived: ds, scratch: scratch, h: h}
	if details, err := px.matched(ctx); err != nil {
		return t, err
	} else if details != nil {
		return held(tenant.QuarantineDeidFailed, details)
	}
	if px.filled() {
		if details, err := px.allow(ctx); err != nil {
			return t, err
		} else if details != nil {
			return held(tenant.QuarantineDeidFailed, details)
		}
	}
	// relabeled are the paths where newer writes a label or visit number
	// other than the one the archived file holds: the catalog's labels,
	// given in rec, are the series' now, so a file archived before a
	// relabel takes the new label even when older wrote the old one by the
	// same rule.
	relabeled := map[string]bool{}
	// leftHere are the paths newer changes for what the file still holds
	// alone, its rule there being older's.
	var leftHere []string
	gone := removedItems(newRec)
	for _, e := range newRec.Entries {
		labelWrite := e.Changed && templateActions[e.Action] && ruleWritesLabels(o.Rules, e.Rule)
		if labelWrite {
			relabeled[e.Path] = true
		}
		if !e.Changed || rerunRecord[e.Tag] && !strings.Contains(e.Path, "/") || standingCharset(ds, e) {
			continue
		}
		action := outcomeAction(scratch, e, gone, newRec.Written.Dummies)
		if left.original[e.Path] && identityActions[action] {
			return held(tenant.QuarantineDeidFailed, map[string]string{"cause": TightenNeedsOriginal, "action": action})
		}
		if was[e.Path] == action && !labelWrite {
			// An overlay's bit is left to what its description says, until
			// newer takes the description out (losesOverlayBit).
			if !left.stale[e.Path] && (!cutsAgain[action] || topPixelData(e) && !losesOverlayBit(ds, scratch)) {
				unjudged(left.unsure[e.Path])
				continue
			}
			leftHere = append(leftHere, e.Path)
		}
		switch {
		case e.Tag>>16 == 0x7FE0 && !strings.Contains(e.Path, "/"):
			// The image's pixels would change: an overlay embedded in them
			// cleared (PS3.5 8.1.2), made in the archived file only as a
			// reception makes it, over the pixels received.
			if e.Tag != pixelDataTag {
				return held(tenant.QuarantineDeidFailed, map[string]string{"cause": TightenPixelChanged, "path": e.Path})
			}
			if details, err := px.allow(ctx); err != nil {
				return t, err
			} else if details != nil {
				return held(tenant.QuarantineDeidFailed, details)
			}
		case px.recordsFill(e):
			// Burned In Annotation NO, which the engine writes of a fill
			// (PS3.15 E.3.1), allowed with the fill itself.
		case catalogElements[e.Tag] || e.Tag>>16 == 0x7FE0 || e.Tag>>16 == 0x0002:
			details := map[string]string{"cause": TightenCatalogElement}
			if tenant.ValidElementPath(e.Path) {
				details["path"] = e.Path
			}
			return held(tenant.QuarantineDeidFailed, details)
		case !tighteningActions[action] && !keyedTightening(o.Keyed, e.Path, e.Tag, action, was[e.Path]),
			templateActions[action] && !templateTightening(o, e.Rule, was):
			return held(tenant.QuarantineDeidFailed, map[string]string{"cause": TightenNeedsOriginal, "action": action})
		}
		t.Changes = append(t.Changes, Tightening{Path: e.Path, Tag: e.Tag, Action: e.Action})
	}
	if unsure, err := undecided(ctx, newer, o, oldRec, rec, leftHere, read); err != nil {
		if errors.As(err, &failure) {
			return held(engineHold(failure))
		}
		return t, fault.New(fault.Unavailable, "a file could not be explained now")
	} else if len(unsure) > 0 {
		return held(tenant.QuarantineDeidFailed, map[string]string{"cause": TightenNeedsOriginal})
	}
	t.Changes = px.withPixelData(t.Changes)
	if len(t.Changes) == 0 {
		return unchanged()
	}
	// The Patient ID newer leaves empty, absent or a dummy is the patient
	// label, as a reception under newer writes it (labelPatientID), so a
	// rewritten file still names its patient as the archive answers a
	// query, and comes back in. A Patient ID that ends as it is archived is
	// no change only when the archived value is one the archive wrote
	// itself: the label, under an older version after whose action a
	// reception writes it, or a hash or dummy (archiveOwnPatientID).
	// Otherwise the archived value is taken for the identifier received
	// (PS3.15 E.1), even when the label equals it (a patient relabeled to
	// it): the change stays, its value stays searched for, and the label
	// that holds it holds the file at the patient's level (labelsHold), as
	// a reception under newer holds it.
	dummies := append(slices.Clone(newRec.Written.Dummies), oldRec.Written.Dummies...)
	labelPatientID(scratch, dummies, o.PatientLabel)
	archivedID, hadID := patientIDOf(ds)
	newID, hasID := patientIDOf(scratch)
	archiveWrote := archivedID == "" || labelWritingActions[was[patientIDPath]] ||
		archiveOwnPatientID(was[patientIDPath], archivedID, dummies)
	t.Changes = slices.DeleteFunc(t.Changes, func(c Tightening) bool {
		return c.Path == patientIDPath && hadID == hasID && archivedID == newID && archiveWrote
	})
	if len(t.Changes) == 0 {
		return unchanged()
	}
	t.Changes = withStaleLabel(t.Changes, newRec.Entries, was[patientIDPath], archivedID, newID, hadID && hasID, o.PatientLabel, dummies)
	// A content item newer removes from its sequence (PS3.15 Table E.3.4-1)
	// is a change whose path ends in the item's index. The newer run's file
	// no longer holds it, so the items after it there are found one place
	// earlier (goneItems.compacted); the archived file's items are removed last,
	// so every other path still finds its element.
	var removed []string
	for _, c := range t.Changes {
		if removedItem(c.Path) {
			removed = append(removed, c.Path)
		}
	}
	taken := goneOf(removed)
	for _, c := range t.Changes {
		if removedItem(c.Path) {
			continue
		}
		parent, at, ok := locate(ds, c.Path)
		if !ok {
			continue
		}
		parent.Remove(at)
		if sp, sat, sok := locate(scratch, taken.compacted(c.Path)); sok {
			if elem, has := sp.Get(sat); has {
				if err := parent.Add(elem); err != nil {
					return t, fault.Wrap(fault.Internal, err, "a tightened element cannot be set")
				}
			}
		}
	}
	if err := taken.removeFrom(ds); err != nil {
		return held(tenant.QuarantineDeidFailed, map[string]string{"cause": "unwritable"})
	}
	px.dropOffsetTable(ds)
	// A Patient ID no change touched but archived empty or a dummy (a label
	// a reception did not write, past the length an older build wrote)
	// takes the label too, now that the file is rewritten.
	labelPatientID(ds, dummies, o.PatientLabel)
	for _, mt := range []tag.Tag{tag.New(0x0012, 0x0062), tag.New(0x0012, 0x0063), tag.New(0x0012, 0x0064)} {
		if elem, has := scratch.Get(mt); has {
			if err := ds.Add(elem); err != nil {
				return t, fault.Wrap(fault.Internal, err, "the method record cannot be set")
			}
		}
	}
	seriesUID, _ := h.UID(header.SeriesUID)
	if cause, err := keepArchivedRecord(ctx, ds, archivedRecord, px.allowed && px.filled(), &newRec.Written, o, seriesUID); err != nil {
		return t, err
	} else if cause != "" {
		return held(tenant.QuarantineDeidFailed, map[string]string{"cause": cause})
	}
	for _, c := range t.Changes {
		switch c.Tag {
		case 0x0008103E, 0x00080060, 0x00200011:
			if !strings.Contains(c.Path, "/") {
				t.Catalog = append(t.Catalog, CatalogValue{Tag: c.Tag, Value: dsUID(ds, tag.Tag(c.Tag))})
			}
		}
	}
	needles := tightenNeedles(newRec.Needles, t.Changes)
	// A label newer writes over a value older wrote itself (an earlier
	// label, a code, a constant) replaces the archive's own value, not one
	// received: the archived value is not searched for, so a new label that
	// holds the old one ("sub-01" become "sub-01b") is not taken for it. A
	// value older kept as received stays searched for, everywhere.
	needles = slices.DeleteFunc(needles, func(n engine.Needle) bool {
		return relabeled[n.Path] && left.wroteOwn[n.Path]
	})
	if id, ok := patientIDOf(ds); ok && o.PatientLabel != "" && id == PatientIDOfLabel(o.PatientLabel) &&
		archiveOwnPatientID(was[patientIDPath], archivedID, dummies) {
		// The Patient ID the newer version emptied now holds the patient
		// label. The value it held is the archived one, the archive's own (a
		// keyed hash the older version made, or a dummy), and a naming rule
		// may have made the label from that same value ("pat-{#PatientID}"):
		// the label is the archive's own identifier, in every path and
		// answer, and a reception under the newer version writes it alike, so
		// the value it holds is not searched for as left behind. Any other
		// archived Patient ID is taken for the identifier received (PS3.15
		// E.1): it stays searched for everywhere, the label written in its
		// place included.
		needles = slices.DeleteFunc(needles, func(n engine.Needle) bool {
			return n.Path == patientIDPath && n.Value != "" && strings.Contains(id, n.Value)
		})
	}
	// The labels are searched for the values taken out, as a reception
	// under the newer version searches the labels it makes before it writes
	// the patient label into the file (labelResidual): a label that holds
	// one would carry it into every path, answer and Patient ID. The
	// re-run does not know the naming rule the others were made by, so they
	// are searched whatever it was.
	path, given := label.Path{Patient: o.PatientLabel, Study: o.StudyLabel, Series: o.SeriesLabel}, givenLabels{patient: o.GivenPatient, study: o.GivenStudy}
	level, kind := givenResidual(given, path, needles)
	if level == "" {
		level, kind = labelsHold(given.made(path), needles)
	}
	if level != "" && onlyStaleLabel(t.Changes, leftHere, was[patientIDPath]) {
		// Newer changes nothing but the label a reception writes in Patient
		// ID, and one that holds the value there cannot be told from a label
		// made of the identifier received: the file stays as it is, as after
		// a patient renamed from pat-1 to pat-12, and is counted.
		t.Changes, t.Catalog = nil, nil
		unjudged("label")
		if ds, err = read(); err != nil {
			return held(tenant.QuarantineDeidFailed, map[string]string{"cause": "unreadable"})
		}
		return unchanged()
	}
	if level != "" {
		return held(tenant.QuarantineResidualValue, map[string]string{"path": level, "kind": kind})
	}
	grow := px.grown()
	written := int64(len(file)) + grow + trialWriteHeadroom
	if o.Memory != nil {
		release, err := o.Memory.Reserve(ctx, trialBytes(len(file), grow, check.Reservation(ctx, written, largestText(ds), needles, h.CharacterSet())))
		if reason, details, isHold := checkHold(err); isHold {
			return held(reason, details)
		} else if err != nil {
			return t, fault.New(fault.Unavailable, "a file could not be tightened now")
		}
		defer release()
	}
	mem := &memFile{b: make([]byte, 0, written)}
	if err := writeDataset(mem, ds, h.TransferSyntaxUID, source, littleEndian); err != nil {
		if errors.Is(err, engine.ErrPixelsUndecodable) {
			// A frame did not decode as the fill wrote it: held as at
			// reception, and nothing written in part.
			return held(tenant.QuarantineDeidFailed, pixelHold)
		}
		return held(tenant.QuarantineDeidFailed, map[string]string{"cause": "unwritable"})
	}
	out := mem.b
	bound := 2*int64(len(file)) + o.HeaderLimit + grow
	if _, err := o.Check(bound).CheckWritten(ctx, bytes.NewReader(out), int64(len(out)), needles, newRec.Written, h.CharacterSet()); err != nil {
		if reason, details, isHold := checkHold(err); isHold {
			return held(reason, details)
		}
		return t, fault.New(fault.Unavailable, "a tightened file could not be checked now")
	}
	if _, err := header.ReadWithin(bytes.NewReader(out), int64(len(out)), int64(len(out))+o.HeaderLimit); err != nil {
		return held(tenant.QuarantineDeidFailed, map[string]string{"cause": "after_unreadable"})
	}
	t.Written = out
	t.Unnamed, t.UnnamedOver = unnamedOf(newRec)
	return t, nil
}

// patientIDPath is the path of the top-level Patient ID, as
// engine.Entry.Path writes it.
const patientIDPath = "00100020"

// patientIDOf returns a data set's top-level Patient ID without its padding,
// and whether it holds one.
func patientIDOf(ds *dataset.Dataset) (string, bool) {
	elem, ok := ds.Get(tag.Tag(patientIDTag))
	if !ok {
		return "", false
	}
	b, _ := elem.Bytes()
	return strings.TrimRight(string(b), "\x00 "), true
}

// tightenNeedles keeps of the newer version's needles those of the elements
// it tightens, and its text lists: the other values the run removed or
// replaced are the archived file's own, kept by the older version's decision.
func tightenNeedles(all engine.Needles, changes []Tightening) engine.Needles {
	changed := make(map[string]bool, len(changes))
	for _, c := range changes {
		changed[c.Path] = true
	}
	var out engine.Needles
	for _, n := range all {
		keep := n.Kind == engine.NeedleList || changed[n.Path]
		// Or what holds its element changed.
		for i := 0; i < len(n.Path) && !keep; i++ {
			keep = (n.Path[i] == '/' || n.Path[i] == '[') && changed[n.Path[:i]]
		}
		if keep {
			out = append(out, n)
		}
	}
	return out
}
