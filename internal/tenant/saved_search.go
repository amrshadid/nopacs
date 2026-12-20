// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// The bounds of a tenant's saved searches.
const (
	// MaxSavedSearchName is the longest name of a saved search.
	MaxSavedSearchName = 64
	// MaxSavedSearchQuery is the longest condition a saved search keeps:
	// the bound of a search's own condition.
	MaxSavedSearchQuery = 4096
	// MaxSavedSearchOrder is the longest order a saved search keeps, in its
	// printed form: three fields of at most 128 bytes, a direction each.
	MaxSavedSearchOrder = 512
	// MaxSavedSearchDescription is the longest description, in bytes.
	MaxSavedSearchDescription = 256
	// MaxSavedSearchesPerKey is the most saved searches one key makes. The
	// bound is of a list a person reads, and of what one key can fill the
	// tenant's table with.
	MaxSavedSearchesPerKey = 100
	// MaxSavedSearchesPerTenant is the most saved searches a tenant holds.
	MaxSavedSearchesPerTenant = 1000
)

// SavedSearchLocalOwner is the owner a saved search the local operator
// makes is kept under: it holds a "-", which no API key's id holds (an id
// is base58), so no key is ever taken for it.
const SavedSearchLocalOwner = "local-operator"

// The levels a saved search lists, as query.Level names them.
var savedSearchLevels = []string{"patient", "study", "series", "instance"}

// SavedSearch is a search kept by name in a tenant: a level, a condition
// and an order, run in their place under the caller's own key.
type SavedSearch struct {
	// Name is 1 to MaxSavedSearchName of a-z, 0-9, ".", "_" and "-", unique
	// in the tenant. The alphabet is the label's in lower case, so a name
	// cannot carry a patient's name written as one.
	Name string
	// Level is the level whose rows a run lists: "patient", "study" or
	// "series".
	Level string
	// Query is the condition in its canonical form (query.Print of the
	// resolved tree), "" for every row of the level.
	Query string
	// Order is the order in its canonical form (query.PrintOrder of the
	// resolved order), "" for the order of the ids.
	Order string
	// Description is what the search is for, in a person's words.
	Description string
	// OwnerKey is the id of the key that made it, or SavedSearchLocalOwner.
	OwnerKey string
	// OwnerHolder is the holder of that key when it made it.
	OwnerHolder string
	// QueryMasked says the condition and description as kept were written
	// by a masked key: only then are they answered to a masked key that did
	// not write them.
	QueryMasked bool
	// Shared says every key with a grant on the tenant sees and runs it.
	Shared bool
	// Created and Updated are when it was made and last replaced.
	Created, Updated time.Time
}

// ETag returns the saved search's etag (ETag of its update time). A page
// token of a run of it is bound to it, so a replace closes every page of
// a run made before.
func (s SavedSearch) ETag() string { return ETag(s.Updated) }

// SavedSearchChange is a replace of a saved search: everything a save
// gives but its owner, which a replace keeps.
type SavedSearchChange struct {
	// Name names the saved search replaced.
	Name string
	// Level, Query, Order, Description, Shared and QueryMasked replace the
	// stored ones.
	Level, Query, Order, Description string
	// Shared replaces the stored flag.
	Shared bool
	// QueryMasked is whether the key that writes the new condition and
	// description is masked: they are then ones a masked key wrote.
	QueryMasked bool
	// Want is the update time the caller's etag named (ParseETag); the zero
	// time for no condition.
	Want time.Time
	// Now is when the change is made; the stored update time moves to
	// NextUpdated of it.
	Now time.Time
}

// SavedSearchCheck is what a change of a saved search asks of the row it
// changes, read in the change's transaction: whether the caller may change
// it. Its error is returned as it is and nothing is changed. It may be
// called more than once for one change (Guard), and must be safe to repeat.
type SavedSearchCheck func(stored SavedSearch) error

// SavedSearchFilter is which saved searches a list answers.
type SavedSearchFilter struct {
	// All answers every saved search of the tenant (an admin's list).
	All bool
	// Owners answers, beside every shared one, those made by these keys:
	// the caller's key and the keys it was rotated from. At most
	// master.MaxRotations+1.
	Owners []string
}

