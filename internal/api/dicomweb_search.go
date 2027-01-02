// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A search (QIDO-RS, PS3.18 10.6) reads the catalog at DICOM's own levels:
// the catalog's studies, its series, and the instances a series holds. A key is matched by an index where the catalog has one,
// and every key is matched on each row read, so a key the index does not
// serve narrows what the index served.
//
// PatientID is the patient's label. On an archive that de-identifies, the
// label is the identifier the archive gives the person, and the files'
// own Patient ID was replaced; the label is what the catalog holds and
// indexes, so a search by PatientID is a search by patient, and every
// result answers the label as its PatientID.

// The keys each level matches, beyond the UIDs of its path. A key outside
// these is refused with 400, naming them: the attributes at the instance
// level are matched from the metadata files, whatever they are.
var (
	studyKeys  = []tag.Tag{dicomweb.TagStudyInstanceUID, dicomweb.TagPatientID, dicomweb.TagStudyDate, dicomweb.TagModalitiesInStudy}
	seriesKeys = []tag.Tag{dicomweb.TagStudyInstanceUID, dicomweb.TagSeriesInstanceUID, dicomweb.TagModality, dicomweb.TagSeriesDescription, dicomweb.TagSeriesNumber}
)

// instanceAvailability is Instance Availability (0008,0056) of everything
// the catalog holds: on a storage the server reads now (PS3.4 C.4.23.1.1).
const instanceAvailability = "ONLINE"

// searchAnswer is what a search answers: how many results, whether more match
// than it holds, and the results themselves, each made from the catalog
// and its series' metadata file only as it is written, so an answer is
// never held whole.
type searchAnswer struct {
	n    int
	more bool
	// short says the search met its bound on the rows read before it had
	// read every one, so rows that match may be missing from it, whatever the
	// offset (stoppedShort).
	short bool
	each  func(ctx context.Context, yield func(*dicomweb.Result) error) error
}

