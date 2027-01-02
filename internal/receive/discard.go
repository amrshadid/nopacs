// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sr"

	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A receiver's discard rules, on the way of a landed file:
//
//	landed -> check: judged once -> kept: recorded or held as any file
//	                             -> dropped: its count is written
//	                                         (tenant.Discarding.RecordDiscards),
//	                                         then its bytes are removed,
//	                                         then its place is forgotten
//
// What a crash leaves at each step, for a file its sender was answered
// about, and what the next start does with it:
//
//   - before the count: the file landed with no row and no trace. It is
//     judged again by the rules the receiver runs then, and counted once; but
//     one that came by STOW-RS, whose sender is told of each file, is judged
//     only when it was told dropped (toldKept);
//   - after the count, before the removal: the file landed, and the trace
//     of its place. It is removed, not judged and not counted again;
//   - after the removal: the trace alone, which is removed.
//
// So no file is dropped without its count, and none is counted twice but
// where a power loss undoes the removal of a file whose trace is gone
// already (incoming.Area.Remove is not synced): it is judged, and counted,
// again.

// errNoCaller refuses the AE titles of a file a start found: they were known
// to the association that brought it, and are kept with its row, which it
// does not have. A condition that reads them cannot be evaluated then, so it
// drops nothing; read as absent, a condition that denies one would hold.
var errNoCaller = errors.New("receive: the file's association is not known any more")

// judgedByRules reports whether the receiver's discard rules judge the file: any
// file that arrived, once. A file a person released from quarantine is not,
// nor one the archive's own transfer copied from another tenant, nor one
// judged before and kept, whose sender or person may have been told so.
func (l landed) judgedByRules(rcv tenant.Receiver) bool {
	return len(rcv.Routing.Discard) > 0 && l.releasedFrom == "" && !l.kept && (!l.told.transfer || l.told.Pulled)
}

// toldKept reports whether a file a start found with no row may be one its
// sender was told is kept: it came to a receiver whose senders are told of each
// file by itself (STOW-RS, PS3.18 10.5.3), and no mark beside it says it was to
// be dropped (incoming.Area.MarkDropped). No discard rule drops such a file, by
// whatever version the receiver runs since. The mark is on the files dropped,
// so one that is kept costs nothing, and one lost keeps the file.
func (p *Pipeline) toldKept(rcv tenant.Receiver, l landed) bool {
	return l.found && rcv.Type == tenant.ReceiverSTOW && !p.area.MarkedDropped(l.file.Path)
}

// appliedNote reports whether the data set, a file of the SOP Class class, is
// a rejection note the receiver's policy applies (IHE RAD-66): no discard rule
// judges it, since dropped it would leave the images it rejects in use. So is
// one that cannot be read whole but whose title says it is one, or whose title
// cannot be told (noteTitle) at a receiver that applies any note of the caller:
// it is archived, and recorded as not applied. The
// caller of a file a start found is not known, so its title alone says so.
func appliedNote(rcv tenant.Receiver, l landed, class string, ds *dataset.Dataset) bool {
	policy := rcv.RejectionsOf()
	if policy == nil || class != sr.KeyObjectSelectionSOPClassUID {
		return false
	}
	kos, err := sr.ReadKeyObjectSelection(ds, sr.KeyObjectSelectionOptions{MaxReferences: tenant.MaxRejectionTargets})
	allowed := func(title tenant.RejectionTitle) bool {
		return policy.Allows(rcv.Type, l.caller, title) == "" || l.found && slices.Contains(policy.Titles, title)
	}
	var code *sr.Code
	if err == nil {
		code = kos.Title
	} else if code = noteTitle(ds); code == nil {
		return slices.ContainsFunc(policy.Titles, allowed)
	}
	return isNoteTitle(code) && allowed(tenant.RejectionTitle(code.Value))
}

