// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"math/big"
	"slices"
	"strings"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// What an archived file still holds that the version that made it takes
// out. A profile version's rules never change, but the program that runs
// them does: a later build may find text an earlier one let through (a
// report's item, a list's term in a form not matched before). So the older
// version is run again over its own archived file, and what it changes says
// what is left, once the values it wrote itself are told apart: over a hash,
// a remapped UID or a shifted date every run makes another value, and none
// of those is a leftover.

// leftovers is what the older version's run over its own archived file
// shows of that file, by engine.Entry.Path.
type leftovers struct {
	// was is the older version's action at each path; an element removed
	// unless its IOD requires it that keeps a UID is "uid", as the UID
	// fallback makes it (outcomeAction).
	was map[string]string
	// stale are the paths that hold what the version takes out.
	stale map[string]bool
	// original are the paths of a hash or a remapped UID whose archived
	// value has not the form either is written in, and of a shifted date in
	// a file that records no date shifted: what stands there is the value
	// received. The archive's own values are told from it (forgetJoined).
	original map[string]bool
	// uids are the values of original's UIDs, by path.
	uids map[string][]string
	// wroteOwn are the paths where the version's replace or set wrote the
	// archived value (ruleWritesOwn).
	wroteOwn map[string]bool
	// own are the paths whose archived value the archive made: a hash, a
	// remapped UID, a shifted date, a code, a constant, a dummy or a label.
	// None is a value of the original, so clean cuts none of them from text
	// (engine.Reception.Own).
	own map[string]bool
	// unsure are the actions, by path, after which the archived value has no
	// form to be told by (a shifted date, a looked-up code, a value made by
	// a template of hashes, a hash with no digit, a bit cleared under a
	// description the version keeps): each is left as archived, and the
	// caller is told so (Tightened.Unjudged).
	unsure map[string]string
	// cleaned reports that the run changed an element by clean, which may
	// be the archive's own values found in its text and nothing left.
	cleaned bool
}

// cutsAgain are the actions a run over text or a value they already worked
// on leaves as it is, so one that changes the element found something the
// archived file still holds: a part to cut, or a value not made coarse yet.
var cutsAgain = map[string]bool{"clean": true, "redact": true, "generalize": true}

// identityActions are the actions that write a value made with a key or a
// table of the tenant: run over their own result they make another value,
// which says nothing of the file.
var identityActions = map[string]bool{"hash": true, "uid": true, "shift": true, "lookup": true}

// leftoversOf reads the older version's run r over the archived file:
// archived is the file as archived, after the data set the run left.
func leftoversOf(o TightenOptions, archived, after *dataset.Dataset, r *engine.Record) leftovers {
	l := leftovers{was: make(map[string]string, len(r.Entries)), stale: map[string]bool{}, original: map[string]bool{},
		uids: map[string][]string{}, wroteOwn: map[string]bool{}, own: map[string]bool{}, unsure: map[string]string{}}
	gone := removedItems(r)
	// Every shift writes MODIFIED there (PS3.15 E.3.6), so a file without it
	// had no date shifted, and each date the version shifts is the one
	// received.
	shifted := dsUID(archived, tag.Tag(temporalTag)) == "MODIFIED"
	for _, e := range r.Entries {
		act := outcomeAction(after, e, gone, r.Written.Dummies)
		l.was[e.Path] = act
		wrote := templateActions[e.Action] && ruleWritesOwn(o.OlderRules, e.Rule)
		l.wroteOwn[e.Path] = wrote
		if !e.Changed || rerunRecord[e.Tag] && !strings.Contains(e.Path, "/") || standingCharset(archived, e) {
			continue
		}
		switch {
		case topPixelData(e):
			// An embedded overlay's bit, which the engine clears wherever the
			// header describes one, cleared already or not (PS3.5 8.1.2).
			if l.stale[e.Path] = losesOverlayBit(archived, after); !l.stale[e.Path] {
				l.unsure[e.Path] = act
			}
		case act == "clean":
			l.cleaned = true
		case act == "remove", act == "empty", cutsAgain[act]:
			l.stale[e.Path] = true
		case act == "dummy", act == "remove_unless_required":
			l.stale[e.Path] = !heldDummy(archived, after, e.Path, gone)
			l.own[e.Path] = !l.stale[e.Path]
		case act == "replace" || act == "set":
			// A constant over another value. A label is compared with the
			// catalog's (ruleWritesLabels). A template's hashes are made of
			// values as received, so what it makes now says nothing of the
			// value there, which is not taken for the archive's own either.
			if wrote && !ruleWritesLabels(o.OlderRules, e.Rule) {
				if ruleWritesHashes(o.OlderRules, e.Rule) {
					l.unsure[e.Path], l.wroteOwn[e.Path] = "replace", false
				} else {
					l.stale[e.Path] = true
				}
			}
		case act == "hash":
			made, sure := madeByHash(archived, e.Path)
			l.original[e.Path] = !made
			if made && !sure {
				l.unsure[e.Path] = act
			}
		case act == "uid":
			if left := originalUIDs(archived, e.Path); len(left) > 0 {
				l.original[e.Path], l.uids[e.Path] = true, left
			}
		case act == "shift" && !shifted:
			l.original[e.Path] = true
		case act == "shift", act == "lookup":
			l.unsure[e.Path] = act
		}
		if identityActions[act] {
			l.own[e.Path] = !l.original[e.Path]
		}
	}
	for path, wrote := range l.wroteOwn {
		l.wroteOwn[path] = wrote && !l.stale[path]
		l.own[path] = l.own[path] || l.wroteOwn[path]
	}
	if labelStands(archived, after, r.Written.Dummies, o.PatientLabel) {
		l.stale[patientIDPath], l.own[patientIDPath] = false, true
	}
	return l
}

