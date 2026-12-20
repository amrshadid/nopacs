// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ListSavedSearches is the saved searches' list name, the first field of
// its cursors.
const ListSavedSearches = "tenant-saved-searches"

// savedSearchColumns are the columns scanSavedSearch reads, in its order.
const savedSearchColumns = `name, level, query, ordering, description, owner_key, owner_holder, query_masked, shared, created, updated`

// scanSavedSearch reads one row of savedSearchColumns.
func scanSavedSearch(r Row) (tenant.SavedSearch, error) {
	var s tenant.SavedSearch
	var created, updated DBTime
	err := r.Scan(&s.Name, &s.Level, &s.Query, &s.Order, &s.Description, &s.OwnerKey, &s.OwnerHolder, &s.QueryMasked, &s.Shared,
		&created, &updated)
	s.Created, s.Updated = created.T, updated.T
	return s, err
}

// savedSearchInTx reads the saved search of the name inside a transaction,
// the row with the lock given, or NotFound.
func savedSearchInTx(ctx context.Context, tx SendingTx, name, lock string) (tenant.SavedSearch, error) {
	var out tenant.SavedSearch
	found := false
	err := tx.Query(ctx, `SELECT `+savedSearchColumns+` FROM saved_searches WHERE name = ?`+lock, []any{name}, func(r Row) error {
		var err error
		found = true
		out, err = scanSavedSearch(r)
		return err
	})
	if err == nil && !found {
		err = tenant.SavedSearchNotFound()
	}
	return out, err
}

// CreateSavedSearch implements tenant.SavedSearches: a point read of the
// name, the two counts and an insert, in one transaction under the tenant's
// configuration lock, so two saves at once can neither take one name nor
// pass a bound together.
func (k Sending) CreateSavedSearch(ctx context.Context, s tenant.SavedSearch, line []string, audit master.AuditEntry,
	guard tenant.Guard,
) error {
	if err := tenant.ValidateSavedSearch(s); err != nil {
		return err
	}
	// The owner counts with the keys it was rotated from, so a rotation
	// does not start a fresh allowance.
	owners := []string{s.OwnerKey}
	for _, o := range line {
		if !slices.Contains(owners, o) {
			owners = append(owners, o)
		}
	}
	if err := tenant.ValidateSavedSearchFilter(tenant.SavedSearchFilter{Owners: owners}); err != nil {
		return err
	}
	if err := audit.Validate(); err != nil {
		return err
	}
	return k.Host.Write(ctx, "the saved search cannot be stored", func(tx SendingTx) error {
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		taken, err := exists(ctx, tx, `SELECT 1 FROM saved_searches WHERE name = ?`, s.Name)
		if err != nil {
			return err
		}
		if taken {
			return tenant.SavedSearchTaken()
		}
		var held, owned int64
		if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM saved_searches`, nil, &held); err != nil {
			return err
		}
		if held >= tenant.MaxSavedSearchesPerTenant {
			return fault.New(fault.Precondition, "the tenant holds "+strconv.Itoa(tenant.MaxSavedSearchesPerTenant)+
				" saved searches, the most it keeps; remove some first")
		}
		in := strings.TrimSuffix(strings.Repeat("?, ", len(owners)), ", ")
		args := make([]any, len(owners))
		for i, o := range owners {
			args[i] = o
		}
		if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM saved_searches WHERE owner_key IN (`+in+`)`, args, &owned); err != nil {
			return err
		}
		if owned >= tenant.MaxSavedSearchesPerKey {
			return fault.New(fault.Precondition, "this key has made "+strconv.Itoa(tenant.MaxSavedSearchesPerKey)+
				" saved searches, the most one key keeps; remove some first")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO saved_searches (`+savedSearchColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			s.Name, s.Level, s.Query, s.Order, s.Description, s.OwnerKey, s.OwnerHolder, k.D.Bool(s.QueryMasked), k.D.Bool(s.Shared),
			k.D.Time(s.Created), k.D.Time(s.Updated)); err != nil {
			return err
		}
		return tx.Audited(ctx, audit, guard)
	})
}

// ReplaceSavedSearch implements tenant.SavedSearches: the row is read
// locked, checked, and updated in one transaction, so the check decides on
// the row the update replaces.
func (k Sending) ReplaceSavedSearch(ctx context.Context, c tenant.SavedSearchChange, check tenant.SavedSearchCheck, audit master.AuditEntry,
	guard tenant.Guard,
) (tenant.SavedSearch, error) {
	if err := c.Validate(); err != nil {
		return tenant.SavedSearch{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.SavedSearch{}, err
	}
	var out tenant.SavedSearch
	err := k.Host.Write(ctx, "the saved search cannot be replaced", func(tx SendingTx) error {
		stored, err := savedSearchInTx(ctx, tx, c.Name, k.D.Lock)
		if err != nil {
			return err
		}
		if err := checkSaved(check, stored); err != nil {
			return err
		}
		if err := tenant.CheckUpdated("saved search", c.Want, stored.Updated); err != nil {
			return err
		}
		out = stored
		out.Level, out.Query, out.Order, out.Description = c.Level, c.Query, c.Order, c.Description
		out.Shared, out.QueryMasked = c.Shared, c.QueryMasked
		out.Updated = tenant.NextUpdated(stored.Updated, c.Now)
		if _, err := tx.Exec(ctx, `UPDATE saved_searches SET level = ?, query = ?, ordering = ?, description = ?, query_masked = ?,
			shared = ?, updated = ? WHERE name = ?`, out.Level, out.Query, out.Order, out.Description, k.D.Bool(out.QueryMasked),
			k.D.Bool(out.Shared), k.D.Time(out.Updated), c.Name); err != nil {
			return err
		}
		return tx.Audited(ctx, audit, guard)
	})
	if err != nil {
		return tenant.SavedSearch{}, err
	}
	return out, nil
}

// DeleteSavedSearch implements tenant.SavedSearches.
func (k Sending) DeleteSavedSearch(ctx context.Context, name string, want time.Time, check tenant.SavedSearchCheck, audit master.AuditEntry,
	guard tenant.Guard,
) error {
	if err := tenant.ValidateSavedSearchName(name); err != nil {
		return err
	}
	if err := audit.Validate(); err != nil {
		return err
	}
	return k.Host.Write(ctx, "the saved search cannot be removed", func(tx SendingTx) error {
		stored, err := savedSearchInTx(ctx, tx, name, k.D.LockDelete)
		if err != nil {
			return err
		}
		if err := checkSaved(check, stored); err != nil {
			return err
		}
		if err := tenant.CheckUpdated("saved search", want, stored.Updated); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM saved_searches WHERE name = ?`, name); err != nil {
			return err
		}
		return tx.Audited(ctx, audit, guard)
	})
}

