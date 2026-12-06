// SPDX-License-Identifier: Apache-2.0

package settingvalue

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// SearchFacetRows returns search.facet-rows as it applies on the tenant: the
// most rows a search counts to answer a facet or a count.
func (t Tenant) SearchFacetRows(ctx context.Context) (int64, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.SearchFacetRows)
	return typed(settings.SearchFacetRows, v, err, settings.ParseSearchFacetRows)
}

// SearchSortRows returns search.sort-rows as it applies on the tenant: the
// most rows a search with an order the database must sort may match.
func (t Tenant) SearchSortRows(ctx context.Context) (int64, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.SearchSortRows)
	return typed(settings.SearchSortRows, v, err, settings.ParseSearchSortRows)
}
