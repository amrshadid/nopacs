// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/matching"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/querydigest"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// searchPage is how many rows one search of a C-FIND reads at a time.
const searchPage = 200

// provided are the attributes a candidate of each level holds beside the
// search attributes: a key on one of them that no column serves is matched
// on each row, and only a key on none is answered unmatched.
var provided = map[matching.Level][]uint32{
	matching.LevelPatient: {tagPatientID, tagNumberOfPatientRelatedStudies, tagNumberOfPatientRelatedInst},
	matching.LevelStudy: {tagStudyInstanceUID, tagStudyDate, tagPatientID, tagModalitiesInStudy, tagNumberOfStudyRelatedSeries,
		tagNumberOfStudyRelatedInst, tagInstanceAvailability},
	matching.LevelSeries: {tagSeriesInstanceUID, tagModality, tagSeriesDescription, tagSeriesNumber, tagNumberOfSeriesRelatedInst,
		tagInstanceAvailability, tagPatientID, tagStudyInstanceUID, tagStudyDate},
	matching.LevelImage: {tagSOPInstanceUID, tagSOPClassUID, tagInstanceNumber, tagAvailableTransferSyntax, tagInstanceAvailability,
		tagSeriesInstanceUID, tagStudyInstanceUID, tagPatientID},
}

// held reports whether a candidate of level holds the attribute t.
func held(level matching.Level, t uint32) bool {
	if t == tagQueryRetrieveLevel {
		return true
	}
	for _, p := range provided[level] {
		if p == t {
			return true
		}
	}
	if level == matching.LevelImage {
		return false
	}
	names := map[matching.Level][]string{matching.LevelPatient: patientAttributes, matching.LevelStudy: studyAttributes}[level]
	for _, name := range names {
		if at, ok := attributeTag(name); ok && at == t {
			return true
		}
	}
	if level == matching.LevelSeries {
		kw := tag.Tag(t).GetKeyword()
		_, ok := attributeTag(kw)
		return kw != "" && ok
	}
	return false
}

// Find answers a C-FIND (PS3.4 C.4.1): every row of the identifier's level
// that the identifier matches, as an answer holding the keys it asked for
// with the archive's values (matching.Response), handed to emit with
// whether an optional key was left unmatched (the pending status FF01,
// C.4.1.1.4). It ends with nil once every match is handed over, with the
// Refusal A700 once qr.max-matches were and another matches, with ctx's
// error when the requestor canceled, or with a refusal before any match is
// read: a caller not permitted, an identifier the model does not allow
// (A900). The operation's audit entry is handed to the writer of entries
// in batches; that of a query that ended normally with no match may be
// counted with the same one asked just before (auditFind).
func (s *Service) Find(ctx context.Context, r Request, emit func(answer *dataset.Dataset, unserved bool) error) error {
	matches := 0
	level, err := s.find(ctx, r, emit, &matches)
	err = s.commented(ctx, err)
	outcome, reason := outcomeOf(err)
	if err != nil && ctx.Err() != nil {
		outcome, reason = master.OutcomeDone, "canceled by the requestor"
	}
	if p, perr := s.cfg.Store(); perr == nil {
		s.auditFind(p, r, s.entry(r, opFind, level, outcome, reason, map[string]string{detailMatches: strconv.Itoa(matches)}),
			err == nil && ctx.Err() == nil && matches == 0)
		s.report(p, r, opFind, err)
	}
	return err
}

// auditFind hands over the audit entry e of the C-FIND r. A viewer asks the
// same query again on a timer, so one that is empty (ended normally, with no
// match) may be counted instead of written when it is the same: from the same
// caller, connected the same way, in the same model with the same agreed
// options, for the same whole identifier. e cannot tell that, as it names the
// keys and never their values. Every other is written: what was shown,
// refused, failed or canceled, and when, is what the log is read for.
func (s *Service) auditFind(p tenant.Pipeline, r Request, e master.AuditEntry, empty bool) {
	if empty {
		if digest, ok := querydigest.Of(r.Identifier, "Query/Retrieve", fmt.Sprintf("%v %+v", r.Model, r.Agreed),
			r.Caller.CallingAE, r.Caller.CertificateSHA256, strconv.FormatBool(r.Caller.TLS)); ok {
			s.cfg.AuditEmpty(p, e, digest)
			return
		}
	}
	s.cfg.Audit(p, e)
}