// SavedSearches keeps a tenant's saved searches. A saved search belongs
// to the tenant's data: it moves with the tenant and is in its backup; it
// is in no storage, so a rebuild from storage does not bring it back.
type SavedSearches interface {
	// CreateSavedSearch stores s, which ValidateSavedSearch accepts, with
	// the audit entry in the same transaction, under guard. A name the
	// tenant holds is a Conflict, whoever holds it; a tenant at
	// MaxSavedSearchesPerTenant, or an owner at MaxSavedSearchesPerKey, is
	// a Precondition failure naming the bound. Nothing is stored then.
	// line is the owner's rotation chain, the keys s.OwnerKey was rotated
	// from (s.OwnerKey itself is always counted): the per-key bound counts
	// the searches of the whole chain, so rotating a key does not start a
	// fresh allowance. At most master.MaxRotations+1 ids.
	CreateSavedSearch(ctx context.Context, s SavedSearch, line []string, audit master.AuditEntry, guard Guard) error
	// ReplaceSavedSearch replaces the saved search c names with c, keeping
	// its owner and creation time, after check accepts the stored row and,
	// when c.Want is set, its update time is c.Want (StaleETag otherwise),
	// with the audit entry, under guard. It returns the saved search as
	// stored. NotFound when there is none.
	ReplaceSavedSearch(ctx context.Context, c SavedSearchChange, check SavedSearchCheck, audit master.AuditEntry, guard Guard) (SavedSearch, error)
	// DeleteSavedSearch removes the saved search of the name after check
	// accepts it and, when want is not zero, its update time is want
	// (StaleETag otherwise), with the audit entry, under guard. NotFound
	// when there is none.
	DeleteSavedSearch(ctx context.Context, name string, want time.Time, check SavedSearchCheck, audit master.AuditEntry, guard Guard) error
	// SavedSearch returns the saved search of the name, NotFound when there
	// is none.
	SavedSearch(ctx context.Context, name string) (SavedSearch, error)
	// ListSavedSearches returns a page of the saved searches f keeps, in
	// order of name, and the cursor of the next page, empty after the last.
	ListSavedSearches(ctx context.Context, f SavedSearchFilter, page master.Page) ([]SavedSearch, string, error)
}

