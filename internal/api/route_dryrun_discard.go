// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strconv"

	"github.com/amrshadid/go-dicom/config"
	"github.com/amrshadid/go-dicom/dataset"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// MaxDryRunInstances bounds the instances one dry run judges by the discard
// rules, each a line of a metadata file read: a study past it is answered
// unreadable, never judged in part.
const MaxDryRunInstances = 200000

// errDryRunBound ends the reading of a study past MaxDryRunInstances.
var errDryRunBound = errors.New("api: the dry run's bound of instances is reached")

// discardTally is what a dry run counted for each discard rule.
type discardTally struct {
	rules []*v1.DryRunDiscard
	// read are the attributes the rules read, the only ones decoded.
	read tenant.DiscardReads
	// budget is how many instances the run may still judge.
	budget int64
}

// newDiscardTally returns the tally of the rules, with none for a version
// without discard rules.
func newDiscardTally(c *tenant.CompiledRules) *discardTally {
	t := &discardTally{budget: MaxDryRunInstances, read: c.DiscardReads()}
	for _, d := range c.Set().Discard {
		t.rules = append(t.rules, &v1.DryRunDiscard{Rule: d.Name})
	}
	return t
}

// discards judges every instance of the study by the version's discard
// rules, as a reception judges each file by itself, and counts them in m and
// in the run's tally. It returns the first instance left of each series, by
// the series' place in the list, empty for a series all of whose instances
// would have been dropped; the counts are kept only when the whole study was
// judged. why, when not empty, says why it was not.
func (r *dryRun) discards(ctx context.Context, sess tenant.RoutedStudy, seriesList []tenant.CatalogSeries, m *v1.DryRunStudy) (kept []string, why string, err error) {
	caller := tenant.Caller{CallingAETitle: sess.Route.CallingAE, CalledAETitle: sess.Route.CalledAE}
	kept = make([]string, len(seriesList))
	counts := make([]v1.DryRunDiscard, len(r.discard.rules))
	var judged, dropped, unknown int64
	for i, s := range seriesList {
		path := label.Path{Patient: sess.PatientLabel, Study: sess.StudyLabel, Series: s.Label}
		err := r.eachInstance(ctx, s, path, func(held tenant.SeriesInstance, ds *dataset.Dataset) error {
			removed, err := removedBy(ctx, r.p, held.Profile, r.removed)
			if err != nil {
				return err
			}
			ev := r.rules.EvaluateDiscard(query.Input{Dataset: ds, Catalog: tenant.RouteCatalog(caller), Removed: removed, Now: r.c.now()})
			judged++
			for _, at := range append(ev.Unknown, ev.Unusable...) {
				counts[at].UnknownInstances++
			}
			switch {
			case ev.Rule >= 0:
				dropped++
				if counts[ev.Rule].Instances++; counts[ev.Rule].Instances == 1 {
					counts[ev.Rule].Studies = 1
				}
				return nil
			case len(ev.Unknown)+len(ev.Unusable) > 0:
				unknown++
			}
			if kept[i] == "" {
				kept[i] = held.SOPInstanceUID
			}
			return nil
		})
		switch {
		case errors.Is(err, errDryRunBound):
			return nil, "the run's bound of " + strconv.Itoa(MaxDryRunInstances) + " instances is reached", nil
		case err != nil && !readable(err):
			return nil, "a series' metadata file cannot be read", nil
		case err != nil:
			return nil, "", err
		}
	}
	m.Instances, m.DroppedInstances, m.UnknownInstances = judged, dropped, unknown
	for i := range counts {
		t := r.discard.rules[i]
		t.Instances += counts[i].GetInstances()
		t.Studies += counts[i].GetStudies()
		t.UnknownInstances += counts[i].GetUnknownInstances()
	}
	return kept, "", nil
}

// eachInstance calls fn with each instance of the series the catalog holds,
// in order of SOP Instance UID, and the attributes of its header the discard
// rules read, from the series' metadata file read forward.
func (r *dryRun) eachInstance(ctx context.Context, s tenant.CatalogSeries, path label.Path, fn func(tenant.SeriesInstance, *dataset.Dataset) error) error {
	src, _, err := r.c.metadataSource(ctx, r.p, r.tenant, s, path, r.stores, false)
	if err != nil {
		return err
	}
	// The headers were written by the archive: the library's warnings on
	// them are no news here (archivedFirst).
	quiet := config.WithLogger(ctx, slog.New(slog.DiscardHandler))
	var rd *sidecar.Reader
	var body io.Closer
	defer func() {
		if body != nil {
			_ = body.Close()
		}
	}()
	page := master.Page{Limit: MaxPageSize}
	for {
		held, next, err := r.p.ListHeldInstances(ctx, path, page)
		if err != nil {
			return err
		}
		if r.discard.budget -= int64(len(held)); r.discard.budget < 0 {
			return errDryRunBound
		}
		for _, h := range held {
			// The headers are the originals when the study was archived as
			// received, which a masked key may not learn through the counts.
			if err := refuseAsReceived(r.d, h); err != nil {
				return err
			}
			var line sidecar.Instance
			if rd == nil {
				rd, body, line, err = src.lineOf(ctx, h.SOPInstanceUID, nil)
			} else {
				line, err = nextInstance(rd, h.SOPInstanceUID)
			}
			if err != nil {
				return err
			}
			js := []byte(line.Dataset)
			if line.DatasetOmitted {
				if js, err = src.plainDataset(ctx, h, 0); err != nil {
					return err
				}
			}
			ds, err := partOfHeader(quiet, js, r.discard.read)
			if err != nil {
				return err
			}
			if err := fn(h, ds); err != nil {
				return err
			}
		}
		if next == "" {
			return nil
		}
		page.Cursor = next
	}
}

// partOfHeader decodes the attributes read names of a header in DICOM JSON
// (PS3.18 F.2), so judging one of thousands costs what the rules read of it
// and not its whole.
func partOfHeader(ctx context.Context, js []byte, read tenant.DiscardReads) (*dataset.Dataset, error) {
	bad := func() (*dataset.Dataset, error) { return nil, fault.New(fault.DataLoss, messageBadSidecar) }
	if len(js) == 0 {
		return bad()
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(js, &all); err != nil {
		return bad()
	}
	part := map[string]json.RawMessage{}
	for k, v := range all {
		t, err := strconv.ParseUint(k, 16, 32)
		if err != nil || len(k) != 8 {
			return bad()
		}
		if read.Reads(uint32(t)) {
			part[k] = v
		}
	}
	text, err := json.Marshal(part)
	if err != nil {
		return bad()
	}
	ds := dataset.NewDataset()
	if err := ds.FromDICOMJSONStringWithContext(ctx, string(text)); err != nil {
		return bad()
	}
	return ds, nil
}
