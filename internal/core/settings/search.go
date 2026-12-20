// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"errors"
	"strconv"
)

// SearchFacetRows is the most rows a search may count to give a facet or a
// count of the rows it matches: a facet or count of a search that matches
// more is refused, with the number it counted to, since its cost grows with
// the rows matched (a search table read for each, 14 ms at 200,000 series
// on Postgres and 45 ms on SQLite). Ordinary: the installation's value is
// every tenant's default, and a tenant's admin may set a bound of its own,
// since the cost is the tenant's own database's.
const SearchFacetRows = "search.facet-rows"

// The bounds of search.facet-rows: a thousand rows, which is a facet of a
// small tenant, to a hundred million, past any tenant the archive is built
// for.
const (
	MinSearchFacetRows = 1_000
	MaxSearchFacetRows = 100_000_000
)

// ParseSearchFacetRows reads search.facet-rows: a whole number of rows from
// 1000 to 100000000.
func ParseSearchFacetRows(v string) (int64, error) {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < MinSearchFacetRows || n > MaxSearchFacetRows {
		return 0, errors.New("is a whole number of rows from 1000 to 100000000")
	}
	return n, nil
}

// SearchSortRows is the most rows a search with an order may match when the
// database must sort them: an order of one field read from its index (no
// condition, or one comparing only that field) has no bound, and any other
// is sorted from the matches, which its first page counts up to this bound
// and refuses past it. Each page sorts the matches after its cursor again
// and keeps the top of them, so a walk of M matches by pages of n reads
// about M*M/2n rows: the bound keeps that in reach. Ordinary: the
// installation's value is every tenant's default, and a tenant's admin may
// set a bound of its own, since the cost is the tenant's own database's.
const SearchSortRows = "search.sort-rows"

// The bounds of search.sort-rows: a thousand rows, which a small tenant's
// search matches, to ten million, past which one page's sort alone takes
// seconds on the databases measured.
const (
	MinSearchSortRows = 1_000
	MaxSearchSortRows = 10_000_000
)

// ParseSearchSortRows reads search.sort-rows: a whole number of rows from
// 1000 to 10000000.
func ParseSearchSortRows(v string) (int64, error) {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < MinSearchSortRows || n > MaxSearchSortRows {
		return 0, errors.New("is a whole number of rows from 1000 to 10000000")
	}
	return n, nil
}

// searchDefinitions are the settings of search.
func searchDefinitions() []Definition {
	return []Definition{{
		// A million rows: a facet of that many series reads for under a
		// second on the databases measured, and a tenant whose series
		// match more than that is asked to narrow its search.
		Name:           SearchFacetRows,
		Default:        "1000000",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseSearchFacetRows(v); return err },
	}, {
		// A hundred thousand rows: a full walk of that many matches by
		// pages of 1,000 reads about five million rows, and a tenant
		// whose search matches more is asked to narrow it or to sort by
		// the field its condition names, which an index serves.
		Name:           SearchSortRows,
		Default:        "100000",
		TenantOverride: true,
		Validate:       func(v string) error { _, err := ParseSearchSortRows(v); return err },
	}}
}
