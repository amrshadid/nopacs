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
	bySource := map[int][]Edit{}
	for _, edit := range plan.Edits {
		if edit.Source < 0 || edit.Source >= len(series) || series[edit.Source] == nil {
			return nil, fmt.Errorf("deface: the plan edits data set %d; the series has %d", edit.Source, len(series))
		}
		bySource[edit.Source] = append(bySource[edit.Source], edit)
	}
	for source, edits := range bySource {
		filled, err := fill(series[source], edits)
		if err != nil {
			return nil, fmt.Errorf("deface: data set %d: %w", source, err)
		}
		out[source] = filled
	}
	return out, nil
}

// fill is a copy of ds with every edit of it made. One edit is made in one
// pass of the redaction. With several (frames that store the background as
// different values) the image is decoded once, filled natively for each, and
// coded again once in its lossless syntax, so the work of the codec does not
// grow with the number of fills.
func fill(ds *dataset.Dataset, edits []Edit) (*dataset.Dataset, error) {
	stored := ds.TransferSyntaxUID()
	copied := ds.Clone()
	if len(edits) == 1 {
		kept, err := copied.RecompressRedactingRegionsWith(dataset.RedactOptions{Fill: &edits[0].Fill, Masks: edits[0].Masks})
		if err == nil && !kept {
			err = markLossy(copied, stored)
		}
		return copied, err
	}
	for _, edit := range edits {
		// The first decodes a compressed image; the rest find it native.
		if err := copied.DecompressRedactingRegionsWith(dataset.RedactOptions{Fill: &edit.Fill, Masks: edit.Masks}); err != nil {
			return nil, err
		}
	}
	native := copied.TransferSyntaxUID()
	if native == stored {
		return copied, nil
	}
	if encoder, ok := dataset.PixelEncoderFor(stored); ok && !encoder.Loses(dataset.EncoderParams{}) {
		return copied.Transcode(stored, dataset.TranscodeOptions{})
	}
	return copied, markLossy(copied, stored)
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
