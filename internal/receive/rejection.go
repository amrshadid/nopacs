// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sr"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Rejection notes (IHE RAD-66): a Key Object Selection document whose title
// is one of PS3.16 CID 7010's rejection codes. The archive step reads a
// note from the file as received, before the profile runs over it, maps
// each UID it names as the file's own UIDs were mapped when it was recorded
// (remapPlacingUID for a file recorded de-identified, as received
// otherwise), and commits only the mapped UIDs with the note's catalog row
// (tenant.SeriesCommit.Notes). The note is then archived as any instance
// (IHE RAD TF-2 4.66.4.1.3: store it). Applying it is the rejection
// runner's, from the tenant's database, after the commit.

// maxNoted bounds the receptions a pipeline remembers as having committed
// a note to apply (rejectionState.noted): past it a note's targets wait for
// the runner's interval, as they do after a restart.
const maxNoted = 1024

// rejectionState is a pipeline's part of rejections.
//
// A rejection's delete is refused while a reception of its target's study
// has not ended (it would commit into rows the delete hides), and the
// archive step commits a series before its reception ends. So the runner is
// told of an arrival, and of a note's, again when the reception ends
// (finished or failed): the pass that wakes then hides what the reception
// brought, where the pass the commit woke found it refused and left it to
// the next interval. A note whose delete waits for another reception of
// its study or patient, still open when the note's own ends, is worked at
// the interval.
type rejectionState struct {
	// pending is the count of the tenant's rejection targets that wait for
	// their instance, as the runner last read it (SetPendingRejections):
	// the archive step and a reception's end tell the runner only while it
	// is above zero, so a tenant with none pays one comparison for each.
	pending atomic.Int64
	// noted holds the receptions that committed a note to apply, until each
	// ends, and count how many it holds, so a reception's end with none
	// pays one comparison. Memory only: after a restart the interval works
	// such a note's targets.
	noted struct {
		mu    sync.Mutex
		ids   map[string]struct{}
		count atomic.Int64
	}
	// limit is the bound on a note's targets last read and when.
	limit struct {
		mu    sync.Mutex
		n     int64
		read  time.Time
		known bool
	}
}

// SetPendingRejections records how many rejection targets of the tenant
// wait for their instance. The rejection runner calls it after each pass.
func (p *Pipeline) SetPendingRejections(n int64) { p.rejections.pending.Store(max(n, 0)) }

// arrivedForRejections tells the rejection runner of a commit while a
// target waits: one comparison when none does.
func (p *Pipeline) arrivedForRejections() {
	if p.rejections.pending.Load() > 0 && p.cfg.Rejections != nil {
		p.cfg.Rejections()
	}
}

// notedForRejections tells the rejection runner of a commit that recorded
// notes, and remembers the reception when one of them is to be applied, so
// its end tells the runner again (endedForRejections).
func (p *Pipeline) notedForRejections(receptionID string, notes []tenant.RejectionNote) {
	for _, n := range notes {
		if n.Title == "" {
			// It makes no rejection and no event, which name a title.
			p.log.Warn("receive: a key object selection was archived whose title cannot be read; if it is a rejection note, it was not applied",
				"reception", receptionID)
		}
	}
	if len(notes) == 0 || p.cfg.Rejections == nil {
		return
	}
	applied := false
	for _, n := range notes {
		applied = applied || n.Ignored == ""
	}
	if applied {
		s := &p.rejections.noted
		s.mu.Lock()
		if _, ok := s.ids[receptionID]; !ok && len(s.ids) < maxNoted {
			if s.ids == nil {
				s.ids = map[string]struct{}{}
			}
			s.ids[receptionID] = struct{}{}
			s.count.Add(1)
		}
		s.mu.Unlock()
	}
	p.cfg.Rejections()
}

// endedForRejections tells the rejection runner that a reception ended,
// while a target waits or when the reception committed a note to apply:
// a rejection's delete of an instance of the reception's study, refused
// while the reception was open, can be made now.
func (p *Pipeline) endedForRejections(receptionID string) {
	if p.cfg.Rejections == nil {
		return
	}
	noted := false
	if s := &p.rejections.noted; s.count.Load() > 0 {
		s.mu.Lock()
		if _, noted = s.ids[receptionID]; noted {
			delete(s.ids, receptionID)
			s.count.Add(-1)
		}
		s.mu.Unlock()
	}
	if noted || p.rejections.pending.Load() > 0 {
		p.cfg.Rejections()
	}
}

// rejectionTargets returns rejection.max-targets as the tenant sets it,
// read again at most every HeaderLimitInterval.
func (p *Pipeline) rejectionTargets(ctx context.Context) int64 {
	if p.cfg.RejectionTargets == nil {
		return tenant.DefaultRejectionTargets
	}
	l := &p.rejections.limit
	now := p.cfg.Clock.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.known && now.Sub(l.read) < HeaderLimitInterval && !now.Before(l.read) {
		return l.n
	}
	n, err := p.cfg.RejectionTargets(ctx)
	switch {
	case err != nil:
		p.log.Warn("receive: rejection.max-targets could not be read; the last value is kept", "reason", fault.Message(err))
	case n > 0 && n <= tenant.MaxRejectionTargets:
		l.n, l.known = n, true
	}
	l.read = now
	if !l.known {
		return tenant.DefaultRejectionTargets
	}
	return l.n
}