// temporalTag is Longitudinal Temporal Information Modified (0028,0303).
const temporalTag = 0x00280303

// topPixelData reports whether e is of the image's own pixels.
func topPixelData(e engine.Entry) bool { return e.Tag>>16 == 0x7FE0 && !strings.Contains(e.Path, "/") }

// losesOverlayBit reports whether the archived file describes an overlay by
// its bit (Overlay Bits Allocated and Overlay Bit Position, 60xx,0100 and
// 0102) that the data set a run left does not. An overlay's description goes
// with its data, so a file a run cleared holds none, unless a rule keeps it:
// then the header says the same before and after the bit was cleared. Once it
// is gone nothing says the bit may still hold an overlay (PS3.5 8.1.2).
func losesOverlayBit(archived, after *dataset.Dataset) bool {
	describes := func(ds *dataset.Dataset, g uint16) bool {
		_, allocated := ds.Get(tag.New(g, 0x0100))
		_, position := ds.Get(tag.New(g, 0x0102))
		return allocated && position
	}
	return slices.ContainsFunc(archived.Tags(), func(t tag.Tag) bool {
		g := t.Group()
		return g&0xFF00 == 0x6000 && g%2 == 0 && t.Element() == 0x0102 && describes(archived, g) && !describes(after, g)
	})
}

// charsetTag is Specific Character Set (0008,0005).
const charsetTag = 0x00080005

// standingCharset reports whether e is the engine's own work on the archived
// file's top-level Specific Character Set where the file declares ISO_IR
// 192: the engine removes every declaration and writes that one back when
// text outside the default repertoire is left. It is true of a file with no
// such text left too (PS3.5 6.1.2.3), so it stays as archived.
func standingCharset(archived *dataset.Dataset, e engine.Entry) bool {
	return e.Tag == charsetTag && !strings.Contains(e.Path, "/") && dsUID(archived, tag.Tag(charsetTag)) == "ISO_IR 192"
}

// labelStands reports whether the archived Patient ID is the patient label
// where a reception under the version whose run left after writes it
// (labelPatientID): the archive's own value, and nothing left.
func labelStands(archived, after *dataset.Dataset, dummies []string, patientLabel string) bool {
	id, ok := patientIDOf(archived)
	if !ok || patientLabel == "" || id != PatientIDOfLabel(patientLabel) {
		return false
	}
	now, _ := patientIDOf(after)
	return now == "" || slices.Contains(dummies, now)
}

// heldDummy reports whether the archived element at path already holds the
// dummy the run wrote there, or nothing. gone are the items the run removed
// (removedItems). An element the run took out, emptied or left with no
// items held a value.
func heldDummy(archived, after *dataset.Dataset, path string, gone goneItems) bool {
	had, ok := valueAt(archived, path)
	if ok && len(had) == 0 {
		return true
	}
	now, still := valueAt(after, gone.compacted(path))
	// Without the padding of an even length (PS3.5 6.2).
	return ok && still && bytes.Equal(bytes.TrimRight(had, "\x00 "), bytes.TrimRight(now, "\x00 "))
}

// valueAt returns the bytes of the element at path, and false when it is
// absent or holds none, as a sequence does.
func valueAt(ds *dataset.Dataset, path string) ([]byte, bool) {
	parent, at, ok := locate(ds, path)
	if !ok {
		return nil, false
	}
	elem, ok := parent.Get(at)
	if !ok {
		return nil, false
	}
	return elem.Bytes()
}

