// SPDX-License-Identifier: Apache-2.0

package packaging

import (
	"github.com/amrshadid/nopacs/internal/pack"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// MaxCuts is the most times a package is cut into parts while the room kept
// for the files the archive writes itself grows to what they hold: each
// round at least doubles it, so a few suffice.
const MaxCuts = 4

// The first guesses of what the files an archive writes itself hold. A
// table's row is the labels, the ids, three UIDs, a few numbers, the time
// and the member's path (at most pack.MaxPathLen), with JSON Lines' names
// beside each value; a DICOMDIR's record of an instance, with those of its
// series, study and patient when it is their first, is a few hundred bytes.
// Each file's header (the CSV's line of names, the DICOMDIR's preamble and
// file-set records) is under a few KiB. A guess too small costs one more cut
// (RoomNeeded), never a part past its bound.
const (
	guessRowBytes    = 1024
	guessRecordBytes = 1536
	guessHeaderBytes = 4096
)

// RoomFor returns the first room a package of shape keeps in each part for
// the files the archive writes itself: the list of what was left out, whose
// text is known now, and the guesses of the table and the DICOMDIR. A
// package of one part, or one prepared in another transfer syntax, is not
// cut by bytes and keeps none.
func RoomFor(s Shape, left []tenant.PackageLeftOut) PartReserve {
	var r PartReserve
	if s.PartBytes <= 0 {
		return r
	}
	if len(left) > 0 {
		r.Files++
		r.Fixed += int64(len(LeftOutText(left)))
	}
	if s.Metadata != tenant.PackageMetaNone {
		r.Files++
		r.Fixed += guessHeaderBytes
		r.PerMember += guessRowBytes
	}
	if s.Layout == tenant.PackageMedia {
		r.Files++
		r.Fixed += guessHeaderBytes
		r.PerMember += guessRecordBytes
	}
	return r
}

// RoomNeeded says whether a part of more than one member carries its files
// past the bound, laid out as it will be served, and if so returns more
// room: at least twice what was kept, and per member at least what the
// largest part's files hold per member.
func RoomNeeded(s Shape, parts [][]pack.Member, files []tenant.PackageFile, r PartReserve) (PartReserve, bool, error) {
	if s.PartBytes <= 0 {
		return r, false, nil
	}
	over := false
	most := r.PerMember
	for i, part := range parts {
		if len(part) < 2 {
			continue
		}
		extras := ExtraMembers(files, i)
		c, err := s.Container(part, i+1, len(parts), extras)
		if err != nil {
			return r, false, err
		}
		if c.Size() <= s.PartBytes {
			continue
		}
		over = true
		var held int64
		for _, f := range extras {
			held += f.Size + pack.PaddingBytes(s.packFormat())
		}
		most = max(most, held/int64(len(part))+1)
	}
	if !over {
		return r, false, nil
	}
	return PartReserve{Files: r.Files, Fixed: 2*r.Fixed + 1, PerMember: max(2*r.PerMember, most)}, true, nil
}
