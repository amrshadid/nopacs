// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/receive/storedheader"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The attributes of a patient's identity a move rewrites when asked: the
// Patient ID and its Issuer of Patient ID (PS3.3 C.7.1.1), the pair the
// archive's patient identity is made of. The issuer's qualifiers are a
// sequence, which an edit never writes.
const (
	tagPatientID = 0x00100020
	tagIssuer    = 0x00100021
)

// patientIdentity is a patient's identity as its archived files hold it.
type patientIdentity struct {
	id, issuer      string
	hasID, hasIssue bool
}

// errNoIdentity is a series whose first file gives no header to read the
// identity from, however often it is asked (storedheader.Unreadable).
var errNoIdentity = fault.New(fault.Precondition, tenant.IdentityRefusedUnreadable)

// errFirstLine stops a read of a series' metadata at its first line.
var errFirstLine = errors.New("first line read")

// identityOf reads the identity of the first instance of the series at p on
// the storage named, from the series' metadata: the values its line keeps
// of the archived, de-identified file, or the file's own when the line
// omitted them for their length. errNoIdentity when that file gives none.
func (e *Engine) identityOf(ctx context.Context, storage string, p label.Path) (patientIdentity, error) {
	var out patientIdentity
	st, err := e.cfg.OpenStorage(ctx, storage)
	if err != nil {
		return out, err
	}
	var line sidecar.Instance
	err = readLines(ctx, st, p, func(in sidecar.Instance) error {
		line = in
		return errFirstLine
	})
	if err != nil && !errors.Is(err, errFirstLine) {
		return out, err
	}
	raw, err := json.Marshal(line)
	if err != nil {
		return out, fault.Wrap(fault.Internal, err, "a line of a series' metadata cannot be read")
	}
	if raw, err = lineWithDataset(ctx, st, raw); err != nil {
		if storedheader.Unreadable(err) {
			return out, errNoIdentity
		}
		return out, err
	}
	values, ok := datasetValues(raw)
	if !ok {
		return out, fault.New(fault.Precondition, "a series' metadata keeps no values of its files, so the patient's identity cannot be read")
	}
	out.id, out.hasID = values[tagKey(tagPatientID)]
	out.issuer, out.hasIssue = values[tagKey(tagIssuer)]
	return out, nil
}

