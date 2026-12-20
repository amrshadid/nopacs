// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// placesOf returns, by index, the place in the incoming area that each
// file's row names: its own, or for a file whose row the store skipped,
// since its reception had a received file of the same UID and checksum, the
// first copy's. It is asked only when a write added fewer rows than it was
// given. A failure to ask answers "" for each, which settles none: the
// copies then get their recorded name, and the next start judges them.
func (b *batcher) placesOf(ctx context.Context, files []tenant.ReceivedFile) []string {
	places, err := b.p.store.ReceivedPlaces(ctx, files)
	if err != nil || len(places) != len(files) {
		b.p.log.Warn("the first copies of files received twice could not be looked up; each copy is kept until a restart", "reason", safe(err))
		return make([]string, len(files))
	}
	return places
}

// settleSecond settles a second copy of a file whose row names the copy at
// first: let go when nothing is to be written from it, since the catalog
// holds the file (early) or the first copy is there. When the first copy is
// gone, the second is the only one there is: a database put back to an
// earlier time names a place whose file was removed since, and the sender
// sent the file again. It then stands in for the first, so the row's
// reception archives it.
func (b *batcher) settleSecond(l landed, first string, early bool) {
	if !early {
		there, err := b.p.area.Exists(first)
		if err == nil && !there {
			err = b.p.area.StandIn(l.file.Path, first)
			if err == nil {
				b.p.log.Warn("the file of a received file's row was gone; a second copy stands in for it", "receiver", l.receiver, "file", pathID(first))
				return
			}
		}
		if err != nil {
			b.p.log.Warn("the first copy of a file received twice could not be looked at; the second is kept until a restart", "reason", safe(err))
			b.commitName(l)
			return
		}
	}
	if err := b.p.area.Remove(l.file.Path); err != nil {
		b.p.log.Warn("the bytes of a file received twice could not be removed; a restart removes them", "reason", safe(err))
	}
}
