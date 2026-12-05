// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"context"
	"errors"
	"strconv"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/matching"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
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
// C.2.2.1.2). It ends with nil once every match is handed over, with the
// Refusal A700 once qr.max-matches were and another matches, with ctx's
// error when the requestor canceled, or with a refusal before any match is
// read: a caller not permitted, an identifier the model does not allow
// (A900). The operation's audit entry is handed to the writer of entries
// in batches.
func (s *Service) Find(ctx context.Context, r Request, emit func(answer *dataset.Dataset, unserved bool) error) error {
	matches := 0
	level, err := s.find(ctx, r, emit, &matches)
	err = s.commented(ctx, err)
	outcome, reason := outcomeOf(err)
	if err != nil && ctx.Err() != nil {
		outcome, reason = master.OutcomeDone, "canceled by the requestor"
	}
	if p, perr := s.cfg.Store(); perr == nil {
		s.cfg.Audit(p, s.entry(r, opFind, level, outcome, reason, map[string]string{detailMatches: strconv.Itoa(matches)}))
		s.report(p, r, opFind, err)
	}
	return err
}

// find does Find's work, counting the matches handed over.
func (s *Service) find(ctx context.Context, r Request, emit func(*dataset.Dataset, bool) error, matches *int) (matching.Level, error) {
	q, err := r.block(opFind)
	if err != nil {
		return "", err
	}
	id, err := prepare(r.Identifier, r.Model, matching.OperationFind)
	if err != nil {
		return id.level, err
	}
	level := id.level
	r.Identifier = id.ds
	aside, err := id.asideConds()
	if err != nil {
		return level, err
	}
	keys, _, err := keysOf(r.Identifier)
	if err != nil {
		return level, &Refusal{Status: StatusIdentifierDoesNotMatch, Comment: "the identifier cannot be read"}
	}
	// A key is matched on each row when the row holds its attribute; one no
	// row holds is not matched (C.2.2.1.2), answered empty, and said so.
	unserved := false
	skipped := map[uint32]bool{}
	for _, k := range keys {
		t := uint32(k.Tag())
		if held(level, t) {
			continue
		}
		skipped[t] = true
		if k.Kind() != matching.KeyUniversal {
			unserved = true
		}
	}
	exact, conds, err := exactKeys(level, keys, skipped)
	if err != nil {
		return level, err
	}
	matchID, err := matching.Compile(r.Identifier, matching.Options{Skip: func(parent tag.Tag, e *dataelem.DataElement) bool {
		t, ok := e.Tag()
		return parent == 0 && ok && (skipped[uint32(t)] || exact[uint32(t)])
	}})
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
		examineMax: examineFactor * max,
		emit: func(c candidate) error {
			if ok, err := c.satisfies(conds); err != nil || !ok {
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
			*matches++
			return emit(answer, unserved || unmatched)
		}}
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
		// value it has: they are read only for a row the other keys match.
		f.cheap, err = matching.Compile(r.Identifier, matching.Options{Skip: func(parent tag.Tag, e *dataelem.DataElement) bool {
			t, ok := e.Tag()
			return parent == 0 && ok && (skipped[uint32(t)] || isName[uint32(t)] || exact[uint32(t)])
		}})
		if err != nil {
			return level, &Refusal{Status: StatusIdentifierDoesNotMatch, Comment: "the identifier cannot be read"}
		}
	}
	f.needSeries = len(f.names) > 0 || asksSeriesValues(level, keys, skipped)
	if level == matching.LevelImage {
		return level, f.images(ctx, keys)
	}
	// A key answered unmatched (FF01) filters nothing: no row's answer holds
	// it, so a row it would leave out could not be told from one that has it.
	parts, err := conditionParts(catalogLevel(level), keys, func(t uint32) bool { return !skipped[t] })
	if err != nil {
		return level, err
	}
	return level, f.rows(ctx, parts)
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
}