// find does Find's work, counting the matches handed over.
func (s *Service) find(ctx context.Context, r Request, emit func(*dataset.Dataset, bool) error, matches *int) (matching.Level, error) {
	q, _, err := r.block(opFind)
	if err != nil {
		return "", err
	}
	id, err := prepare(r.Identifier, r.Model, matching.OperationFind, r.Agreed)
	if err != nil {
		return id.level, err
	}
	level := id.level
	r.Identifier = id.ds
	aside, err := id.asideConds()
	if err != nil {
		return level, err
	}
	keys, _, err := keysOf(r.Identifier, r.Agreed)
	if err != nil {
		return level, &Refusal{Status: StatusIdentifierDoesNotMatch, Comment: "the identifier cannot be read"}
	}
	// A key is matched on each row when the row holds its attribute; one no
	// row holds is not matched (C.2.2.1.3), answered empty, and said so.
	below, unserved, err := id.belowParts()
	if err != nil {
		return level, err
	}
	inst, err := instanceKeys(id, keys)
	if err != nil {
		return level, err
	}
	skipped := map[uint32]bool{}
	for _, k := range keys {
		t := uint32(k.Tag())
		if _, ofImage := inst.keys[t]; id.held(t) || ofImage {
			continue
		}
		skipped[t] = true
		if k.Kind() != matching.KeyUniversal {
			unserved = true
		}
	}
	if err := boundKeys(keys, skipped); err != nil {
		return level, err
	}
	// What was agreed is matched by the library, on each row; the search
	// narrows the rows by no more than it is sure of (narrowed).
	dates, times := pairedTimes(keys, skipped)
	agreed := union(dates, times)
	fuzzy := map[uint32]bool{}
	for _, k := range keys {
		if t := uint32(k.Tag()); r.Agreed.FuzzyNames && !skipped[t] && k.VR() == dataelem.PN {
			fuzzy[t], agreed[t] = true, true
		}
	}
	exact, conds, err := exactKeys(level, keys, skipped, agreed)
	if err != nil {
		return level, err
	}
	opts := r.Agreed.options()
	opts.Skip = func(parent tag.Tag, e *dataelem.DataElement) bool {
		t, ok := e.Tag()
		return parent == 0 && ok && (skipped[uint32(t)] || exact[uint32(t)])
	}
	asked, err := exactPeriod(r.Identifier, keys, times)
	if err != nil {
		return level, err
	}
	matchID, err := matching.Compile(asked, opts)
	if err != nil {
		return level, &Refusal{Status: StatusIdentifierDoesNotMatch, Comment: "the identifier cannot be read"}
	}
	p, err := s.store()
	if err != nil {
		return level, err
	}
	if err := s.checkCaller(ctx, p, r.Caller, opFind); err != nil {
		return level, err
	}
	max, err := s.cfg.Settings(p).QRMaxMatches(ctx)
	if err != nil {
		return level, err
	}
	f := &finder{s: s, r: r, p: p, hide: !q.AllowIdentified, level: level, matches: matches, max: max,
		examineMax: examineFactor * max, inst: inst}
	f.emit = func(c candidate) error {
		cs := conds
		if len(f.inst.keys) > 0 {
			if ok, err := f.imageValuesOf(ctx, c); err != nil || !ok {
				return err
			}
			if f.inst.off {
				cs = withoutImageKeys(conds, f.inst)
			}
		}
		if ok, err := c.satisfies(cs); err != nil || !ok {
			return err
		}
		ds := c.dataset()
		if !matchID.MatchDataset(ds) {
			return nil
		}
		ok, unmatched, err := asideMatch(c, aside)
		if err != nil || !ok {
			return err
		}
		if *matches >= max {
			return tooManyMatches(max)
		}
		answer, err := matching.Response(r.Identifier, ds, matching.Options{})
		if err != nil {
			return fault.Wrap(fault.Internal, err, "qr: an answer cannot be made")
		}
		id.answerAside(answer, c)
		id.answerEmpty(answer)
		*matches++
		return emit(answer, unserved || unmatched || f.dropped || f.inst.off && f.inst.asked)
	}
	defer func() {
		if f.stores != nil {
			f.stores.Close()
		}
	}()
	isName := map[uint32]bool{}
	for _, k := range keys {
		t := uint32(k.Tag())
		if !skipped[t] && tag.Tag(t).GetVR() == "PN" {
			f.names = append(f.names, t)
			isName[t] = true
		}
	}
	if len(f.names) > 0 {
		// A row's names are read from its series' metadata file, the dearest
		// value it has: they are read only for a row the other keys match,
		// and a fuzzy name one of the component groups the search tables
		// hold of it: fuzzy matching compares group by group.
		opts.Skip = func(parent tag.Tag, e *dataelem.DataElement) bool {
			t, ok := e.Tag()
			return parent == 0 && ok && (skipped[uint32(t)] || isName[uint32(t)] && !fuzzy[uint32(t)] || exact[uint32(t)])
		}
		f.cheap, err = matching.Compile(asked, opts)
		if err != nil {
			return level, &Refusal{Status: StatusIdentifierDoesNotMatch, Comment: "the identifier cannot be read"}
		}
	}
	f.needSeries = len(f.names) > 0 || asksSeriesValues(level, keys, skipped)
	if level == matching.LevelImage && !r.Agreed.Relational {
		return level, f.images(ctx, keys)
	}
	// An image query is narrowed by its series: the images are not searched
	// but listed, series by series.
	at := catalogLevel(level)
	if level == matching.LevelImage {
		at = query.LevelSeries
	}
	// A key answered unmatched (FF01) filters nothing: no row's answer holds
	// it, so a row it would leave out could not be told from one that has it.
	// The time of a pair narrows nothing alone: its date does.
	parts, err := conditionParts(at, keys, func(t uint32) bool {
		return !skipped[t] && !times[t] && !fuzzy[t] && (level != matching.LevelImage || held(matching.LevelSeries, t))
	})
	if err != nil {
		return level, err
	}
	for _, k := range keys {
		t := uint32(k.Tag())
		if fuzzy[t] && k.Kind() != matching.KeyUniversal {
			if cond, field, ok := search.FuzzyNameCondition(at, t, k.Values()); ok {
				parts = append(parts, part{field: field, node: cond, hint: true})
			}
		}
		// A key of the images leaves out the series none of whose images
		// holds it; each image of the rest is matched on it. An empty value
		// is left to the rows alone: the search reads a number that is no
		// number as absent, and the row holds its text.
		if level == matching.LevelImage && !held(matching.LevelSeries, t) && !asksEmpty(k) {
			p, ok, err := instancePart(k)
			if err != nil {
				return level, err
			}
			if ok {
				p.hint = t != tagSOPInstanceUID
				parts = append(parts, p)
			}
		}
	}
	if parts, err = boundParts(append(parts, below...)); err != nil {
		return level, err
	}
	return level, f.rows(ctx, parts)
}