// removedItems are the sequence items a run removed, in the file as it was
// before the run.
func removedItems(r *engine.Record) goneItems {
	var out []string
	for _, e := range r.Entries {
		if e.Changed && removedItem(e.Path) {
			out = append(out, e.Path)
		}
	}
	return goneOf(out)
}

// outcomeAction is the action an entry's element was given: its own, but
// "uid" for an element removed unless its IOD requires it that the run left
// with a UID, the outcome of that action's UID fallback for an element of
// Type 1 (PS3.15 E.1.1, X/Z/U*). after is the data set the run left and gone
// the items it removed (removedItems); dummies are those the run wrote, which
// that action's dummy fallback leaves. A UID made so is keyed, as every
// other, and must not be made again from itself.
func outcomeAction(after *dataset.Dataset, e engine.Entry, gone goneItems, dummies []string) string {
	if e.Action != "remove_unless_required" || e.VR != "UI" || !e.Changed {
		return e.Action
	}
	if parent, at, ok := locate(after, gone.compacted(e.Path)); ok {
		if u := dsUID(parent, at); u != "" && !slices.Contains(dummies, u) {
			return "uid"
		}
	}
	return e.Action
}

// ruleWritesHashes reports whether rule (an index into rules) replaces or
// sets by a template with a hashed placeholder.
func ruleWritesHashes(rules []*v1.ExpandedRule, rule int) bool {
	if rule < 0 || rule >= len(rules) {
		return false
	}
	act := rules[rule].GetRule().GetAction()
	return len(engine.Placeholders(act.GetReplace().GetTemplate()+act.GetSet().GetTemplate())) > 0
}

// madeByHash reports whether the archived element at path holds what the
// hash action writes (naming.HashText, in upper case for a CS alone, as
// PS3.5 6.2 allows that VR no lower case): a value of another form was left
// by a build that did not hash it. sure is false for a value of that form
// with no digit, which a word received may have ("garciamartinezjo"); about
// one hash in thirty has none either.
func madeByHash(ds *dataset.Dataset, path string) (made, sure bool) {
	parent, at, ok := locate(ds, path)
	if !ok {
		return true, true
	}
	v := dsUID(parent, at)
	if v == "" {
		return true, true
	}
	if elem, has := parent.Get(at); has && string(elem.GetVR()) == "CS" {
		if v != strings.ToUpper(v) {
			return false, true
		}
		v = strings.ToLower(v)
	}
	return naming.IsHashText(v), strings.ContainsAny(v, "234567")
}