// search answers a search: its results as a JSON array streamed one result
// at a time (PS3.18 10.6.3.3), under one of the caller's open reads, which
// it holds from its first read of the catalog and the series' metadata
// files to its last byte. Everything that decides the answer's head (its
// status, its Warnings) is known before the first result is written: the
// rows are found first, from the catalog and the lines matched, and the
// results made after.
func (x *webRequest) search(ctx context.Context) error {
	media, perr := dicomweb.AcceptJSON(x.r)
	if perr != nil {
		return x.refuse(perr)
	}
	q, perr := dicomweb.ParseQuery(x.res, x.r.URL.RawQuery)
	if perr != nil {
		return x.refuse(perr)
	}
	if kw := q.Keywords(); kw != "" {
		x.details = withDetails(x.details, map[string]string{detailKeys: clip(kw, master.MaxAuditFieldLength-8)})
	}
	if perr := checkKeys(q); perr != nil {
		return x.refuse(perr)
	}
	if err := x.holdRead(); err != nil {
		return x.fail(err)
	}
	ls := x.newLines()
	ls.max = webMaxMetadataRead
	defer ls.closeAll()
	var (
		ans searchAnswer
		err error
	)
	// Bound after the query was judged, so a query the protocol refuses is
	// refused alike however it came.
	switch open := x.bindSearch(&q); {
	case !open:
	case q.Level == dicomweb.Study:
		ans, err = x.searchStudies(ctx, q, ls)
	case q.Level == dicomweb.Series:
		ans, err = x.searchSeries(ctx, q, ls)
	default:
		ans, err = x.searchInstances(ctx, q, ls)
	}
	if ls.exceeded() {
		return x.refuse(errReadTooMuch)
	}
	if perr := (*dicomweb.Error)(nil); errors.As(err, &perr) {
		return x.refuse(perr)
	}
	if fault.KindOf(err) == fault.NotFound {
		// A study, a series or a patient the search names that the tenant
		// does not hold matches nothing.
		ans, err = searchAnswer{}, nil
	}
	if err != nil {
		return x.fail(err)
	}
	masked, err := x.c.maskApplies(ctx, x.d, x.st)
	if err != nil {
		return x.fail(err)
	}
	h := x.w.Header()
	// The Warnings are of a success: set with its status, so an answer
	// that fails before it begins carries none.
	warn := func() {
		if q.Capped {
			h.Add("Warning", dicomweb.Warning(x.r, dicomweb.WarnCapped))
		}
		if ans.more {
			h.Add("Warning", dicomweb.Warning(x.r, dicomweb.WarnMore))
		}
		if ans.short {
			h.Add("Warning", dicomweb.Warning(x.r, dicomweb.WarnExamined))
		}
		if masked {
			h.Add("Warning", dicomweb.Warning(x.r, dicomweb.WarnMasked))
		}
	}
	if ans.n == 0 {
		// No match is a success with nothing in it: 200 with an empty
		// array, not 204 (PS3.18 10.6.3, as CP-2473 corrects it). A client
		// reads the body as the list it asked for; a 204 is a status some
		// of them take for a failure.
		if err := x.stillOpen(ctx); err != nil {
			return x.c.toAPI(x.d, err)
		}
		warn()
		h.Set("Content-Type", media)
		x.w.WriteHeader(http.StatusOK)
		if x.r.Method != http.MethodHead {
			if _, err := io.WriteString(x.w, "[]"); err != nil {
				x.c.record(x.d, x.st, master.OutcomeFailed, "the answer ended before its last byte", x.facts(map[string]string{detailResults: "0"}))
				return nil
			}
		}
		x.done(0)
		return nil
	}
	stream, stop, err := x.openStream(ctx, func() {
		warn()
		h.Set("Content-Type", media)
		x.w.WriteHeader(http.StatusOK)
	})
	if err != nil {
		return x.fail(err)
	}
	defer stop()
	if x.r.Method == http.MethodHead {
		return stream.end(nil, ans.n)
	}
	// Making the results reads again the lines of the rows kept, which the
	// search's reads bounded; they have an allowance of their own, as
	// large, so the bound holds for the whole request.
	ls.max = ls.read + webMaxMetadataRead
	sent := 0
	sep := "["
	err = ans.each(stream.ctx, func(r *dicomweb.Result) error {
		if x.c.seams.resultMade != nil {
			x.c.seams.resultMade()
		}
		b, err := json.Marshal(r)
		if err != nil {
			return fault.Wrap(fault.Internal, err, "api: a search's result cannot be written as DICOM JSON")
		}
		if _, err := io.WriteString(stream, sep); err != nil {
			return err
		}
		sep = ","
		if _, err := stream.Write(b); err != nil {
			return err
		}
		sent++
		return nil
	})
	if err == nil {
		_, err = io.WriteString(stream, "]")
	}
	if err != nil && !stream.begun && ls.exceeded() {
		stop()
		return x.refuse(errReadTooMuch)
	}
	return stream.end(err, sent)
}

// checkKeys refuses a key the level does not match.
func checkKeys(q dicomweb.Query) *dicomweb.Error {
	var allowed []tag.Tag
	switch q.Level {
	case dicomweb.Study:
		allowed = studyKeys
	case dicomweb.Series:
		allowed = seriesKeys
	default:
		return nil
	}
	for _, k := range q.Keys {
		ok := false
		for _, t := range allowed {
			ok = ok || t == k.Tag
		}
		// At the series level every attribute the search tables index is
		// matched by them; at the study level, the patient's and the study's;
		// at both, an instance's, by the instance rows.
		ok = ok || (q.Level == dicomweb.Series && (indexedKey(k) || instanceKey(k))) || (q.Level == dicomweb.Study && (studyIndexedKey(k.Tag) || instanceKey(k) || seriesHeldKey(k)))
		if !ok {
			names := make([]string, len(allowed))
			for i, t := range allowed {
				names[i] = t.GetKeyword()
			}
			return &dicomweb.Error{Status: http.StatusBadRequest,
				Message: "matching on " + k.Keyword + " is not served at the " + q.Level.String() + " level; it matches " + strings.Join(names, ", ") + searchKeysNote(q.Level)}
		}
	}
	return nil
}