// isNoteTitle reports whether code is the title of a rejection note: one of
// PS3.16 CID 7010's rejections, or the withdrawal of one.
func isNoteTitle(code *sr.Code) bool { return sr.IsRejection(code) || sr.IsRejectionWithdrawal(code) }

// noteTitle returns the title of a Key Object Selection that cannot be read
// whole, or nil when it cannot be told: its Concept Name Code Sequence
// (0040,A043) alone (PS3.3 C.17.3), read by the library as the title of a
// document that holds nothing else, whatever is wrong with the rest.
func noteTitle(ds *dataset.Dataset) *sr.Code {
	name, ok := ds.Get(tag.Tag(tagConceptName))
	if !ok {
		return nil
	}
	alone := dataset.NewDataset()
	if alone.SetTextValue(tag.New(0x0008, 0x0016), dataelem.UI, sr.KeyObjectSelectionSOPClassUID) != nil ||
		alone.SetTextValue(tag.New(0x0040, 0xA040), dataelem.CS, sr.ValueTypeContainer) != nil || alone.Add(name) != nil {
		return nil
	}
	kos, err := sr.ReadKeyObjectSelection(alone)
	if err != nil {
		return nil
	}
	return kos.Title
}

// newNote returns the note of file f, titled title, under its receiver's
// policy, naming nothing yet.
func (p *Pipeline) newNote(rcv tenant.Receiver, f tenant.ReceivedFile, title tenant.RejectionTitle) (*tenant.RejectionNote, error) {
	id, err := tenant.NewCorrectionID(p.now())
	if err != nil {
		return nil, err
	}
	policy := rcv.RejectionsOf()
	n := &tenant.RejectionNote{ID: id, SOPInstanceUID: f.SOPInstanceUID, Title: title, Caller: f.Caller,
		Scope: policy.ScopeOrDefault(), BeforeStorage: tenant.DefaultBeforeStorage}
	if policy != nil {
		n.BeforeStorage = policy.BeforeStorage
	}
	return n, nil
}

// ignore makes n a note that is not applied, for why, one of the tenant
// package's Ignored phrases, with its audit entry. It keeps no targets:
// nothing it names is acted on.
func (p *Pipeline) ignore(n *tenant.RejectionNote, rcv tenant.Receiver, f tenant.ReceivedFile, why string) *tenant.RejectionNote {
	n.Ignored, n.Targets = why, nil
	audit := noteAudit(p.cfg.Tenant, rcv, *n, f.ReceptionID, p.now())
	n.Audit = &audit
	return n
}

// untitledNote returns the note of a Key Object Selection whose title cannot
// be told: archived, with an entry in the audit that it was not acted on, for
// if it is a rejection note the images it names stay shown.
func (p *Pipeline) untitledNote(rcv tenant.Receiver, f tenant.ReceivedFile) (*tenant.RejectionNote, error) {
	n, err := p.newNote(rcv, f, "")
	if err != nil {
		return nil, err
	}
	return p.ignore(n, rcv, f, tenant.IgnoredUntitled), nil
}

// noteOf reads the rejection note a file holds, from its data set as
// received, or nil when it holds none: another SOP class, or a title outside
// CID 7010's rejection codes. A Key Object Selection the library cannot read
// (PS3.3 A.35.4), or one of more references than any note may have, is a note
// not applied, with the reason, when its title is a rejection's or cannot be
// told: it is archived as any document, and the archive says that what it
// names was not acted on. The note's UIDs are mapped with keys when the file
// was recorded de-identified, and the original values go no further than this
// function's memory.
func (p *Pipeline) noteOf(ctx context.Context, rcv tenant.Receiver, f tenant.ReceivedFile, ds *dataset.Dataset, keys engine.Keys) (*tenant.RejectionNote, error) {
	kos, err := sr.ReadKeyObjectSelection(ds, sr.KeyObjectSelectionOptions{MaxReferences: tenant.MaxRejectionTargets})
	if err != nil {
		if errors.Is(err, sr.ErrNotKeyObjectSelection) {
			return nil, nil
		}
		// The error's text may quote the file: only its kind is kept.
		title := noteTitle(ds)
		if title == nil {
			return p.untitledNote(rcv, f)
		}
		if !isNoteTitle(title) {
			return nil, nil
		}
		n, noteErr := p.newNote(rcv, f, tenant.RejectionTitle(title.Value))
		if noteErr != nil {
			return nil, noteErr
		}
		if errors.Is(err, sr.ErrTooManyReferences) {
			return p.ignore(n, rcv, f, tenant.IgnoredTooMany), nil
		}
		return p.ignore(n, rcv, f, tenant.IgnoredUnreadable), nil
	}
	if !isNoteTitle(kos.Title) {
		return nil, nil
	}
	mapUID := func(u string) string { return u }
	if f.Deidentified {
		mapUID = func(u string) string { return remapPlacingUID(keys, u) }
	}
	n, err := p.newNote(rcv, f, tenant.RejectionTitle(kos.Title.Value))
	if err != nil {
		return nil, err
	}
	n.Modifiers = modifiersOf(kos.TitleModifiers)
	seen := map[string]bool{f.SOPInstanceUID: true}
	for _, e := range kos.Evidence {
		ref := tenant.RejectionRef{StudyUID: mapUID(e.StudyInstanceUID), SeriesUID: mapUID(e.SeriesInstanceUID), InstanceUID: mapUID(e.SOPInstanceUID)}
		if seen[ref.InstanceUID] || !validUID(ref.StudyUID) || !validUID(ref.SeriesUID) || !validUID(ref.InstanceUID) {
			continue
		}
		seen[ref.InstanceUID] = true
		n.Targets = append(n.Targets, ref)
	}
	why := ""
	switch {
	case int64(len(n.Targets)) > p.rejectionTargets(ctx):
		why = tenant.IgnoredTooMany
	case len(n.Targets) == 0:
		why = tenant.IgnoredNoReferences
	default:
		why = rcv.RejectionsOf().Allows(rcv.Type, f.Caller, n.Title)
	}
	if why != "" {
		return p.ignore(n, rcv, f, why), nil
	}
	return n, nil
}

