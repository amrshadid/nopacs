// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// instanceRow is an instance a search reads: the series that holds it and
// its row of the catalog.
type instanceRow struct {
	series tenant.CatalogSeries
	held   tenant.SeriesInstance
}

// seriesInstances iterates the instances of the series another iterator
// yields, series after series, each in order of SOP Instance UID. A
// search sets omit: an instance archived as received is then yielded for
// the search to leave out of a masked key's answer, not refused, as a
// search of studies or series leaves such rows out.
type seriesInstances struct {
	x          *webRequest
	seriesList iterator[tenant.CatalogSeries]
	size       int
	omit       bool
	series     tenant.CatalogSeries
	cur        iterator[tenant.SeriesInstance]
}

// next returns the next instance.
func (it *seriesInstances) next(ctx context.Context) (instanceRow, bool, error) {
	for {
		if it.cur != nil {
			in, ok, err := it.cur.next(ctx)
			if err != nil {
				return instanceRow{}, false, err
			}
			if ok {
				return instanceRow{series: it.series, held: in}, true, nil
			}
		}
		s, ok, err := it.seriesList.next(ctx)
		if err != nil || !ok {
			return instanceRow{}, false, err
		}
		it.series = s
		if it.omit {
			it.cur = it.x.listedOf(s, it.size)
		} else {
			it.cur = it.x.heldOf(s, it.size)
		}
	}
}

// listedOf iterates the instances a series holds, those archived as
// received among them: for a search, which leaves them out of a masked
// key's answer row by row (asReceivedRow) before anything of them is read.
func (x *webRequest) listedOf(s tenant.CatalogSeries, size int) iterator[tenant.SeriesInstance] {
	path := pathOf(s)
	return pagesOf(func(ctx context.Context, page master.Page) ([]tenant.SeriesInstance, string, error) {
		return x.p.ListHeldInstances(ctx, path, page)
	}, size)
}

// heldOf iterates the instances a series holds. A page that holds an
// instance archived as received ends a masked key's request, before
// anything of it is read (refuseAsReceived).
func (x *webRequest) heldOf(s tenant.CatalogSeries, size int) iterator[tenant.SeriesInstance] {
	path := pathOf(s)
	return pagesOf(func(ctx context.Context, page master.Page) ([]tenant.SeriesInstance, string, error) {
		held, next, err := x.p.ListHeldInstances(ctx, path, page)
		if err != nil {
			return nil, "", err
		}
		for _, in := range held {
			if err := refuseAsReceived(x.d, in); err != nil {
				return nil, "", err
			}
		}
		return held, next, nil
	}, size)
}

// heldInstance reads one instance a series holds, as HeldInstance does. One
// archived as received is NotFound to a masked key, as an instance the
// series lacks: a refusal would tell the key its SOP Instance UID is held.
func (x *webRequest) heldInstance(ctx context.Context, s tenant.CatalogSeries, uid string) (tenant.SeriesInstance, error) {
	in, err := x.p.HeldInstance(ctx, pathOf(s), uid)
	if err != nil {
		return in, err
	}
	if refuseAsReceived(x.d, in) != nil {
		return tenant.SeriesInstance{}, fault.New(fault.NotFound, messageNoWebInstance)
	}
	return in, nil
}

// seriesHidden reports whether a masked key's search leaves out series s:
// it, or its study, holds an instance archived as received.
func (x *webRequest) seriesHidden(ctx context.Context, s tenant.CatalogSeries) (bool, error) {
	if !x.d.Masked() {
		return false, nil
	}
	if s.AsReceived {
		return true, nil
	}
	sess, err := x.p.CatalogStudy(ctx, s.PatientLabel, s.StudyLabel)
	return sess.AsReceived, err
}