// seriesPages iterates a list of series a search answers whole: a masked key
// is listed none archived as received (tenant.OriginalsOmitted).
func (x *webRequest) seriesPages(f tenant.SeriesFilter, size int) iterator[tenant.CatalogSeries] {
	return pagesOf(func(ctx context.Context, page master.Page) ([]tenant.CatalogSeries, string, error) {
		f.Originals = omittedFor(x.d)
		got, err := x.p.ListSeries(ctx, f, page)
		return got.Items, got.Next, err
	}, size)
}

// series iterates a list of series.
func (x *webRequest) seriesList(f tenant.SeriesFilter, size int) iterator[tenant.CatalogSeries] {
	return pagesOf(func(ctx context.Context, page master.Page) ([]tenant.CatalogSeries, string, error) {
		f.Originals = originalsFor(x.d)
		got, err := x.p.ListSeries(ctx, f, page)
		return got.Items, got.Next, err
	}, size)
}

// uidsOf returns the UIDs a UID key names.
func uidsOf(k dicomweb.Key) []string {
	if k.Match == dicomweb.MatchList {
		return k.UIDs
	}
	return []string{k.Value}
}

// studyAttributes puts what the catalog holds of a study's Study Instance UID.
func (x *webRequest) studyAttributes(r *dicomweb.Result, s tenant.CatalogStudy, want map[tag.Tag]bool) {
	set := func(t tag.Tag, vr dataelem.VR, v any) {
		if want[t] {
			r.Set(t, vr, v)
		}
	}
	set(dicomweb.TagStudyInstanceUID, dataelem.UI, s.StudyUID)
	set(dicomweb.TagPatientID, dataelem.LO, s.PatientLabel)
	if s.StudyDate != "" {
		set(dicomweb.TagStudyDate, dataelem.DA, s.StudyDate)
	}
	if len(s.Modalities) > 0 {
		set(dicomweb.TagModalitiesInStudy, dataelem.CS, s.Modalities)
	}
	set(dicomweb.TagNumberOfStudyRelatedSeries, dataelem.IS, strconv.FormatInt(s.Series, 10))
	set(dicomweb.TagNumberOfStudyRelatedInstances, dataelem.IS, strconv.FormatInt(s.Instances, 10))
	set(dicomweb.TagInstanceAvailability, dataelem.CS, instanceAvailability)
	set(dicomweb.TagRetrieveURL, dataelem.UR, x.base()+"/studies/"+s.StudyUID)
}

// fillStudy puts the attributes a search returns that the catalog does
// not hold, from the first line of the metadata file of the study's
// first series by label: attributes of the study and the patient, the same
// in each of its files.
func (x *webRequest) fillStudy(ctx context.Context, r *dicomweb.Result, s tenant.CatalogStudy, want map[tag.Tag]bool, ls *lines) error {
	got, err := x.p.ListSeries(ctx, tenant.SeriesFilter{PatientLabel: s.PatientLabel, StudyLabel: s.Label, Order: tenant.OrderLabel}, master.Page{Limit: 1})
	if err != nil || len(got.Items) == 0 {
		return err
	}
	return x.fillFrom(ctx, r, got.Items[0], want, ls)
}