// modifiersOf returns a note's title modifiers as "scheme:value", at most
// tenant.MaxRejectionModifiers, leaving out any whose parts are not a short
// code (they are joined by commas where they are kept).
func modifiersOf(codes []sr.Code) []string {
	var out []string
	for _, c := range codes {
		if len(out) == tenant.MaxRejectionModifiers {
			break
		}
		if !shortCode(c.SchemeDesignator) || !shortCode(c.Value) {
			continue
		}
		out = append(out, c.SchemeDesignator+":"+c.Value)
	}
	return out
}

// shortCode reports whether s is a code part a modifier keeps: 1 to 16
// letters, digits, dots, hyphens or underscores (PS3.3 8.1, a Code Value or
// Coding Scheme Designator, without the characters that join modifiers).
func shortCode(s string) bool {
	if s == "" || len(s) > 16 {
		return false
	}
	return strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-_") == ""
}

// noteAsReceived reads the note of a file archived as it was received:
// only a file whose recorded SOP class is Key Object Selection is opened. One
// whose header is not read is one whose title cannot be told.
func (p *Pipeline) noteAsReceived(ctx context.Context, rcv tenant.Receiver, f tenant.ReceivedFile) (*tenant.RejectionNote, error) {
	if f.SOPClassUID != sr.KeyObjectSelectionSOPClassUID {
		return nil, nil
	}
	in, size, err := p.area.Open(f.Incoming)
	if err != nil {
		return nil, err
	}
	defer func() { _ = in.Close() }()
	h, err := header.ReadWithin(in, size, p.headerLimit(ctx))
	var notDICOM *header.NotDICOMError
	var tooLarge *header.TooLargeError
	switch {
	case errors.As(err, &notDICOM), errors.As(err, &tooLarge):
		return p.untitledNote(rcv, f)
	case err != nil:
		// The disk did not answer, which says nothing of the document.
		return nil, fault.Wrap(fault.Unavailable, err, "an incoming file cannot be read")
	}
	ds, _, _, err := h.Dataset(in)
	if err != nil {
		return p.untitledNote(rcv, f)
	}
	return p.noteOf(ctx, rcv, f, ds, engine.Keys{})
}

// noteAudit is the durable audit entry of a note archived but not applied:
// refused, its caller and the reason, written by the commit that records
// the note. Its id comes from the note's archived UID, one per note. A
// document with no title to tell has no rejection to look up, so its entry
// names the reception that brought it, and its id is its own: the same
// document archived again after a purge is told of again.
func noteAudit(tenantName string, rcv tenant.Receiver, n tenant.RejectionNote, receptionID string, now time.Time) master.AuditEntry {
	d := map[string]string{"receiver": rcv.Name}
	id := endedAuditID("rejection:" + n.SOPInstanceUID)
	if n.Title != "" {
		d["title"] = string(n.Title)
	} else {
		d[reception.AuditDetailReception] = receptionID
		id = endedAuditID("rejection:" + n.ID)
	}
	if n.Caller.CallingAETitle != "" {
		d["calling_ae_title"] = n.Caller.CallingAETitle
	}
	if n.Caller.KeyID != "" {
		d["caller_key_id"] = n.Caller.KeyID
	}
	if n.Caller.CertificateSHA256 != "" {
		// The digest of a public certificate, not a secret: it says which
		// listed caller, or which stranger, sent the note.
		d["caller_certificate_sha256"] = n.Caller.CertificateSHA256
	}
	return master.AuditEntry{ID: id, Time: now, LocalUser: "server",
		Method: tenant.RejectionAuditMethod(rcv.Type), TenantName: tenantName, Object: "receiver/" + rcv.Name,
		Outcome: master.OutcomeRefused, Reason: n.Ignored, RemoteAddress: n.Caller.Address, Details: d}
}