// judgeDiscard evaluates the receiver's discard rules over the landed file
// whose header h is. It returns the first rule that holds, or nil, and the
// names of the rules that could not be evaluated. A header that cannot be
// read as a data set, or whose elements may not be where they were read
// (header.Misplaced), makes every rule one that could not, as does a file
// whose sender may have been told it is kept (toldKept): the file is kept.
func (p *Pipeline) judgeDiscard(rcv tenant.Receiver, l landed, h *header.Header) (*tenant.DiscardRule, []string) {
	c := p.rules(rcv.Routing)
	all := func() []string {
		names := make([]string, 0, len(rcv.Routing.Discard))
		for _, d := range rcv.Routing.Discard {
			names = append(names, d.Name)
		}
		return names
	}
	if p.toldKept(rcv, l) || h.Misplaced() {
		return nil, all()
	}
	f, _, err := p.area.Open(l.file.Path)
	if err != nil {
		return nil, all()
	}
	defer func() { _ = f.Close() }()
	ds, _, _, err := h.Dataset(f)
	if err != nil {
		return nil, all()
	}
	if class, _ := h.UID(header.SOPClassUID); appliedNote(rcv, l, class, ds) {
		return nil, nil
	}
	// The library holds every number little endian, whatever the file's byte
	// order is.
	in := query.Input{Dataset: ds, Catalog: tenant.RouteCatalog(l.caller), Now: p.now()}
	if l.found {
		in.Catalog = func(string) (string, bool, error) { return "", false, errNoCaller }
	}
	ev := c.EvaluateDiscard(in)
	var unjudged []string
	for _, i := range append(ev.Unusable, ev.Unknown...) {
		unjudged = append(unjudged, c.DiscardRule(i).Name)
	}
	if ev.Rule < 0 {
		return nil, unjudged
	}
	rule := c.DiscardRule(ev.Rule)
	return &rule, unjudged
}

// placing is the placing UIDs of a file in the form its receiver keeps them
// in, and why a receiver that joins results to archived studies would not
// join it, empty for a file it joins and at a receiver that does not.
type placing struct {
	study, series, instance string
	refused                 string
}

// place returns the placing UIDs of the file whose header is h, of the study
// given (headerStudy), as the rows of the receiver hold them: as received, or
// remapped with keys at a receiver that de-identifies, but for the study of a
// result it joins.
func (p *Pipeline) place(ctx context.Context, rcv tenant.Receiver, l landed, h *header.Header, study fileStudy, keys engine.Keys) (placing, error) {
	class, _ := h.UID(header.SOPClassUID)
	var at placing
	at.study = study.asReceived
	at.series, _ = h.UID(header.SeriesUID)
	at.instance, _ = h.UID(header.SOPInstanceUID)
	if !rcv.Deidentifies() {
		return at, nil
	}
	joined := false
	if rcv.JoinArchived && l.releasedFrom == "" && (p.seams.notesUnseen || !rejectionTitled(class, h)) {
		// A result of an application (a segmentation, a report, a secondary
		// capture) names its source study by the UIDs the archive gave it;
		// filed there, its rows hold that Study Instance UID as it is, and
		// its own series and instance remapped, so a result is always a new
		// series of the study and never lands in a source series (IHE RAD
		// AI Results). A release of a refused join files the file as a new
		// study, as every file of this receiver otherwise; so is a rejection
		// note (rejectionTitled).
		j, err := p.landingJoin(ctx, at.study, at.instance)
		if err != nil {
			return placing{}, err
		}
		at.refused, joined = j.Cause, j.Cause == ""
	}
	if !joined {
		at.study = study.remapped
	}
	at.series, at.instance = remapPlacingUID(keys, at.series), remapPlacingUID(keys, at.instance)
	return at, nil
}

// dropBy returns the decision that drops the file by the rule. trace says an
// MPPS of the tenant may name it.
func (p *Pipeline) dropBy(rcv tenant.Receiver, l landed, rule tenant.DiscardRule, at placing, trace bool) decision {
	d := &tenant.DiscardedFile{Receiver: rcv.Name, Version: rcv.Routing.Version, Rule: rule.Name, Reason: rule.Reason,
		StudyUID: at.study, Size: l.file.Size, Incoming: l.file.Path}
	if trace {
		d.Trace, d.SeriesUID, d.SOPInstanceUID = true, at.series, at.instance
	}
	return decision{drop: d}
}

// decide checks a landed file (check) and keeps with it what its receiver's
// discard rules made of it, so a file checked again (its row not written, its
// reception closed) is not judged again: one that was kept stays kept, and
// one that is dropped is dropped by the same rule, whatever rule set the
// receiver runs by then.
func (p *Pipeline) decide(ctx context.Context, l *landed) (decision, error) {
	if l.drop != nil {
		return decision{drop: l.drop}, nil
	}
	d, err := p.check(ctx, *l)
	if d.study.known() {
		// Kept when a later check learns less: the file's bytes do not change.
		l.study = d.study
	}
	if err != nil {
		return decision{}, err
	}
	if len(d.unjudged) > 0 {
		l.unjudged = d.unjudged
		p.log.Warn("a discard rule could not be evaluated over a file, which is kept", "receiver", l.receiver, "rule", d.unjudged[0].Rule)
	}
	l.drop, l.kept = d.drop, d.drop == nil
	return d, nil
}

