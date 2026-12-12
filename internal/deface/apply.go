// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"errors"
	"fmt"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
	"github.com/amrshadid/go-dicom/uid"
)

// Apply carries out a plan Decide made for series: each data set the plan
// edits is copied and its masked pixels filled, through go-dicom's
// redaction a frame at a time (dataset.RecompressRedactingRegionsWith): an
// image in a lossless syntax is decoded, filled and coded again in that
// syntax a frame at a time, so a defaced file does not grow; one in a lossy
// syntax is left native, since coding it again would lose more (PS3.3
// C.7.6.1.1.5), with its transfer syntax changed to match, which the writer
// takes; a native one is filled in place of the copy. The result has the
// series' length and order;
// a data set with no edit is the one given, unchanged and not copied. The
// series given is never changed.
//
// A plan that is not Defaced, or that names a data set the series does not
// have, is an error, as is a fill go-dicom refuses.
func Apply(series []*dataset.Dataset, plan *Plan) ([]*dataset.Dataset, error) {
	if plan == nil || plan.Outcome != Defaced {
		return nil, errors.New("deface: the plan does not deface the series")
	}
	out := append([]*dataset.Dataset(nil), series...)
	for _, edit := range plan.Edits {
		if edit.Source < 0 || edit.Source >= len(series) || series[edit.Source] == nil {
			return nil, fmt.Errorf("deface: the plan edits data set %d; the series has %d", edit.Source, len(series))
		}
		copied := series[edit.Source].Clone()
		fill := edit.Fill
		stored := copied.TransferSyntaxUID()
		kept, err := copied.RecompressRedactingRegionsWith(dataset.RedactOptions{Fill: &fill, Masks: edit.Masks})
		if err != nil {
			return nil, fmt.Errorf("deface: data set %d: %w", edit.Source, err)
		}
		if !kept {
			if err := markLossy(copied, stored); err != nil {
				return nil, fmt.Errorf("deface: data set %d: %w", edit.Source, err)
			}
		}
		out[edit.Source] = copied
	}
	return out, nil
}

// The attributes that record a loss of image quality (PS3.3 C.7.6.1.1.5).
var (
	tagLossyCompression = tag.New(0x0028, 0x2110)
	tagLossyMethod      = tag.New(0x0028, 0x2114)
)

// markLossy records, in a data set written decoded from the lossy syntax
// stored, that its pixels went through a lossy compression: Lossy Image
// Compression 01 and, when absent, its method by the syntax (PS3.3
// C.7.6.1.1.5). A syntax that is not lossy marks nothing.
func markLossy(ds *dataset.Dataset, stored string) error {
	facts, ok := uid.GetTransferSyntaxFacts(stored)
	if !ok || facts.LossyMethod == "" {
		return nil
	}
	ds.Remove(tagLossyCompression)
	if err := ds.Add(dataelem.NewDataElement(tagLossyCompression, dataelem.CS, "01")); err != nil {
		return err
	}
	if _, has := ds.Get(tagLossyMethod); has {
		return nil
	}
	method := facts.LossyMethod
	if len(method)%2 == 1 {
		method += " "
	}
	return ds.Add(dataelem.NewDataElement(tagLossyMethod, dataelem.CS, method))
}
