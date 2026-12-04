// SPDX-License-Identifier: Apache-2.0

package master

import (
	"slices"
	"strconv"
)

// ValidateGrantsByKeys returns keyIDs sorted by their bytes with each id
// once, or an Invalid error, for GrantsByKeys: at most MaxPageLimit ids,
// the largest page of keys a list answers, each a valid id (ValidateID);
// and perKey from 1 to MaxPageLimit. A driver calls it before it reads
// anything, so the one statement it makes is bounded.
func ValidateGrantsByKeys(keyIDs []string, perKey int) ([]string, error) {
	if len(keyIDs) > MaxPageLimit {
		return nil, invalid("at most " + strconv.Itoa(MaxPageLimit) + " keys' grants are read at once")
	}
	if perKey < 1 || perKey > MaxPageLimit {
		return nil, invalid("the grants read for each key are 1 to " + strconv.Itoa(MaxPageLimit))
	}
	for _, id := range keyIDs {
		if err := ValidateID("key id", id); err != nil {
			return nil, err
		}
	}
	sorted := slices.Clone(keyIDs)
	slices.Sort(sorted)
	return slices.Compact(sorted), nil
}

// CutGrantsByKeys groups rows, the grants a driver read for GrantsByKeys
// (for each key in GrantsByKey's order, at most perKey+1 of them), by key
// id: the first perKey of each key, and the keys that had one more, which
// are cut.
func CutGrantsByKeys(rows []Grant, perKey int) (grants map[string][]Grant, cut map[string]bool) {
	grants, cut = map[string][]Grant{}, map[string]bool{}
	for _, g := range rows {
		if len(grants[g.KeyID]) == perKey {
			cut[g.KeyID] = true
			continue
		}
		grants[g.KeyID] = append(grants[g.KeyID], g)
	}
	return grants, cut
}