// unjudgedBy returns the count of a file kept though the rules named could
// not be evaluated over it, by the study its decision placed it in; none for
// a file whose record names no study.
func unjudgedBy(rcv tenant.Receiver, rules []string, d decision) []tenant.UnjudgedFile {
	study := ""
	switch {
	case d.received != nil:
		study = d.received.StudyUID
	case d.hold != nil:
		study = d.hold.StudyUID
	case d.drop != nil:
		study = d.drop.StudyUID
	}
	if study == "" {
		return nil
	}
	out := make([]tenant.UnjudgedFile, 0, len(rules))
	for _, name := range rules {
		out = append(out, tenant.UnjudgedFile{Receiver: rcv.Name, Version: rcv.Routing.Version, Rule: name, StudyUID: study})
	}
	return out
}

// countUnjudged writes the counts of the files the items name, once for each
// file however often its row is written again. The files are kept either way:
// a count that cannot be written is logged and lost.
func (p *Pipeline) countUnjudged(ctx context.Context, files []tenant.UnjudgedFile) {
	for len(files) > 0 {
		n := min(len(files), tenant.MaxDiscardBatch)
		if err := p.store.RecordUnjudged(ctx, files[:n], p.now()); err != nil {
			p.log.Warn("files kept because a discard rule could not be evaluated were not counted", "files", n, "reason", safe(err))
		}
		files = files[n:]
	}
}

// writeDrops records the files dropped, then removes their bytes, then
// forgets their places. A count that cannot be written leaves the files on
// the retry list, their bytes kept, their rule decided; one the database
// refuses as it is, which no retry changes, keeps the file: it is taken in as
// one no rule dropped.
func (b *batcher) writeDrops(ctx context.Context, items []batchItem) {
	p := b.p
	files := make([]tenant.DiscardedFile, len(items))
	for i, it := range items {
		files[i] = *it.d.drop
	}
	p.at("batch.before-drop")
	err := p.store.RecordDiscards(ctx, p.cfg.Tenant, files, p.now())
	if fault.KindOf(err) == fault.Invalid {
		if len(items) > 1 {
			for _, it := range items {
				b.writeDrops(ctx, []batchItem{it})
			}
			return
		}
		p.log.Error("the record of a dropped file was refused by the database; the file is kept", "reason", safe(err))
		l := items[0].l
		l.drop, l.kept = nil, true
		b.later(l, items[0].since)
		return
	}
	if err != nil {
		p.log.Warn("dropped files could not be recorded; they are kept and tried again", "files", len(items), "reason", safe(err))
		for _, it := range items {
			b.retryItem(it)
		}
		return
	}
	p.at("batch.after-drop")
	p.wake()
	landed := make([]landed, len(items))
	for i, it := range items {
		landed[i] = it.l
		it.l.quota.release()
	}
	p.letDropped(ctx, landed)
}

// letDropped removes the bytes of files whose drop is recorded, and forgets
// the places of those removed. A file that cannot be removed keeps its trace,
// so the next start removes it and judges it no more.
func (p *Pipeline) letDropped(ctx context.Context, files []landed) {
	places := make([]string, 0, len(files))
	for _, l := range files {
		p.stats.Dropped.add(l.receiver)
		if err := p.area.Remove(l.file.Path); err != nil {
			p.log.Warn("the bytes of a dropped file could not be removed; a restart removes them", "reason", safe(err))
			continue
		}
		places = append(places, l.file.Path)
	}
	p.at("drop.removed")
	if err := p.store.ForgetDiscarded(ctx, places); err != nil {
		p.log.Warn("the places of dropped files could not be forgotten; a restart forgets them", "files", len(places), "reason", safe(err))
	}
}

// forgetDropped forgets, at start, the places of dropped files whose bytes
// are gone: what a stop between the removal and the forgetting left.
func (p *Pipeline) forgetDropped(ctx context.Context) error {
	after := ""
	for {
		places, err := p.store.DiscardedPlaces(ctx, after, tenant.MaxDiscardBatch)
		if err != nil || len(places) == 0 {
			return err
		}
		after = places[len(places)-1]
		var gone []string
		for _, path := range places {
			there, err := p.area.Exists(path)
			if err != nil {
				return err
			}
			if !there {
				gone = append(gone, path)
			}
		}
		if err := p.store.ForgetDiscarded(ctx, gone); err != nil {
			return err
		}
	}
}

// ReceiverCounts is a count by receiver. The names are an admin's, and few.
type ReceiverCounts struct {
	mu sync.Mutex
	n  map[string]int64
}

// add counts one more for the receiver.
func (c *ReceiverCounts) add(receiver string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n == nil {
		c.n = map[string]int64{}
	}
	c.n[receiver]++
}

// Load returns a copy of the counts, by receiver.
func (c *ReceiverCounts) Load() map[string]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.n)
}
