// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"context"
	"errors"

	"github.com/amrshadid/go-dicom/matching"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/receive/storedheader"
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
	limit, err := f.s.cfg.Settings(f.p).HeaderLimit(ctx)
	if err != nil {
		f.s.log.Warn("qr: receiver.header-limit cannot be read", "kind", fault.KindOf(err).String())
		return &Refusal{Status: StatusUnableToProcess, Comment: "the settings cannot be read now"}
	}
	// One file's header is read within the limit; the headers of one series
	// in all within the larger of it and the library's bound.
	budget := max(limit, int64(header.MaxHeader))
	return eachInstance(ctx, f.p, sc.series, func(in tenant.SeriesInstance) error {
		if f.hide && in.Profile.IsZero() {
			return nil
		}
		if err := f.examine(ctx); err != nil {
			return err
		}
		line := lines[in.SOPInstanceUID]
		if line.omitted {
			var err error
			if line, err = f.s.completeLine(ctx, f.stores, sc.series, in, line, limit, &budget); err != nil {
				return err
			}
		}
		return f.emit(imageCandidate(ofSeries, in, line))
	})
}

// completeLine returns the line of an instance whose metadata line omitted
// its data set for its length (sidecar.MaxDataset), as an enhanced
// multi-frame image's or a key object's does, with the SOP Class UID and
// Instance Number its file's header holds (PS3.4 C.4.1.2: an image's answer
// holds both). The headers one series' images are read from in all are
// bounded by *budget, which each read lowers by what it read, and each one
// by limit (receiver.header-limit); past them, and
// for a file that gives no header (missing, damaged, not online, a header
// past the bound), the line is returned as it is, its values empty, which an
// answer has always said of such an instance. A storage that does not answer
// is an archive that cannot answer now.
func (s *Service) completeLine(ctx context.Context, stores *checkedread.Stores, sc tenant.CatalogSeries, in tenant.SeriesInstance, l instanceLine, limit int64, budget *int64) (instanceLine, error) {
	if *budget <= 0 {
		return l, nil
	}
	release, err := s.cfg.Reads.Take(s.owner())
	if err != nil {
		return l, &Refusal{Status: StatusOutOfResources, Comment: "too many reads open; try again later"}
	}
	defer release()
	path := label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}
	src := stores.Source(checkedread.InstanceObject(in, sc.SeriesUID, path))
	js, err := storedheader.Dataset(ctx, src.Store(), in.Key, in.Size, min(limit, *budget))
	switch {
	case err == nil:
		*budget -= int64(len(js))
		return l.withDataset(js), nil
	case ctx.Err() != nil:
		return l, ctx.Err()
	case storedheader.Unreadable(err):
		var tooLarge *header.TooLargeError
		if errors.As(err, &tooLarge) {
			// What this read was allowed was spent on a header that did not
			// fit; the series' other headers may still be read.
			*budget -= min(limit, *budget)
		}
		return l, nil
	}
	s.log.Warn("qr: an instance's header cannot be read for an answer", "kind", fault.KindOf(err).String())
	return l, &Refusal{Status: StatusUnableToProcess, Comment: "an instance's header cannot be read now"}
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