// RewriteIdentity makes the identity rewrite a published move asked for
// (MoveRequest.RewriteIdentity): each study it moved whose first series'
// archived identity is not the destination's is edited (Edit), one edit
// per study, its Patient ID set to the destination's archived one and
// its Issuer of Patient ID set to the destination's, or removed when the
// destination has none. A study of more instances than one edit changes
// is edited a series at a time instead (identityUnits). Each edit is tied to
// the move by its id (CorrectionPrepare.IdentityMove). The decision is made
// per study, from what its own metadata holds now, so a stop after some
// studies' edits leaves the rest owed, never forgotten. Each new revision is judged by the profile
// and its de-identification check, as every edit's is. The destination's identity is
// read from one of its own series.
//
// The rewrite is recorded made (Moves.IdentityRewritten) only when no
// study is owed: every one holds the destination's identity, or its edit
// was refused for a reason that will not pass (the de-identification check refused the
// new revision, or its character set would not be kept, or one series
// holds more instances than one edit changes, or the file its identity is
// read from gives no header), which is logged
// with the edit's id and, once nothing else is owed, recorded on the move
// with a fixed reason (Moves.IdentityRefused), which the move's answer
// shows. A study whose edit failed for anything else (a storage or
// database that does not answer, a prepared edit abandoned, a hold on the
// destination or the study) stays owed: the rewrite stays
// asked, and the pass tries it again (Engines' pass, through
// RewriteOwed), as does Recover at a start. A move that asked none, or is
// no longer committed, answers nothing. It answers the edits made, and
// the errors of the studies still owed.
func (e *Engine) RewriteIdentity(ctx context.Context, id string) ([]tenant.Correction, error) {
	c, err := e.cfg.Store.Correction(ctx, id)
	if err != nil {
		return nil, err
	}
	m, err := e.moves()
	if err != nil {
		return nil, err
	}
	if c.Kind != record.KindMove || !c.RewriteIdentity {
		return nil, nil
	}
	if c.State == record.StatePrepared {
		return nil, fault.New(fault.Precondition, "the move is not yet published; its identity is rewritten once it is")
	}
	if c.State != record.StateCommitted {
		return nil, m.IdentityRewritten(ctx, id)
	}
	seriesList, err := e.cfg.Store.CorrectionSeries(ctx, id)
	if err != nil {
		return nil, err
	}
	dest, err := e.destinationIdentity(ctx, c.ToLabel, seriesList)
	if errors.Is(err, errNoIdentity) {
		e.cfg.Log.Warn("a move's identity rewrite is refused: no file of the destination gives its header", "correction", id)
		return nil, m.IdentityRefused(ctx, id, tenant.IdentityRefusedUnreadable)
	}
	if err != nil {
		return nil, err
	}
	if !dest.hasID {
		// Nothing to set the moved files' Patient ID to: an edit removing
		// theirs would leave them naming no patient.
		e.cfg.Log.Warn("a move's identity rewrite is refused: the destination's files hold no Patient ID", "correction", id)
		return nil, m.IdentityRefused(ctx, id, tenant.IdentityRefusedNoID)
	}
	changes := []EditChange{{Tag: tagPatientID, Value: dest.id}}
	if dest.hasIssue {
		changes = append(changes, EditChange{Tag: tagIssuer, Value: dest.issuer})
	} else {
		changes = append(changes, EditChange{Tag: tagIssuer, Remove: true})
	}
	var made []tenant.Correction
	var errs []error
	refused := ""
	bound := e.editBound()
	for _, u := range identityUnits(seriesList, bound) {
		s := u.first
		moved, err := e.identityOf(ctx, s.Storage, s.NewPath)
		if errors.Is(err, errNoIdentity) {
			e.cfg.Log.Warn("a move's identity rewrite of a study is refused: its first file gives no header", "correction", id)
			refused = tenant.IdentityRefusedUnreadable
			continue
		}
		if err != nil {
			e.cfg.Log.Warn("a move's identity rewrite of a study is owed: its identity cannot be read", "correction", id,
				"error", fault.Message(err))
			errs = append(errs, err)
			continue
		}
		if moved == dest {
			continue
		}
		// A unit whose latest identity edit was refused for good is
		// settled: it keeps its identity and is not edited again at every
		// pass while another stays owed.
		if why, err := e.identityRefusalOf(ctx, c, u.study, u.series); err != nil {
			errs = append(errs, err)
			continue
		} else if why != "" {
			refused = why
			continue
		}
		if unitTooLarge(seriesList, u.study, u.series, bound) {
			// No edit changes so many instances: the unit keeps its identity.
			e.cfg.Log.Warn("a move's identity rewrite of a study is refused: it holds more instances than one edit changes",
				"correction", id)
			refused = tenant.IdentityRefusedTooLarge
			continue
		}
		target := tenant.CorrectionTarget{Patient: c.ToLabel, Study: u.study, Series: u.series}
		ed, err := e.editIdentity(ctx, c, target, changes)
		if ed.ID != "" && ed.State == record.StateCommitted {
			made = append(made, ed)
		}
		switch {
		case err == nil:
		case refusedForGood(ed):
			e.cfg.Log.Warn("a move's identity rewrite of a study was refused and is not made", "correction", id, "edit", ed.ID,
				"reason", ed.StateReason)
			refused = identityRefusal(ed)
		default:
			e.cfg.Log.Warn("a move's identity rewrite of a study is owed: its edit was not made", "correction", id, "edit", ed.ID,
				"held", errors.Is(err, tenant.ErrHeld), "error", fault.Message(err))
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		// Nothing is owed: made, or refused for good for some study, which
		// the correction says with its reason.
		var err error
		if refused != "" {
			err = m.IdentityRefused(ctx, id, refused)
		} else {
			err = m.IdentityRewritten(ctx, id)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return made, errors.Join(errs...)
}

// refusedForGood reports whether an edit made for an identity rewrite was
// abandoned for a reason that will not pass on another try: the de-identification check
// refused its new revision, or its file's character set would not be
// kept. Anything else (storage, a hold, a prepared edit not abandoned) may.
func refusedForGood(ed tenant.Correction) bool {
	return ed.State == record.StateAbandoned && (strings.HasPrefix(ed.StateReason, reasonRefused) || ed.StateReason == reasonCharset)
}

// identityUnit is what one edit of a move's identity rewrite changes: a
// study the move filed (series empty), or, for a study of more instances
// than one edit changes, one series of it. first is the unit's first moved
// series, whose metadata says what the unit holds.
type identityUnit struct {
	study, series string
	first         tenant.CorrectionSeries
}

// identityUnits splits the series a move moved into the units its rewrite
// edits, in order: a study whole while one edit can change it, else a series
// at a time, each its own edit tied to the move, so a study of many
// thousand instances is rewritten in steps that each fit an edit's
// transaction (tenant.MaxEditInstances) and that a stop leaves resumable:
// each unit's identity is read from its own metadata, so those already
// rewritten are left as they are.
func identityUnits(seriesList []tenant.CorrectionSeries, bound int64) []identityUnit {
	var studies []string
	first := map[string]tenant.CorrectionSeries{}
	for _, s := range seriesList {
		if _, ok := first[s.NewPath.Study]; !ok {
			studies = append(studies, s.NewPath.Study)
			first[s.NewPath.Study] = s
		}
	}
	var out []identityUnit
	for _, study := range studies {
		if !unitTooLarge(seriesList, study, "", bound) {
			out = append(out, identityUnit{study: study, first: first[study]})
			continue
		}
		seen := map[string]bool{}
		for _, s := range seriesList {
			if s.NewPath.Study == study && !seen[s.NewPath.Series] {
				seen[s.NewPath.Series] = true
				out = append(out, identityUnit{study: study, series: s.NewPath.Series, first: s})
			}
		}
	}
	return out
}

// unitTooLarge reports whether the series the move moved into study (only
// the series named, when series is not empty) hold more instances than one edit
// changes; a series on several storages counts once.
func unitTooLarge(seriesList []tenant.CorrectionSeries, study, series string, bound int64) bool {
	var n int64
	seen := map[string]bool{}
	for _, s := range seriesList {
		if s.NewPath.Study == study && (series == "" || s.NewPath.Series == series) && !seen[s.SeriesUID] {
			seen[s.SeriesUID] = true
			n += s.Instances
		}
	}
	return n > bound
}

// editBound is the most instances one edit of the rewrite changes:
// tenant.MaxEditInstances, unless a test lowered it.
func (e *Engine) editBound() int64 {
	if e.seams.editBound > 0 {
		return e.seams.editBound
	}
	return tenant.MaxEditInstances
}

// identityRefusal returns the fixed phrase (tenant.IdentityRefusedProfile
// and the others) a lasting refusal of ed is recorded with.
func identityRefusal(ed tenant.Correction) string {
	if ed.StateReason == reasonCharset {
		return tenant.IdentityRefusedCharset
	}
	return tenant.IdentityRefusedProfile
}

// RewriteOwed tries again every move whose identity rewrite is asked and
// not yet made (RewriteIdentity), as the pass does each interval after
// Recover has taken up a stop's leavings: a hold released, a storage that
// answers again. It goes on past one move's failure and answers them all.
func (e *Engine) RewriteOwed(ctx context.Context) error {
	m, err := e.moves()
	if err != nil {
		return err
	}
	var errs []error
	after := ""
	for {
		page, err := m.OwedIdentityRewrites(ctx, after, pendingPage)
		if err != nil {
			return errors.Join(append(errs, err)...)
		}
		for _, c := range page {
			after = c.ID
			if _, err := e.RewriteIdentity(ctx, c.ID); err != nil {
				errs = append(errs, err)
			}
		}
		if len(page) < pendingPage {
			return errors.Join(errs...)
		}
	}
}

// editIdentity previews and makes the edit of one study of a move's
// identity rewrite, in the name of the key that asked for the move, with
// the server's audit entry.
func (e *Engine) editIdentity(ctx context.Context, c tenant.Correction, target tenant.CorrectionTarget,
	changes []EditChange) (tenant.Correction, error) {
	p, err := e.PreviewEdit(ctx, EditPreviewRequest{Target: target, Changes: changes})
	if err != nil {
		return tenant.Correction{}, err
	}
	audit := e.serverAudit("Edit", c.ID, e.now())
	audit.Object = ""
	return e.Edit(ctx, EditRequest{Target: target, Changes: changes, Confirm: p.Confirm, KeyID: c.KeyID,
		Reason: identityReason(c), Audit: *audit,
		fromArchive: true, identityMove: c.ID})
}

// identityReason is the reason of the edits that rewrite a move's
// identity, as a person reads it in the edit's record.
func identityReason(c tenant.Correction) string {
	return "the patient identity of " + c.ToLabel + ", under which move " + c.ID + " filed this study"
}

// identityRefusalOf answers, for a study (or one series of it) of the move c,
// the fixed phrase of a lasting refusal when the latest edit made for the
// move's identity rewrite of it, found by the move's id
// (tenant.Moves.IdentityEdit), was abandoned for a reason that will not
// pass; "" when there is none, or a later edit was not so abandoned.
func (e *Engine) identityRefusalOf(ctx context.Context, c tenant.Correction, study, series string) (string, error) {
	m, err := e.moves()
	if err != nil {
		return "", err
	}
	latest, found, err := m.IdentityEdit(ctx, c.ID, study, series)
	if err != nil {
		return "", err
	}
	if !found || !refusedForGood(latest) {
		return "", nil
	}
	return identityRefusal(latest), nil
}

// destinationIdentity reads the destination's archived identity from the
// first of its series the move did not move whose file gives one;
// errNoIdentity when it has such series and none does.
func (e *Engine) destinationIdentity(ctx context.Context, to string, moved []tenant.CorrectionSeries) (patientIdentity, error) {
	reads, ok := e.cfg.Store.(tenant.SeriesReads)
	if !ok {
		return patientIdentity{}, fault.New(fault.Unavailable, "the tenant's database answers no reads of its series")
	}
	seriesUID := make(map[string]bool, len(moved))
	for _, s := range moved {
		seriesUID[s.SeriesUID] = true
	}
	page := master.Page{Limit: 100}
	none := fault.New(fault.Precondition, "the destination holds no series of its own to read its identity from")
	for {
		got, err := reads.ListSeries(ctx, tenant.SeriesFilter{PatientLabel: to, Order: tenant.OrderLabel}, page)
		if err != nil {
			return patientIdentity{}, err
		}
		for _, s := range got.Items {
			if !seriesUID[s.SeriesUID] {
				out, err := e.identityOf(ctx, s.Storage, label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label})
				if !errors.Is(err, errNoIdentity) {
					return out, err
				}
				none = errNoIdentity
			}
		}
		if got.Next == "" {
			return patientIdentity{}, none
		}
		page.Cursor = got.Next
	}
}