// searchInstances answers a search of instances: of one series, of one
// study, or of the tenant, the series read by label and each series'
// instances in order of SOP Instance UID. A key other than the UIDs is
// matched on the instance's line of its series' metadata file, which is
// read forward with the instances, so a series' file is read once.
func (x *webRequest) searchInstances(ctx context.Context, q dicomweb.Query, ls *lines) (searchAnswer, error) {
	studyKey, byStudy := q.Key(dicomweb.TagStudyInstanceUID)
	seriesKey, bySeries := q.Key(dicomweb.TagSeriesInstanceUID)
	sopKey, bySOP := q.Key(dicomweb.TagSOPInstanceUID)
	if (byStudy && studyKey.Match != dicomweb.MatchSingle) || (bySeries && seriesKey.Match != dicomweb.MatchSingle) {
		return searchAnswer{}, &dicomweb.Error{Status: http.StatusBadRequest, Message: "a search of instances names at most one study and one series"}
	}
	conds, perr := keyConditions(q)
	if perr != nil {
		return searchAnswer{}, perr
	}
	names := fuzzyConds(conds)
	var it iterator[instanceRow]
	switch {
	case bySeries:
		var (
			s   tenant.CatalogSeries
			err error
		)
		if byStudy {
			s, err = x.series(ctx, studyKey.Value, seriesKey.Value)
		} else {
			var ok bool
			if s, ok, err = x.seriesByUID(ctx, seriesKey.Value); err == nil && !ok {
				err = fault.New(fault.NotFound, messageNoSeries)
			}
		}
		if err != nil {
			return searchAnswer{}, err
		}
		// A series a masked key does not see is answered as one the tenant
		// does not hold, before any row is read: walked, its rows would be
		// passed over and counted, and a search refused as too broad over a
		// large one would tell the key its original UID exists.
		if hidden, err := x.seriesHidden(ctx, s); err != nil || hidden {
			if err != nil {
				return searchAnswer{}, err
			}
			it = none[instanceRow]{}
			break
		}
		if bySOP {
			var rows []instanceRow
			for _, u := range uidsOf(sopKey) {
				in, err := x.p.HeldInstance(ctx, pathOf(s), u)
				if fault.KindOf(err) == fault.NotFound {
					continue
				}
				if err != nil {
					return searchAnswer{}, err
				}
				rows = append(rows, instanceRow{series: s, held: in})
			}
			it = &rowsOf[instanceRow]{rows: rows}
			break
		}
		it = &seriesInstances{x: x, seriesList: &rowsOf[tenant.CatalogSeries]{rows: []tenant.CatalogSeries{s}}, size: pageSize(q), omit: true}
	case byStudy:
		sess, err := x.study(ctx, studyKey.Value)
		if err != nil {
			return searchAnswer{}, err
		}
		it = &seriesInstances{x: x, size: pageSize(q), omit: true,
			seriesList: x.seriesPages(tenant.SeriesFilter{PatientLabel: sess.PatientLabel, StudyLabel: sess.Label, Order: tenant.OrderLabel}, master.MaxPageLimit)}
	default:
		it = &seriesInstances{x: x, size: pageSize(q), omit: true, seriesList: x.seriesPages(tenant.SeriesFilter{Order: tenant.OrderLabel}, master.MaxPageLimit)}
	}
	// A row archived as received, or in a series or study that holds one,
	// is left out of a masked key's search, as a search of studies or
	// series leaves it out: the answer holds the instance's header and the
	// study's and series' values, which may be the sender's. The series
	// lists are cut in the query (tenant.OriginalsOmitted); the instance
	// and its study are read here, before any line of the row is.
	studies := studiesOf(x)
	asReceivedRow := func(row instanceRow) (bool, error) {
		if !x.d.Masked() {
			return false, nil
		}
		if row.series.AsReceived || row.held.Profile.IsZero() {
			return true, nil
		}
		sess, err := studies(ctx, row.series)
		return sess.AsReceived, err
	}
	// The length of each kept row's data set is what its result may take:
	// the result holds the data set's members and what the catalog says,
	// never more. A row whose line a key read has it from that read; the
	// others are read once the rows are found, so the rows a search passes
	// over by its offset are never read for it.
	cost := map[string]int64{}
	lineOf := func(row instanceRow) (sidecar.Instance, error) {
		sl, err := ls.of(ctx, row.series)
		if err != nil {
			return sidecar.Instance{}, err
		}
		line, err := sl.full(ctx, row.held)
		if err != nil {
			return line, err
		}
		cost[row.held.Key] = int64(len(line.Dataset)) + webResultOverhead
		return line, nil
	}
	keep := func(row instanceRow) (bool, error) {
		if !x.opensRow(row.series.StudyID) {
			return false, nil
		}
		if left, err := asReceivedRow(row); err != nil || left {
			return false, err
		}
		// A key other than the UIDs is matched on the instance's line of its
		// series' metadata file, read at the first such key.
		var members map[string]json.RawMessage
		values := func(t tag.Tag) ([]string, error) {
			switch t {
			case dicomweb.TagSeriesInstanceUID:
				return []string{row.series.SeriesUID}, nil
			case dicomweb.TagSOPInstanceUID:
				return []string{row.held.SOPInstanceUID}, nil
			}
			if members == nil {
				line, err := lineOf(row)
				if err != nil {
					return nil, err
				}
				if members = datasetMembers(line.Dataset); members == nil {
					members = map[string]json.RawMessage{}
				}
			}
			return dicomweb.ElementValues(members[t.Hex()]), nil
		}
		if ok, err := rowMatches(conds, skipStudy, values); err != nil || !ok {
			return false, err
		}
		return namesMatch(names, values)
	}
	rows, more, err := walk(ctx, it, keep, q.Offset, q.Limit, x.c.passedBound())
	short, err := stoppedShort(names, err)
	if err != nil {
		return searchAnswer{}, err
	}
	costs := make([]int64, len(rows))
	for i, row := range rows {
		c, ok := cost[row.held.Key]
		if !ok {
			if _, err := lineOf(row); err != nil {
				return searchAnswer{}, err
			}
			c = cost[row.held.Key]
		}
		costs[i] = c
	}
	if n := answerFits(costs, x.c.answerBound()); n < len(rows) {
		rows, more = rows[:n], true
	}
	want := q.Returned()
	all := q.AllAttributes()
	return searchAnswer{n: len(rows), more: more, short: short, each: func(ctx context.Context, yield func(*dicomweb.Result) error) error {
		for _, row := range rows {
			s := row.series
			sess, err := studies(ctx, s)
			if err != nil {
				return err
			}
			sl, err := ls.of(ctx, s)
			if err != nil {
				return err
			}
			line, err := sl.full(ctx, row.held)
			if err != nil {
				return err
			}
			r := dicomweb.NewResult()
			x.instanceAttributes(r, sess, s, row.held, line, want)
			x.seriesAttributes(r, sess, s, want)
			x.studyAttributes(r, sess, want)
			r.FromDataset(datasetMembers(line.Dataset), func(key string) bool {
				if pixelMembers[key] || !x.answerable(key) {
					return false
				}
				return all || wantKey(want, key)
			})
			if err := yield(r); err != nil {
				return err
			}
		}
		return nil
	}}, nil
}

