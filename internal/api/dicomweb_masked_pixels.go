// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// pixelGate returns the request's judge of a masked key's pixels, made
// once; nil for a key that is not masked.
func (x *webRequest) pixelGate() *pixelGate {
	if x.pixels == nil {
		x.pixels = x.c.pixelGateFor(x.d, x.st)
	}
	return x.pixels
}

// storedRefusal returns why the stored bytes of the instance held, of the
// series whose metadata file is sl, are not handed to a masked key
// (pixelGate.stored); nil when they may be, and always for a key that is
// not masked. The judgment reads the instance's header, so it is made
// within the key's place among the reads (holdRead), as the answer is: a
// retrieve of a study judges every instance before its first byte, and
// those reads are bounded per key like any other. The error is the
// request's end, a place among the reads refused, or a setting that cannot
// be read.
func (x *webRequest) storedRefusal(ctx context.Context, sl *seriesLines, held tenant.SeriesInstance) (*dicomweb.Error, error) {
	g := x.pixelGate()
	if g == nil {
		return nil, nil
	}
	if err := x.holdRead(); err != nil {
		return nil, err
	}
	return g.stored(ctx, sl.src.file(held).Store(), held)
}