// union returns the keys of both sets.
func union(a, b map[uint32]bool) map[uint32]bool {
	out := maps.Clone(a)
	maps.Copy(out, b)
	return out
}

// examineFactor bounds the rows a C-FIND reads to this many times
// qr.max-matches: a key the search cannot serve (a pattern that begins with
// a wildcard on a column with no trigram index) is matched on each row, and
// a query that reads rows by the thousand for few matches is ended rather
// than left to read the whole tenant.
const examineFactor = 10

// tooManyExamined is the end of a C-FIND that read examineFactor times
// qr.max-matches rows: Out of resources (A700, PS3.4 C.4.1.1.4).
func tooManyExamined() error {
	return &Refusal{Status: StatusOutOfResources, Comment: "too many rows examined; narrow the query"}
}

// asksSeriesValues reports whether a patient's or a study's answer needs a
// search value held on its series: a key, matched or universal, on one of
// the level's search attributes. Without one no series is read for a row.
func asksSeriesValues(level matching.Level, keys []matching.Key, skipped map[uint32]bool) bool {
	var names []string
	switch level {
	case matching.LevelPatient:
		names = patientAttributes
	case matching.LevelStudy:
		names = studyAttributes
	default:
		return false
	}
	for _, k := range keys {
		t := uint32(k.Tag())
		if skipped[t] {
			continue
		}
		for _, n := range names {
			if at, ok := attributeTag(n); ok && at == t {
				return true
			}
		}
	}
	return false
}