// ValidateSavedSearchName returns an Invalid error unless name can name a
// saved search.
func ValidateSavedSearchName(name string) error {
	if name == "" || len(name) > MaxSavedSearchName {
		return savedNameError()
	}
	for i := range len(name) {
		c := name[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '.' && c != '_' && c != '-' {
			return savedNameError()
		}
	}
	return nil
}

// savedNameError is the refusal of a name that cannot be one.
func savedNameError() error {
	return invalid("a saved search's name is 1 to " + strconv.Itoa(MaxSavedSearchName) + " of a-z, 0-9, \".\", \"_\" and \"-\"")
}

// ValidateSavedSearchDescription returns an Invalid error unless d can be
// a saved search's description: UTF-8 without control characters, at most
// MaxSavedSearchDescription bytes.
func ValidateSavedSearchDescription(d string) error {
	if len(d) > MaxSavedSearchDescription || !utf8.ValidString(d) {
		return invalid("a saved search's description is at most " + strconv.Itoa(MaxSavedSearchDescription) + " bytes of UTF-8 text")
	}
	for _, r := range d {
		if r < 0x20 || r == 0x7F {
			return invalid("a saved search's description holds no control characters")
		}
	}
	return nil
}

// validateSavedContent checks what a save and a replace both give.
func validateSavedContent(level, q, order, description string) error {
	switch {
	case !slices.Contains(savedSearchLevels, level):
		return invalid("a saved search lists patients, studies, series or instances")
	case len(q) > MaxSavedSearchQuery:
		return invalid("a saved search's condition is at most " + strconv.Itoa(MaxSavedSearchQuery) + " bytes")
	case len(order) > MaxSavedSearchOrder:
		return invalid("a saved search's order is at most " + strconv.Itoa(MaxSavedSearchOrder) + " bytes")
	}
	return ValidateSavedSearchDescription(description)
}

// ValidateSavedSearch returns an Invalid error unless s can be stored.
func ValidateSavedSearch(s SavedSearch) error {
	if err := ValidateSavedSearchName(s.Name); err != nil {
		return err
	}
	if err := validateSavedContent(s.Level, s.Query, s.Order, s.Description); err != nil {
		return err
	}
	if !validKeyID(s.OwnerKey) {
		return invalid("a saved search's owner is a key's id")
	}
	if len(s.OwnerHolder) > master.MaxHolderLength || !utf8.ValidString(s.OwnerHolder) {
		return invalid("a saved search's holder is at most " + strconv.Itoa(master.MaxHolderLength) + " bytes of UTF-8 text")
	}
	if s.Created.IsZero() || s.Updated.Before(s.Created) {
		return invalid("a saved search has a creation time, and is not updated before it")
	}
	return nil
}

// Validate returns an Invalid error unless c can replace a saved search.
func (c SavedSearchChange) Validate() error {
	if err := ValidateSavedSearchName(c.Name); err != nil {
		return err
	}
	if c.Now.IsZero() {
		return invalid("a replace of a saved search has a time")
	}
	return validateSavedContent(c.Level, c.Query, c.Order, c.Description)
}

// ValidateSavedSearchFilter returns an Invalid error unless f can filter a
// list.
func ValidateSavedSearchFilter(f SavedSearchFilter) error {
	if len(f.Owners) > master.MaxRotations+1 {
		return invalid("a list of saved searches names at most " + strconv.Itoa(master.MaxRotations+1) + " owners")
	}
	for _, o := range f.Owners {
		if !validKeyID(o) {
			return invalid("a saved search's owner is a key's id")
		}
	}
	return nil
}

// SavedSearchViewer is a caller as the rules of saved searches see it.
type SavedSearchViewer struct {
	// Line is the caller's key id and the ids of the keys it was rotated
	// from (master.FindRotatedFrom), nearest first; SavedSearchLocalOwner
	// for the local operator.
	Line []string
	// Role is the caller's role on the tenant.
	Role master.Role
	// Masked says the caller is a masked key.
	Masked bool
}

// Owns reports whether the caller made s, or a key it was rotated from did.
func (v SavedSearchViewer) Owns(s SavedSearch) bool { return slices.Contains(v.Line, s.OwnerKey) }

// Sees reports whether the caller may read and run s: its own, a shared
// one, or any for an admin of the tenant.
func (v SavedSearchViewer) Sees(s SavedSearch) bool {
	return s.Shared || v.Owns(s) || v.Role.Includes(master.RoleAdmin)
}

// Withheld reports whether s's condition and description are kept from the
// caller: a masked key is never answered a condition or description no
// masked key wrote, since both are what a person typed and may hold a
// patient's original values. Who wrote them as kept decides, not who made
// the search: a masked key's own shared search that a key that is not
// masked replaced is withheld from it too.
func (v SavedSearchViewer) Withheld(s SavedSearch) bool {
	return v.Masked && !s.QueryMasked
}

// Filter is the list filter of what the caller sees.
func (v SavedSearchViewer) Filter() SavedSearchFilter {
	if v.Role.Includes(master.RoleAdmin) {
		return SavedSearchFilter{All: true}
	}
	return SavedSearchFilter{Owners: v.Line}
}

// CreateRole returns the role a save of a new search needs: writer to share
// it, reader otherwise (a private search changes nothing another key
// relies on).
func CreateRole(shared bool) master.Role {
	if shared {
		return master.RoleWriter
	}
	return master.RoleReader
}

// ReplaceRole returns the role a replace of stored with a search shared or
// not needs, or the refusal: a search the caller does not see is NotFound;
// another key's private search is refused to every key, since its owner
// alone decides what it holds; a shared search, before or after, needs
// writer, since other keys run it; one's own private search, reader.
func (v SavedSearchViewer) ReplaceRole(stored SavedSearch, shared bool) (master.Role, error) {
	switch {
	case !v.Sees(stored):
		return "", SavedSearchNotFound()
	case !v.Owns(stored) && !stored.Shared:
		return "", fault.New(fault.Denied, "the saved search is another key's private search; only its owner replaces it")
	case stored.Shared || shared:
		return master.RoleWriter, nil
	}
	return master.RoleReader, nil
}

// DeleteRole returns the role a removal of stored needs, or the refusal:
// a search the caller does not see is NotFound; one's own private search,
// reader; a shared search, writer; another key's private search, admin.
func (v SavedSearchViewer) DeleteRole(stored SavedSearch) (master.Role, error) {
	switch {
	case !v.Sees(stored):
		return "", SavedSearchNotFound()
	case stored.Shared:
		return master.RoleWriter, nil
	case v.Owns(stored):
		return master.RoleReader, nil
	}
	return master.RoleAdmin, nil
}

// SavedSearchNotFound is the answer for a saved search that does not exist
// or that the caller may not see: the same, so a private search's content
// is never told by a read (only a save under its name tells the name is
// taken).
func SavedSearchNotFound() error {
	return fault.New(fault.NotFound, "the tenant has no saved search of that name that this key may see")
}

// SavedSearchTaken is the answer for a save under a name the tenant holds,
// whose ever it is: names are not secret, and the answer says no more.
func SavedSearchTaken() error {
	return fault.New(fault.Conflict, "the tenant already has a saved search of that name; choose another name, or replace it")
}
