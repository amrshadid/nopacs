// SPDX-License-Identifier: Apache-2.0

package pack

import (
	"errors"
	"fmt"
	"time"
)

// Wrap turns the payload of one part into the members of its archive, adding
// what the layout adds (tag files, a manifest). index and count are the part's
// place, 1 based. SplitParts calls it with count at an upper bound, so a
// wrapper that writes them as text only ever sees numbers with at least as
// many digits as the real ones.
type Wrap func(part []Member, index, count int) ([]Member, error)

// SplitParts cuts payload, in its order, into parts at member boundaries so
// that the archive of each part, as wrap makes it, is at most maxBytes: a
// part takes every member that still fits. A member that alone does not fit
// is a part of its own. The archive's size is the container's own, headers,
// padding, end blocks and tag files included.
//
// The count the layout will carry is not known while the cut is made; the
// size is measured with the number of members as the count, which has at
// least as many digits as the real count, so no part built with the real
// numbers is larger than what was measured. wrap may be nil for a layout that
// adds nothing.
func SplitParts(format Format, payload []Member, modTime time.Time, maxBytes int64, wrap Wrap) ([][]Member, error) {
	return SplitPartsMax(format, payload, modTime, maxBytes, 0, wrap)
}

// SplitPartsMax is SplitParts with a bound on the members of a part as well
// (zero: none), so reading one part never lays out an unbounded set.
func SplitPartsMax(format Format, payload []Member, modTime time.Time, maxBytes int64, maxMembers int, wrap Wrap) ([][]Member, error) {
	if maxBytes <= 0 {
		return nil, errors.New("pack: part bound must be positive")
	}
	if wrap == nil {
		wrap = func(part []Member, _, _ int) ([]Member, error) { return part, nil }
	}
	upper := len(payload)
	sizeOf := func(part []Member, index int) (int64, error) {
		ms, err := wrap(part, index, upper)
		if err != nil {
			return 0, err
		}
		c, err := NewContainer(format, ms, modTime)
		if err != nil {
			return 0, err
		}
		return c.Size(), nil
	}

	var parts [][]Member
	for remaining := payload; len(remaining) > 0; {
		rest := remaining
		if maxMembers > 0 && len(rest) > maxMembers {
			rest = rest[:maxMembers]
		}
		index := len(parts) + 1
		// The largest k with rest[:k] within the bound, found by doubling
		// then bisection: the size grows with every member added.
		fits := func(k int) (bool, error) {
			s, err := sizeOf(rest[:k], index)
			return s <= maxBytes, err
		}
		lo, hi := 1, 1 // lo always counts as fitting: a lone member is a part
		for hi < len(rest) {
			ok, err := fits(min(hi*2, len(rest)))
			if err != nil {
				return nil, fmt.Errorf("pack: sizing part %d: %w", index, err)
			}
			if !ok {
				break
			}
			hi = min(hi*2, len(rest))
			lo = hi
		}
		if hi < len(rest) {
			top := min(hi*2, len(rest)) // does not fit; lo fits (or is the lone member)
			for top-lo > 1 {
				mid := (lo + top) / 2
				ok, err := fits(mid)
				if err != nil {
					return nil, fmt.Errorf("pack: sizing part %d: %w", index, err)
				}
				if ok {
					lo = mid
				} else {
					top = mid
				}
			}
		}
		parts = append(parts, rest[:lo:lo])
		remaining = remaining[lo:]
	}
	return parts, nil
}