// tooManyMatches is the end of a C-FIND past qr.max-matches: Out of
// resources (A700, PS3.4 C.4.1.1.4) with a comment asking to narrow it.
func tooManyMatches(max int) error {
	return &Refusal{Status: StatusOutOfResources, Comment: "more than " + strconv.Itoa(max) + " matches; narrow the query"}
}

// finder walks the rows of one C-FIND.
type finder struct {
	s       *Service
	r       Request
	p       tenant.Pipeline
	hide    bool
	level   matching.Level
	matches *int
	// max is qr.max-matches: the most matches answered.
	max int
	// examined counts the rows read, against examineMax.
	examined, examineMax int
	// needSeries says a patient's or a study's answer reads one of its series
	// (asksSeriesValues, or a person name).
	needSeries bool
	// cheap is the identifier without its person-name keys, matched before
	// a row's names are read; nil when the query asks for none.
	cheap *matching.Identifier
	emit  func(candidate) error
	// names are the person-name attributes the query asks for that a row's
	// answer reads from its series' metadata file; stores, opened at the
	// first such read, serve it.
	names  []uint32
	stores *checkedread.Stores
	// dropped says a key of a level below the one asked was left out of the
	// search, as no index serves it: no row holds its value to be matched
	// on, so every match is answered as not matched on it (FF01).
	dropped bool
	// inst are the values an image takes from the instance search table
	// (instanceKeys); none outside an IMAGE query.
	inst imageValues
}

// search runs a search of the parts, dropping a part no index serves (a
// pattern that begins with a wildcard on a column with no trigram index)
// and matching it on each row instead, until one runs.
func (f *finder) search(ctx context.Context, sq tenant.SearchQuery, parts []part) (tenant.SearchResult, []part, error) {
	for {
		sq.Condition = andOf(parts)
		res, err := f.p.Search(ctx, sq)
		var ns *query.NotServedError
		onField := func(p part) bool { return p.field == ns.Field }
		if err != nil && errors.As(err, &ns) && ns.Field != "" && slices.ContainsFunc(parts, onField) {
			for _, p := range parts {
				f.dropped = f.dropped || p.field == ns.Field && p.below != "" && f.level != matching.LevelImage
			}
			parts = without(parts, onField)
			continue
		}
		if err != nil && fault.KindOf(err) == fault.Precondition {
			// An image's attribute still being filled cannot narrow the
			// search of its series yet; each image's own line is matched on
			// it all the same.
			if s := without(parts, func(p part) bool { return p.hint && p.below == query.LevelInstance }); len(s) < len(parts) {
				parts = s
				continue
			}
			return res, parts, &Refusal{Status: StatusUnableToProcess, Comment: "a search attribute is still being filled; try again later"}
		}
		return res, parts, err
	}
}

// rows walks the rows of the level the parts match, page by page, each made
// a candidate and handed to emit.
func (f *finder) rows(ctx context.Context, parts []part) error {
	lv := catalogLevel(f.level)
	sq := tenant.SearchQuery{Level: lv, Hide: f.hide, Now: f.s.cfg.Now(), Page: master.Page{Limit: searchPage}}
	if f.level == matching.LevelImage {
		sq.Level = query.LevelSeries
	}
	if sq.Level == query.LevelSeries {
		sq.Fields = seriesFields()
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		res, kept, err := f.search(ctx, sq, parts)
		if err != nil {
			return err
		}
		parts = kept
		if f.level == matching.LevelImage {
			err = f.imagesOfPage(ctx, res)
		} else {
			err = f.page(ctx, res)
		}
		if err != nil {
			return err
		}
		if res.Next == "" {
			return nil
		}
		sq.Page.Cursor = res.Next
	}
}

// examine counts one row read, and ends the query past examineMax, or at
// once when its requestor canceled it or is gone: a row may take long to
// match.
func (f *finder) examine(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.examined++
	if f.examined > f.examineMax {
		return tooManyExamined()
	}
	return nil
}