// fillFrom puts the attributes want names that r does not hold, from the line
// of the series' metadata file of the lowest instance the catalog shows, or
// from where the values are when the line omitted them for their length
// (fillOmitted). It is not always the file's first line: that of an instance
// a delete hides stays until the purge, and its values, a patient's name
// among them, are not the series' any more.
func (x *webRequest) fillFrom(ctx context.Context, r *dicomweb.Result, s tenant.CatalogSeries, want map[tag.Tag]bool, ls *lines) error {
	held, _, err := x.p.ListHeldInstances(ctx, pathOf(s), master.Page{Limit: 1})
	if err != nil || len(held) == 0 {
		return err
	}
	// One archived as received holds the sender's values, which a masked key
	// is refused.
	if err := refuseAsReceived(x.d, held[0]); err != nil {
		return err
	}
	sl, err := ls.of(ctx, s)
	if err != nil {
		return err
	}
	in, err := sl.lowest(ctx, held[0].SOPInstanceUID)
	if err != nil {
		return err
	}
	if in.DatasetOmitted {
		return x.fillOmitted(ctx, r, s, in.SOPInstanceUID, want, sl)
	}
	r.FromDataset(datasetMembers(in.Dataset), func(key string) bool { return x.answerable(key) && wantKey(want, key) })
	return nil
}

// wantKey reports whether want names the attribute of a member key.
func wantKey(want map[tag.Tag]bool, key string) bool {
	v, err := strconv.ParseUint(key, 16, 32)
	return err == nil && len(key) == 8 && want[tag.Tag(v)]
}