// search runs a search of the parts, dropping a part no index serves (a
// pattern that begins with a wildcard on a column with no trigram index)
// and matching it on each row instead, until one runs.
func (f *finder) search(ctx context.Context, sq tenant.SearchQuery, parts []part) (tenant.SearchResult, []part, error) {
	for {
		sq.Condition = andOf(parts)
		res, err := f.p.Search(ctx, sq)
		var ns *query.NotServedError
		if err != nil && errors.As(err, &ns) && ns.Field != "" && len(without(parts, ns.Field)) < len(parts) {
			parts = without(parts, ns.Field)
			continue
		}
		if err != nil && fault.KindOf(err) == fault.Precondition {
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
	if lv == query.LevelSeries {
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
		if err := f.page(ctx, res); err != nil {
			return err
		}
		if res.Next == "" {
			return nil
		}
		sq.Page.Cursor = res.Next
	}
}

// examine counts one row read, and ends the query past examineMax.
func (f *finder) examine() error {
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
		if err := f.examine(); err != nil {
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
		if err := f.examine(); err != nil {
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
		if err := f.examine(); err != nil {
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
		names, err := f.personNames(ctx, *sc)
		if err != nil {
			return err
		}
		for _, t := range f.names {
			if _, had := c[t]; !had {
				continue
			}
			delete(c, t)
			c.set(t, names[t])
		}
	}
	return f.emit(c)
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
	names, err := personNames(ctx, f.stores, sc, f.names)
	if err != nil {
		f.s.log.Warn("qr: a series' metadata file cannot be read", "kind", fault.KindOf(err).String())
		return nil, &Refusal{Status: StatusUnableToProcess, Comment: "a series' metadata cannot be read now"}
	}
	return names, nil
}

// images answers the image level: the instances of the one series the
// identifier names, under the study (and patient) it names, each made a
// candidate from the catalog's row and its line of the series' metadata
// file.
func (f *finder) images(ctx context.Context, keys []matching.Key) error {
	seriesList, err := seriesOf(ctx, f.p, f.hide, keys, f.s.cfg.Now(), f.max, tooManyMatches(f.max))
	if err != nil {
		return err
	}
	if len(seriesList) == 0 {
		return nil
	}
	stores := f.s.cfg.Stores(f.p)
	defer stores.Close()
	for _, sc := range seriesList {
		lines, err := f.readLines(ctx, stores, sc.series)
		if err != nil {
			return err
		}
		seriesUID := seriesCandidate(sc.series, sc.values)
		err = eachInstance(ctx, f.p, sc.series, func(in tenant.SeriesInstance) error {
			if f.hide && in.Profile.IsZero() {
				return nil
			}
			if err := f.examine(); err != nil {
				return err
			}
			return f.emit(imageCandidate(seriesUID, in, lines[in.SOPInstanceUID]))
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// readLines reads a series' metadata file under a read slot; one that
// cannot be read is an archive that cannot answer now.
func (f *finder) readLines(ctx context.Context, stores *checkedread.Stores, sc tenant.CatalogSeries) (map[string]instanceLine, error) {
	return f.s.readLines(ctx, stores, sc)
}

// readLines reads a series' metadata file under a read slot; one that
// cannot be read is an archive that cannot answer now.
func (s *Service) readLines(ctx context.Context, stores *checkedread.Stores, sc tenant.CatalogSeries) (map[string]instanceLine, error) {
	release, err := s.cfg.Reads.Take(s.owner())
	if err != nil {
		return nil, &Refusal{Status: StatusOutOfResources, Comment: "too many reads open; try again later"}
	}
	defer release()
	lines, err := seriesLines(ctx, stores, sc)
	if err != nil {
		s.log.Warn("qr: a series' metadata file cannot be read", "kind", fault.KindOf(err).String())
		return nil, &Refusal{Status: StatusUnableToProcess, Comment: "a series' metadata cannot be read now"}
	}
	return lines, nil
}

// owner is the owner a Query/Retrieve read counts against: the receiver's,
// so its reads share the server's bound with the API's and the senders'.
func (s *Service) owner() string { return "qr:" + s.cfg.Tenant }
