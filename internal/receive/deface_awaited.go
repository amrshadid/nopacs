// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// classesWithoutImage are the storage SOP classes (PS3.4 B.5) of what a series
// may hold beside its images, or for them, and no contour is drawn on. A class
// not listed is taken for an image's, so that contours drawn on a kind not
// known here are not held waiting for images that came.
var classesWithoutImage = []string{
	"1.2.840.10008.5.1.4.1.1.4.2",   // MR Spectroscopy
	"1.2.840.10008.5.1.4.1.1.11.1",  // Grayscale Softcopy Presentation State
	"1.2.840.10008.5.1.4.1.1.11.2",  // Color Softcopy Presentation State
	"1.2.840.10008.5.1.4.1.1.66",    // Raw Data
	"1.2.840.10008.5.1.4.1.1.66.1",  // Spatial Registration
	"1.2.840.10008.5.1.4.1.1.66.2",  // Spatial Fiducials
	"1.2.840.10008.5.1.4.1.1.66.3",  // Deformable Spatial Registration
	"1.2.840.10008.5.1.4.1.1.66.5",  // Surface Segmentation
	"1.2.840.10008.5.1.4.1.1.67",    // Real World Value Mapping
	"1.2.840.10008.5.1.4.1.1.88.11", // Basic Text SR
	"1.2.840.10008.5.1.4.1.1.88.22", // Enhanced SR
	"1.2.840.10008.5.1.4.1.1.88.33", // Comprehensive SR
	"1.2.840.10008.5.1.4.1.1.88.34", // Comprehensive 3D SR
	"1.2.840.10008.5.1.4.1.1.88.59", // Key Object Selection Document
	"1.2.840.10008.5.1.4.1.1.88.67", // X-Ray Radiation Dose SR
	"1.2.840.10008.5.1.4.1.1.104.1", // Encapsulated PDF
	rtStructureSetClass,
	"1.2.840.10008.5.1.4.1.1.481.5", // RT Plan
}

// holdsImage reports whether a file to put is an image, as far as its class
// says.
func holdsImage(wr written) bool {
	return !slices.Contains(classesWithoutImage, wr.f.SOPClassUID)
}

// imagesAwaited reports whether the images of a series the catalog holds,
// which contours are drawn on, are still to come, so that what defacing makes
// of them is not known. recorded says the catalog keeps a record of its
// defacing, held names the series with images held for it (heldForDefacing).
// They are to come while the series is among those, and, of a series without a
// record, when everything the catalog holds of it is known to be no image: its
// images were held or never came, and only raw data, say, was archived.
//
// A series without a record that holds images was archived before defacing was
// required, with its face; its contours show no more, and do not wait.
func (p *Pipeline) imagesAwaited(ctx context.Context, seriesUID string, recorded bool, held map[string]bool) (bool, error) {
	if held[seriesUID] {
		return true, nil
	}
	if recorded {
		return false, nil
	}
	return p.holdsNoImage(ctx, seriesUID)
}

// heldForDefacing returns the series of which a CT or MR image is held in the
// study of r for its defacing, scout images aside. It reads every such file of
// the study, so it is asked once for all the series a structure set names.
func (p *Pipeline) heldForDefacing(ctx context.Context, r tenant.Reception) (map[string]bool, error) {
	series := map[string]bool{}
	filter := tenant.QuarantineFilter{State: tenant.QuarantineHeld, Reason: tenant.QuarantineDefaceFailed, StudyUID: r.StudyUID}
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		held, next, err := p.store.ListQuarantined(ctx, filter, page)
		if err != nil {
			return nil, err
		}
		for _, q := range held {
			if defaceImageClasses[q.SOPClassUID] && q.Cause() != tenant.DefaceCauseLocalizer {
				series[q.SeriesUID] = true
			}
		}
		if next == "" {
			return series, nil
		}
		page.Cursor = next
	}
}

// holdsNoImage reports whether every instance the catalog holds of the series
// is of a class without an image, by the rows the search keeps of them. An
// instance whose row is not there (one archived by a version that kept none,
// while they are being built) may be an image, and the answer is no.
func (p *Pipeline) holdsNoImage(ctx context.Context, seriesUID string) (bool, error) {
	of := fmt.Sprintf("SeriesInstanceUID == %q", seriesUID)
	search := func(level query.Level, text string, count int64) (tenant.SearchResult, error) {
		cond, err := query.Parse(text)
		if err != nil {
			return tenant.SearchResult{}, fault.Wrap(fault.Internal, err, "the search of a series' images cannot be made")
		}
		return p.store.Search(ctx, tenant.SearchQuery{Level: level, Condition: cond, Page: master.Page{Limit: 1}, Count: count > 0,
			CountRows: max(count, 1), SortRows: 1, Now: p.now()})
	}
	series, err := search(query.LevelSeries, of, 0)
	if err != nil || len(series.Series) == 0 {
		return false, err
	}
	total := series.Series[0].Instances
	rows, err := search(query.LevelInstance, fmt.Sprintf(`has series (%s) and SOPClassUID in ("%s")`, of, strings.Join(classesWithoutImage, `","`)), total+1)
	if fault.KindOf(err) == fault.Precondition {
		return false, nil
	}
	return err == nil && rows.Counted && rows.Total >= total, err
}