// searchSeries answers a search of series: within one study, by Series
// Instance UID, of a modality, by series description, or all newest first.
func (x *webRequest) searchSeries(ctx context.Context, q dicomweb.Query, ls *lines) (searchAnswer, error) {
	studyKey, byStudy := q.Key(dicomweb.TagStudyInstanceUID)
	seriesKey, bySeries := q.Key(dicomweb.TagSeriesInstanceUID)
	modality, byModality := q.Key(dicomweb.TagModality)
	desc, byDesc := q.Key(dicomweb.TagSeriesDescription)
	if byStudy && studyKey.Match != dicomweb.MatchSingle {
		return searchAnswer{}, &dicomweb.Error{Status: http.StatusBadRequest, Message: "a search of series names one study"}
	}
	// The keys the search tables index are matched by them, in order of the
	// series' ids, so no row is read to be set aside; every other request is
	// served from the catalog's lists.
	conds, perr := keyConditions(q)
	if perr != nil {
		return searchAnswer{}, perr
	}
	ss := seriesSearchOf(q, conds)
	names, matched := fuzzyConds(conds), map[string]bool{}
	if err := x.namesFilled(ctx, names); err != nil {
		return searchAnswer{}, err
	}
	viaSearch := ss.used && (ss.extended || !x.c.seams.seriesFromCatalog)
	fromCatalog := func() (iterator[tenant.CatalogSeries], error) {
		switch {
		case byStudy:
			sess, err := x.study(ctx, studyKey.Value)
			if err != nil {
				return nil, err
			}
			if bySeries {
				rows, err := x.seriesOfStudy(ctx, studyKey.Value, uidsOf(seriesKey))
				return &rowsOf[tenant.CatalogSeries]{rows: rows}, err
			}
			return x.seriesPages(tenant.SeriesFilter{PatientLabel: sess.PatientLabel, StudyLabel: sess.Label, Order: tenant.OrderLabel}, pageSize(q)), nil
		case bySeries:
			var rows []tenant.CatalogSeries
			for _, u := range uidsOf(seriesKey) {
				s, ok, err := x.seriesByUID(ctx, u)
				if err != nil {
					return nil, err
				}
				if ok {
					rows = append(rows, s)
				}
			}
			return &rowsOf[tenant.CatalogSeries]{rows: rows}, nil
		case byModality && modality.Match == dicomweb.MatchSingle:
			if tenant.ValidateModality(modality.Value) != nil {
				return none[tenant.CatalogSeries]{}, nil
			}
			return x.seriesPages(tenant.SeriesFilter{Modality: modality.Value}, pageSize(q)), nil
		case byDesc && (desc.Match == dicomweb.MatchSingle || dicomweb.LiteralPrefix(desc.Value) != ""):
			prefix := desc.Value
			if desc.Match == dicomweb.MatchWildcard {
				prefix = dicomweb.LiteralPrefix(desc.Value)
			}
			if len([]rune(prefix)) > tenant.MaxSeriesDescriptionLength {
				return none[tenant.CatalogSeries]{}, nil
			}
			return x.seriesPages(tenant.SeriesFilter{DescriptionPrefix: prefix, Order: tenant.OrderSeriesDescription}, pageSize(q)), nil
		}
		return x.seriesPages(tenant.SeriesFilter{}, pageSize(q)), nil
	}
	var (
		it  iterator[tenant.CatalogSeries]
		err error
	)
	if viaSearch {
		studyUID := ""
		if byStudy {
			// A study the tenant does not hold matches nothing, as it does
			// through the catalog's lists.
			if _, err := x.study(ctx, studyKey.Value); err != nil {
				return searchAnswer{}, err
			}
			studyUID = studyKey.Value
		}
		if len(names) > 0 {
			it = x.fuzzySeries(narrowedByNames(query.LevelSeries, ss.cond, names), studyUID, names, matched)
		} else {
			it = x.searchedSeries(ss.cond, studyUID, pageSize(q))
		}
	} else if it, err = fromCatalog(); err != nil {
		return searchAnswer{}, err
	}
	studies := studiesOf(x)
	keep := func(s tenant.CatalogSeries) (bool, error) {
		if !x.opensRow(s.StudyID) {
			return false, nil
		}
		if len(names) > 0 && !matched[s.ID] {
			return false, nil
		}
		if x.d.Masked() {
			// A series that holds an instance archived as received, or sits
			// in a study that does, is left out of a masked key's search: the
			// answer holds the study's values too. The list is cut in the
			// query for the series' own flag (tenant.OriginalsOmitted, or the
			// search tables' Hide), and the search tables' for the study's too
			// (HideMixed); the study's is read here for any path that is not.
			if s.AsReceived {
				return false, nil
			}
			sess, err := studies(ctx, s)
			if err != nil {
				return false, err
			}
			if sess.AsReceived {
				return false, nil
			}
		}
		// The keys the search tables matched, which every row of the search
		// is of, and the study's, whose study every row of a study's
		// search is in, are set aside.
		return rowMatches(conds, func(k dicomweb.Key) bool { return skipStudy(k) || (viaSearch && (indexedKey(k) || instanceKey(k))) }, seriesValues(s))
	}
	rows, more, err := walk(ctx, it, keep, q.Offset, q.Limit, x.c.passedBound())
	if err != nil && viaSearch {
		switch kind := fault.KindOf(err); {
		case ss.extended && (kind == fault.Invalid || kind == fault.Precondition):
			// No index serves what was asked of an attribute no other path
			// matches (a 400 that says what to ask instead), or its column is
			// still being filled (a 503 that ends by itself).
			if perr, ok := searchRefusal(err); ok {
				return searchAnswer{}, perr
			}
		case !ss.extended && (kind == fault.Invalid || kind == fault.Precondition):
			// A key the catalog also holds that the tables refuse (a pattern
			// no index serves, a column still being filled) is matched from
			// the catalog's lists, as before them.
			viaSearch = false
			if it, err = fromCatalog(); err != nil {
				return searchAnswer{}, err
			}
			rows, more, err = walk(ctx, it, keep, q.Offset, q.Limit, x.c.passedBound())
		}
	}
	short, err := stoppedShort(names, err)
	if err != nil {
		return searchAnswer{}, err
	}
	want := q.Returned()
	return searchAnswer{n: len(rows), more: more, short: short, each: func(ctx context.Context, yield func(*dicomweb.Result) error) error {
		for _, s := range rows {
			sess, err := studies(ctx, s)
			if err != nil {
				return err
			}
			r := dicomweb.NewResult()
			x.seriesAttributes(r, sess, s, want)
			x.studyAttributes(r, sess, want)
			if err := x.fillFrom(ctx, r, s, want, ls); err != nil {
				return err
			}
			if err := yield(r); err != nil {
				return err
			}
		}
		return nil
	}}, nil
}