// The bound of a search's answer of instances, whose results may each hold
// a data set of up to sidecar.MaxDataset (includefield=all).
const (
	// webMaxAnswer is the most bytes of results one answer holds: the
	// rows past it are left for the next page, with the Warning that more
	// match (PS3.18 8.3.4.4), as rows past the limit are.
	webMaxAnswer = 64 << 20
	// webResultOverhead is what a result may take beyond its data set's
	// members: the attributes the catalog answers and the Retrieve URL.
	webResultOverhead = 4 << 10
)

// answerBound returns the most bytes of results one DICOMweb answer holds:
// webMaxAnswer, or a test's smaller bound.
func (c *core) answerBound() int64 {
	if c.seams.maxAnswer > 0 {
		return c.seams.maxAnswer
	}
	return webMaxAnswer
}

// tooLargeToAnswer is the refusal of an answer that would hold an instance
// it cannot hold whole: its header past receiver.header-limit, or its
// DICOM JSON past what one answer holds. It is 413 Content Too Large, the
// status PS3.18 10.6.3 gives an answer a server will not make for its size
// (a search too broad), and never 429 Too Many Requests (RFC 6585 4), which
// says the same request may pass later: this one never does while the
// instance and the bound stay as they are, and a client that obeys a 429
// would ask again for nothing. 429 stays for a bound that passes, such as
// the reads open at once. The message says what answers the header instead.
func tooLargeToAnswer(message string) *dicomweb.Error {
	return &dicomweb.Error{Status: http.StatusRequestEntityTooLarge, Message: message}
}

// answerFits returns how many of the results whose sizes are costs, in
// order, fit in max bytes together: always the first, so an answer of one
// large result is answered, and then as many as stay within max.
func answerFits(costs []int64, max int64) int {
	total := int64(0)
	for i, c := range costs {
		if i > 0 && total+c > max {
			return i
		}
		total += c
	}
	return len(costs)
}

// instanceAttributes puts what the catalog and the instance's line hold of
// it beyond its data set.
func (x *webRequest) instanceAttributes(r *dicomweb.Result, sess tenant.CatalogStudy, s tenant.CatalogSeries, held tenant.SeriesInstance, line sidecar.Instance, want map[tag.Tag]bool) {
	set := func(t tag.Tag, vr dataelem.VR, v any) {
		if want[t] {
			r.Set(t, vr, v)
		}
	}
	set(dicomweb.TagSOPInstanceUID, dataelem.UI, held.SOPInstanceUID)
	set(dicomweb.TagInstanceAvailability, dataelem.CS, instanceAvailability)
	if line.TransferSyntax != "" {
		set(dicomweb.TagAvailableTransferSyntaxUID, dataelem.UI, line.TransferSyntax)
	}
	set(dicomweb.TagRetrieveURL, dataelem.UR, x.base()+"/studies/"+sess.StudyUID+"/series/"+s.SeriesUID+"/instances/"+held.SOPInstanceUID)
}
