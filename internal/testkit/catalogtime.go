// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"context"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// CatalogProbe is one series of a tenant the catalog's timings read, by its
// labels, with the SOP Instance UID of one instance it holds.
type CatalogProbe struct {
	Path label.Path
	UID  string
}

// TimeCatalogReads times each read of the catalog through the port, on a
// tenant made by GenerateTenant (its modalities MR and CT, its
// descriptions of research protocols, every reception through
// GenReceiver), rounds times each with a series of probes drawn at random:
// every list in its main combinations of filter and order, its first page
// and the page after it, of 100 rows, the lists of a receiver and of a
// modality no row holds (whose plan, if it tested rows of another index,
// would read all of it), and the gets by labels and the reads of a series'
// instances. It adds each read's
// spread (median, 99th percentile) to sum, and fails tb for a read that
// fails or whose 99th percentile is past bound.
func TimeCatalogReads(tb testing.TB, p tenant.CatalogReads, probes []CatalogProbe, rounds int, sum *Summary, bound time.Duration) {
	tb.Helper()
	if len(probes) == 0 {
		tb.Fatal("no series to probe")
	}
	ctx := context.Background()
	r := rand.New(rand.NewPCG(5, 7)) // #nosec G404 -- a seeded generator, so a run probes the same rows as the last.
	pick := func() CatalogProbe { return probes[r.IntN(len(probes))] }
	page := master.Page{Limit: 100}
	// A read times its own call, after what it needs first; a negative
	// time is a probe with nothing to time (a list of one page has no page
	// after it).
	type read struct {
		what string
		run  func() (time.Duration, error)
	}
	timed := func(call func() error) func() (time.Duration, error) {
		return func() (time.Duration, error) {
			began := time.Now()
			err := call()
			return time.Since(began), err
		}
	}
	// lists times a list's first page, and the page after it, read with
	// the cursor of a first page read untimed; bind draws the list's
	// arguments once a probe, so both pages are of one list.
	lists := func(what string, bind func() func(master.Page) (string, error)) []read {
		return []read{
			{what, timed(func() error { _, err := bind()(page); return err })},
			{what + ", the page after the first", func() (time.Duration, error) {
				list := bind()
				next, err := list(page)
				if err != nil || next == "" {
					return -1, err
				}
				began := time.Now()
				_, err = list(master.Page{Limit: page.Limit, Cursor: next})
				return time.Since(began), err
			}},
		}
	}
	patients := func(f func() tenant.PatientFilter) func() func(master.Page) (string, error) {
		return func() func(master.Page) (string, error) {
			filter := f()
			return func(pg master.Page) (string, error) {
				got, err := p.ListPatients(ctx, filter, pg)
				return got.Next, err
			}
		}
	}
	studies := func(f func() tenant.StudyFilter) func() func(master.Page) (string, error) {
		return func() func(master.Page) (string, error) {
			filter := f()
			return func(pg master.Page) (string, error) {
				got, err := p.ListStudies(ctx, filter, pg)
				return got.Next, err
			}
		}
	}
	seriesList := func(f func() tenant.SeriesFilter) func() func(master.Page) (string, error) {
		return func() func(master.Page) (string, error) {
			filter := f()
			return func(pg master.Page) (string, error) { got, err := p.ListSeries(ctx, filter, pg); return got.Next, err }
		}
	}
	var reads []read
	reads = append(reads, lists("patients newest first", patients(func() tenant.PatientFilter { return tenant.PatientFilter{} }))...)
	reads = append(reads, lists("patients by a label prefix", patients(func() tenant.PatientFilter {
		return tenant.PatientFilter{Order: tenant.OrderLabel, LabelPrefix: pick().Path.Patient[:5]}
	}))...)
	reads = append(reads, lists("studies newest first", studies(func() tenant.StudyFilter { return tenant.StudyFilter{} }))...)
	reads = append(reads, lists("a patient's studies", studies(func() tenant.StudyFilter {
		return tenant.StudyFilter{PatientLabel: pick().Path.Patient}
	}))...)
	reads = append(reads, lists("a modality's studies", studies(func() tenant.StudyFilter {
		return tenant.StudyFilter{Modality: []string{"MR", "CT"}[r.IntN(2)]}
	}))...)
	reads = append(reads, lists("a receiver's studies", studies(func() tenant.StudyFilter { return tenant.StudyFilter{Receiver: GenReceiver} }))...)
	reads = append(reads, lists("the studies of a receiver no row holds", studies(func() tenant.StudyFilter {
		return tenant.StudyFilter{Receiver: AbsentReceiver}
	}))...)
	reads = append(reads, lists("the studies of a modality no series holds", studies(func() tenant.StudyFilter {
		return tenant.StudyFilter{Modality: AbsentModality}
	}))...)
	reads = append(reads, lists("studies by label", studies(func() tenant.StudyFilter { return tenant.StudyFilter{Order: tenant.OrderLabel} }))...)
	reads = append(reads, lists("studies by study date", studies(func() tenant.StudyFilter {
		return tenant.StudyFilter{Order: tenant.OrderStudyDate, StudyDateEnd: "2015" + []string{"0101", "0601", "1231"}[r.IntN(3)]}
	}))...)
	reads = append(reads, lists("series newest first", seriesList(func() tenant.SeriesFilter { return tenant.SeriesFilter{} }))...)
	reads = append(reads, lists("a study's series", seriesList(func() tenant.SeriesFilter {
		pr := pick()
		return tenant.SeriesFilter{PatientLabel: pr.Path.Patient, StudyLabel: pr.Path.Study}
	}))...)
	reads = append(reads, lists("a modality's series", seriesList(func() tenant.SeriesFilter {
		return tenant.SeriesFilter{Modality: []string{"MR", "CT"}[r.IntN(2)]}
	}))...)
	reads = append(reads, lists("the series of a modality no series holds", seriesList(func() tenant.SeriesFilter {
		return tenant.SeriesFilter{Modality: AbsentModality}
	}))...)
	reads = append(reads, lists("a receiver's series", seriesList(func() tenant.SeriesFilter { return tenant.SeriesFilter{Receiver: GenReceiver} }))...)
	reads = append(reads, lists("the series of a receiver no row holds", seriesList(func() tenant.SeriesFilter {
		return tenant.SeriesFilter{Receiver: AbsentReceiver}
	}))...)
	reads = append(reads, lists("a patient's series by label", seriesList(func() tenant.SeriesFilter {
		return tenant.SeriesFilter{Order: tenant.OrderLabel, PatientLabel: pick().Path.Patient}
	}))...)
	reads = append(reads, lists("series by label", seriesList(func() tenant.SeriesFilter { return tenant.SeriesFilter{Order: tenant.OrderLabel} }))...)
	reads = append(reads, lists("series by a description prefix", seriesList(func() tenant.SeriesFilter {
		return tenant.SeriesFilter{Order: tenant.OrderSeriesDescription, DescriptionPrefix: []string{"T", "dwi", "Scout", "f"}[r.IntN(4)]}
	}))...)
	reads = append(reads,
		read{"a study by its labels", timed(func() error {
			pr := pick()
			_, err := p.CatalogStudy(ctx, pr.Path.Patient, pr.Path.Study)
			return err
		})},
		read{"a series by its labels", timed(func() error { _, err := p.CatalogSeries(ctx, pick().Path); return err })},
		read{"a series' instances, first page", timed(func() error { _, _, err := p.ListHeldInstances(ctx, pick().Path, page); return err })},
		read{"an instance by its series' labels and UID", timed(func() error {
			pr := pick()
			_, err := p.HeldInstance(ctx, pr.Path, pr.UID)
			return err
		})},
	)
	for _, rd := range reads {
		d := make([]time.Duration, 0, rounds)
		for range rounds {
			took, err := rd.run()
			if err != nil {
				tb.Fatalf("%s: %v", rd.what, err)
			}
			if took >= 0 {
				d = append(d, took)
			}
		}
		if len(d) == 0 {
			sum.Add("port: "+rd.what, "none at this size")
			continue
		}
		sp := SpreadOf(d)
		sum.Add("port: "+rd.what, sp.String())
		if sp.P99 > bound {
			tb.Errorf("%s through the port: the 99th percentile %v is past %v", rd.what, sp.P99, bound)
		}
	}
}