// studiesOf returns what finds the study of a series, each study read
// from the catalog once for a request's results.
func studiesOf(x *webRequest) func(ctx context.Context, s tenant.CatalogSeries) (tenant.CatalogStudy, error) {
	held := map[[2]string]tenant.CatalogStudy{}
	return func(ctx context.Context, s tenant.CatalogSeries) (tenant.CatalogStudy, error) {
		key := [2]string{s.PatientLabel, s.StudyLabel}
		if sess, ok := held[key]; ok {
			return sess, nil
		}
		sess, err := x.p.CatalogStudy(ctx, s.PatientLabel, s.StudyLabel)
		if err != nil {
			return sess, err
		}
		held[key] = sess
		return sess, nil
	}
}

// seriesOfStudy returns the series of the Series Instance UID of a study the tenant
// holds, in the order of the UIDs.
func (x *webRequest) seriesOfStudy(ctx context.Context, studyUID string, seriesUID []string) ([]tenant.CatalogSeries, error) {
	labels, err := x.p.CatalogLabels(ctx, studyUID, seriesUID)
	if err != nil || labels.Study == nil {
		return nil, err
	}
	var out []tenant.CatalogSeries
	for _, u := range seriesUID {
		l, ok := labels.Series[u]
		if !ok {
			continue
		}
		s, err := x.p.CatalogSeries(ctx, label.Path{Patient: labels.Study.PatientLabel, Study: labels.Study.StudyLabel, Series: l})
		if fault.KindOf(err) == fault.NotFound {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// seriesByUID returns the series of a Series Instance UID, found by the
// catalog's list of a series' instances: the key of its first instance
// names the series' labels (package layout).
func (x *webRequest) seriesByUID(ctx context.Context, seriesUID string) (tenant.CatalogSeries, bool, error) {
	held, _, err := x.p.SeriesInstances(ctx, seriesUID, master.Page{Limit: 1})
	if err != nil || len(held) == 0 {
		return tenant.CatalogSeries{}, false, err
	}
	k, err := layout.Parse(held[0].Key)
	if err != nil {
		return tenant.CatalogSeries{}, false, fault.Wrap(fault.Internal, err, "api: an instance's key is not a key of the layout")
	}
	s, err := x.p.CatalogSeries(ctx, k.Path)
	if fault.KindOf(err) == fault.NotFound {
		return s, false, nil
	}
	return s, err == nil, err
}

// seriesAttributes puts what the catalog holds of a series' Series Instance UID.
func (x *webRequest) seriesAttributes(r *dicomweb.Result, sess tenant.CatalogStudy, s tenant.CatalogSeries, want map[tag.Tag]bool) {
	set := func(t tag.Tag, vr dataelem.VR, v any) {
		if want[t] {
			r.Set(t, vr, v)
		}
	}
	set(dicomweb.TagSeriesInstanceUID, dataelem.UI, s.SeriesUID)
	if s.Values.Modality != "" {
		set(dicomweb.TagModality, dataelem.CS, s.Values.Modality)
	}
	if s.Values.SeriesDescription != "" {
		set(dicomweb.TagSeriesDescription, dataelem.LO, s.Values.SeriesDescription)
	}
	if s.Values.HasSeriesNumber {
		set(dicomweb.TagSeriesNumber, dataelem.IS, strconv.Itoa(int(s.Values.SeriesNumber)))
	}
	set(dicomweb.TagNumberOfSeriesRelatedInstances, dataelem.IS, strconv.FormatInt(s.Instances, 10))
	set(dicomweb.TagRetrieveURL, dataelem.UR, x.base()+"/studies/"+sess.StudyUID+"/series/"+s.SeriesUID)
}
