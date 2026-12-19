// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"context"

	"github.com/amrshadid/go-dicom/matching"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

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
	for _, sc := range seriesList {
		if err := f.imagesOf(ctx, sc); err != nil {
			return err
		}
	}
	return nil
}

// imagesOfPage answers the images of each series of a page, for a relational
// query: the series its keys above the image level are matched on, one by
// one, so the query ends at its bounds without holding them all.
func (f *finder) imagesOfPage(ctx context.Context, res tenant.SearchResult) error {
	for i, sc := range res.Series {
		if err := f.examine(ctx); err != nil {
			return err
		}
		at := seriesAt{series: sc}
		if i < len(res.Values) {
			at.values = res.Values[i]
		}
		if err := f.imagesOf(ctx, at); err != nil {
			return err
		}
	}
	return nil
}

// imagesOf hands over the images of one series as candidates.
func (f *finder) imagesOf(ctx context.Context, sc seriesAt) error {
	if f.stores == nil {
		f.stores = f.s.cfg.Stores(f.p)
	}
	lines, err := f.s.readLines(ctx, f.stores, sc.series)
	if err != nil {
		return err
	}
	ofSeries := seriesCandidate(sc.series, sc.values)
	if len(f.names) > 0 {
		if err := f.setNames(ctx, ofSeries, sc.series); err != nil {
			return err
		}
	}
	return eachInstance(ctx, f.p, sc.series, func(in tenant.SeriesInstance) error {
		if f.hide && in.Profile.IsZero() {
			return nil
		}
		if err := f.examine(ctx); err != nil {
			return err
		}
		return f.emit(imageCandidate(ofSeries, in, lines[in.SOPInstanceUID]))
	})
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