// checkSaved runs a change's check of the stored row; a nil check is a
// change the server makes for itself.
func checkSaved(check tenant.SavedSearchCheck, stored tenant.SavedSearch) error {
	if check == nil {
		return nil
	}
	return check(stored)
}

// SavedSearch implements tenant.SavedSearches.
func (k Sending) SavedSearch(ctx context.Context, name string) (tenant.SavedSearch, error) {
	if err := tenant.ValidateSavedSearchName(name); err != nil {
		return tenant.SavedSearch{}, err
	}
	var out tenant.SavedSearch
	err := k.Host.Read(ctx, "the saved search cannot be read", func(tx SendingTx) error {
		var err error
		out, err = savedSearchInTx(ctx, tx, name, "")
		return err
	})
	return out, err
}

// ListSavedSearches implements tenant.SavedSearches: a range of the
// table's primary key, kept to the filter's rows.
func (k Sending) ListSavedSearches(ctx context.Context, f tenant.SavedSearchFilter, page master.Page) ([]tenant.SavedSearch, string, error) {
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	if err := tenant.ValidateSavedSearchFilter(f); err != nil {
		return nil, "", err
	}
	// The cursor is bound to the filter, so a page of one key's list does
	// not continue another's.
	binding := k.Host.Binding("all="+strconv.FormatBool(f.All), strings.Join(f.Owners, ","))
	after := ""
	if page.Cursor != "" {
		fields, err := DecodeCursor(page.Cursor, ListSavedSearches, binding, 1)
		if err != nil {
			return nil, "", err
		}
		after = fields[0]
	}
	where, args := `name > ?`, []any{after}
	if !f.All {
		where += ` AND (shared = ?`
		args = append(args, k.D.Bool(true))
		for _, o := range f.Owners {
			where += ` OR owner_key = ?`
			args = append(args, o)
		}
		where += `)`
	}
	args = append(args, page.Limit+1)
	var out []tenant.SavedSearch
	err := k.Host.Read(ctx, "the saved searches cannot be listed", func(tx SendingTx) error {
		out = nil
		return tx.Query(ctx, `SELECT `+savedSearchColumns+` FROM saved_searches WHERE `+where+` ORDER BY name LIMIT ?`, args, func(r Row) error {
			s, err := scanSavedSearch(r)
			out = append(out, s)
			return err
		})
	})
	if err != nil {
		return nil, "", err
	}
	out, last, more := Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, EncodeCursor(ListSavedSearches, binding, last.Name), nil
}