// page hands each row of a page over as a candidate. A patient's or a
// study's answer that needs one of its series has it from one search of the
// page's rows together (firstSeries), not one search a row.
func (f *finder) page(ctx context.Context, res tenant.SearchResult) error {
	var firsts map[string]seriesAt
	var err error
	if f.needSeries && len(res.Patients) > 0 {
		labels := make([]string, len(res.Patients))
		for i, sub := range res.Patients {
			labels[i] = sub.Label
		}
		if firsts, err = f.firstSeries(ctx, tagPatientID, labels, func(a seriesAt) string { return a.series.PatientLabel }); err != nil {
			return err
		}
	}
	for _, sub := range res.Patients {
		if err := f.examine(ctx); err != nil {
			return err
		}
		sc, v, err := f.seriesOf(ctx, firsts, sub.Label, tenant.SearchQuery{Condition: &query.Has{Level: query.LevelPatient, Child: labelIs(sub.Label)}})
		if err != nil {
			return err
		}
		if err := f.emitNamed(ctx, patientCandidate(sub, v), sc); err != nil {
			return err
		}
	}
	if f.needSeries && len(res.Studies) > 0 {
		uids := make([]string, len(res.Studies))
		for i, sess := range res.Studies {
			uids[i] = sess.StudyUID
		}
		if firsts, err = f.firstSeries(ctx, tagStudyInstanceUID, uids, func(a seriesAt) string { return first(a.values["study.study_uid"]) }); err != nil {
			return err
		}
	}
	for _, sess := range res.Studies {
		if err := f.examine(ctx); err != nil {
			return err
		}
		sc, v, err := f.seriesOf(ctx, firsts, sess.StudyUID, tenant.SearchQuery{StudyUID: sess.StudyUID})
		if err != nil {
			return err
		}
		if err := f.emitNamed(ctx, studyCandidate(sess, v), sc); err != nil {
			return err
		}
	}
	for i, sc := range res.Series {
		if err := f.examine(ctx); err != nil {
			return err
		}
		var v tenant.SearchValues
		if i < len(res.Values) {
			v = res.Values[i]
		}
		if err := f.emitNamed(ctx, seriesCandidate(sc, v), &sc); err != nil {
			return err
		}
	}
	return nil
}

// emitNamed hands a candidate over with its person names as the archived
// header of sc holds them, when the query asks for one (personNames): the
// search tables' values of a name are its component groups apart.
func (f *finder) emitNamed(ctx context.Context, c candidate, sc *tenant.CatalogSeries) error {
	if len(f.names) > 0 && sc != nil {
		if !f.cheap.MatchDataset(c.dataset()) {
			return nil
		}
		if err := f.setNames(ctx, c, *sc); err != nil {
			return err
		}
	}
	return f.emit(c)
}

// setNames puts the person names the query asks for in a candidate as the
// archived header of sc holds them.
func (f *finder) setNames(ctx context.Context, c candidate, sc tenant.CatalogSeries) error {
	names, err := f.personNames(ctx, sc)
	if err != nil {
		return err
	}
	c.setPersonNames(f.names, names)
	return nil
}

// personNames reads a series' person names under a read slot; a metadata
// file that cannot be read is an archive that cannot answer now.
func (f *finder) personNames(ctx context.Context, sc tenant.CatalogSeries) (map[uint32]string, error) {
	release, err := f.s.cfg.Reads.Take(f.s.owner())
	if err != nil {
		return nil, &Refusal{Status: StatusOutOfResources, Comment: "too many reads open; try again later"}
	}
	defer release()
	if f.stores == nil {
		f.stores = f.s.cfg.Stores(f.p)
	}
	path := label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}
	held, _, err := f.p.ListHeldInstances(ctx, path, master.Page{Limit: 1})
	if err != nil {
		f.s.log.Warn("qr: a series' instances cannot be listed", "kind", fault.KindOf(err).String())
		return nil, &Refusal{Status: StatusUnableToProcess, Comment: "a series' instances cannot be listed now"}
	}
	if len(held) == 0 {
		return nil, nil // Hidden since the search found it: no header to say.
	}
	names, err := personNames(ctx, f.stores, sc, held[0].SOPInstanceUID, f.names)
	if err != nil {
		f.s.log.Warn("qr: a series' metadata file cannot be read", "kind", fault.KindOf(err).String())
		return nil, &Refusal{Status: StatusUnableToProcess, Comment: "a series' metadata cannot be read now"}
	}
	return names, nil
}

// owner is the owner a Query/Retrieve read counts against: the receiver's,
// so its reads share the server's bound with the API's and the senders'.
func (s *Service) owner() string { return "qr:" + s.cfg.Tenant }