// originalUIDs returns the UIDs of the archived element at path that a UID
// remapping did not write: neither registered by the standard, which it
// leaves, nor of its form (engine.RemapUID).
func originalUIDs(ds *dataset.Dataset, path string) []string {
	parent, at, ok := locate(ds, path)
	if !ok {
		return nil
	}
	var out []string
	for _, u := range strings.Split(dsUID(parent, at), `\`) {
		if u = strings.TrimSpace(u); u != "" && !engine.Registered(u) && !remappedForm(u) {
			out = append(out, u)
		}
	}
	return out
}

// remappedForm reports whether u has the form of a remapped UID
// (engine.RemapUID): "2.25." and the decimal of a UUID of version 8 and
// variant 10 (RFC 9562 5.8, PS3.5 B.2).
func remappedForm(u string) bool {
	digits, ok := strings.CutPrefix(u, "2.25.")
	if !ok || digits == "" || digits[0] == '0' || strings.Trim(digits, "0123456789") != "" {
		return false
	}
	n, ok := new(big.Int).SetString(digits, 10)
	if !ok || n.BitLen() > 128 {
		return false
	}
	var b [16]byte
	n.FillBytes(b[:])
	return b[6]>>4 == 8 && b[8]>>6 == 2
}

// frameOfReferenceTags name a frame of reference (PS3.3 C.7.4.1,
// C.8.8.5): a result filed in a study archived as received keeps that
// study's (engine.Reception.Archived), and no catalog holds it by itself.
var frameOfReferenceTags = map[string]bool{"00200052": true, "30060024": true}

// forgetJoined takes out of l.original the UIDs a result filed in a study
// archived as received keeps because they are that study's own
// (engine.Reception.Archived): those o.AsReceivedUIDs finds in the archive,
// and the frame of reference of a file that holds one. An error is a
// database that does not answer.
func (l *leftovers) forgetJoined(ctx context.Context, o TightenOptions) error {
	if len(l.uids) == 0 || o.AsReceivedUIDs == nil {
		return nil
	}
	var all []string
	for _, us := range l.uids {
		all = append(all, us...)
	}
	slices.Sort(all)
	held, err := o.AsReceivedUIDs(ctx, slices.Compact(all))
	if err != nil {
		return err
	}
	for path, us := range l.uids {
		last := path[strings.LastIndexByte(path, '/')+1:]
		if len(held) > 0 && frameOfReferenceTags[last] || !slices.ContainsFunc(us, func(u string) bool { return !held[u] }) {
			l.original[path], l.own[path] = false, true
		}
	}
	return nil
}

// undecided returns those of paths, elements newer takes out only because
// the archived file still holds them, whose decision rests on a condition
// the archive can no longer answer (o.Judgeable): one the deciding rule
// reads, or one of a rule not applied for its conditions alone that would
// have let more through. The file as received may have been decided
// otherwise, so what stands there may be what the version keeps, and
// nothing says so but the original. ds is a data set to run newer over and
// throw away, read only when a rule has such a condition.
func undecided(ctx context.Context, newer *engine.Engine, o TightenOptions, older *engine.Record, rec engine.Reception, paths []string,
	read func() (*dataset.Dataset, error)) ([]string, error) {
	if len(paths) == 0 || o.Judgeable == nil {
		return nil, nil
	}
	kept := map[uint32]bool{}
	for _, e := range older.Entries {
		if e.Action == "keep" && !strings.Contains(e.Path, "/") {
			kept[e.Tag] = true
		}
	}
	unknown := map[int]bool{}
	for i, r := range o.Rules {
		for _, c := range r.GetRule().GetWhen() {
			if !o.Judgeable(c.GetSubject(), kept) {
				unknown[i] = true
			}
		}
	}
	if len(unknown) == 0 {
		return nil, nil
	}
	ds, err := read()
	if err != nil {
		return nil, err
	}
	explained, err := newer.Explain(ctx, ds, rec)
	if err != nil {
		return nil, err
	}
	asked := make(map[string]bool, len(paths))
	for _, p := range paths {
		asked[p] = true
	}
	var out []string
	for _, x := range explained {
		if !asked[x.Entry.Path] {
			continue
		}
		if unknown[x.Entry.Rule] || slices.ContainsFunc(x.Others, func(other engine.Other) bool {
			return other.WhyNot == engine.WhyConditions && unknown[other.Rule] && !tightensAlike(o.Rules, other.Rule, x.Entry.Rule)
		}) {
			out = append(out, x.Entry.Path)
		}
	}
	return out, nil
}

// tightensAlike reports whether rule other, had it decided, lets through no
// more than rule decided, so taking out what decided does is right whichever
// holds.
func tightensAlike(rules []*v1.ExpandedRule, other, decided int) bool {
	return other >= 0 && other < len(rules) && decided >= 0 && decided < len(rules) &&
		profile.AtLeastAsStrict(rules[other].GetRule().GetAction(), rules[decided].GetRule().GetAction())
}

// listedTerm looks for the terms of newer's text lists (engine.NeedleList) in
// an archived file it changes nothing in, as the check after looks for them
// in one it writes: a list may hold a term the archived file has where no
// rule cuts it, and the file is then not what a reception under newer
// archives. It answers the reason and details of a hold, "" for none; a
// version with no list costs nothing. An error is a cause that is not the
// file's.
func listedTerm(ctx context.Context, file []byte, ds *dataset.Dataset, was archivedRecord, newer, older *engine.Record, o TightenOptions,
	charset *string) (tenant.QuarantineReason, map[string]string, error) {
	var lists engine.Needles
	for _, n := range newer.Needles {
		if n.Kind == engine.NeedleList {
			lists = append(lists, n)
		}
	}
	if len(lists) == 0 {
		return "", nil, nil
	}
	size := int64(len(file))
	if o.Memory != nil {
		release, err := o.Memory.Reserve(ctx, trialBytes(len(file), 0, check.Reservation(ctx, size, largestText(ds), lists, charset)))
		if reason, details, isHold := checkHold(err); isHold {
			return reason, details, nil
		} else if err != nil {
			return "", nil, fault.New(fault.Unavailable, "a file could not be checked now")
		}
		defer release()
	}
	written := engine.Written{Method: strings.Join(was.values, `\`), MethodCodes: methodCodes(ds),
		Dummies: append(slices.Clone(newer.Written.Dummies), older.Written.Dummies...)}
	_, err := o.Check(size+o.HeaderLimit).CheckWritten(ctx, bytes.NewReader(file), size, lists, written, charset)
	if reason, details, isHold := checkHold(err); isHold {
		return reason, details, nil
	} else if err != nil {
		return "", nil, fault.New(fault.Unavailable, "a file could not be checked now")
	}
	return "", nil, nil
}
