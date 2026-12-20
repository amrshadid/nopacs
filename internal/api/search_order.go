// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// requestOrder reads a search request's order: each field as a condition
// writes it, at most one past query.MaxOrderFields read, so ResolveOrder
// names the field past the bound without a long list being parsed.
func requestOrder(req *v1.SearchRequest) ([]query.OrderField, error) {
	var out []query.OrderField
	for i, o := range req.GetOrder() {
		if i > query.MaxOrderFields {
			break
		}
		if o.GetField() == "" {
			return nil, invalid("order", "each entry names a field")
		}
		f, err := query.ParseField(o.GetField())
		if err != nil {
			return nil, orderError(err)
		}
		out = append(out, query.OrderField{Field: f, Descending: o.GetDescending()})
	}
	return out, nil
}

// resolveOrder returns o, an order of a search of level, as the catalog's
// own fields name it (query.Registry.ResolveOrder), so the audit, the page
// token's binding and the database name one field whichever name was
// written; an order the level cannot be sorted by is Invalid, naming the
// field and why.
func resolveOrder(o []query.OrderField, level query.Level) ([]query.OrderField, error) {
	if len(o) == 0 {
		return nil, nil
	}
	r, err := search.Registry().ResolveOrder(o, level)
	if err != nil {
		return nil, orderError(err)
	}
	return r, nil
}

// orderError returns the Invalid error of an order the query package
// refused, its message naming the request's order in place of the package
// ("order: ImageType: it is multi-valued, ...").
func orderError(err error) error {
	return fault.Wrap(fault.Invalid, err, "order: "+strings.TrimPrefix(err.Error(), "query: "))
}

// recordedError is an error answered with its own message but recorded in
// the audit log with reason: for text the caller wrote that the answer may
// quote back to them and the log must not hold (an order is free text, and a
// word where a direction goes can be a patient's name).
type recordedError struct {
	error
	reason string
}

// Unwrap returns the error the caller is answered with.
func (e *recordedError) Unwrap() error { return e.error }

// recordedAs returns err, answered as it is, whose audit entry records reason.
func recordedAs(err error, reason string) error {
	return &recordedError{error: err, reason: reason}
}

// exportOrderError is orderError for an export's order parameter, which the
// caller writes as text: the answer quotes the text where it went wrong, and
// the audit entry records only where (the byte's offset), never the text.
func exportOrderError(err error) error {
	reason := "order: the order does not parse; write a comma list of FIELD [asc|desc]"
	var se *query.SyntaxError
	if errors.As(err, &se) {
		reason = "order: the order does not parse at offset " + strconv.Itoa(se.Offset) + "; write a comma list of FIELD [asc|desc]"
	}
	return recordedAs(orderError(err), reason)
}

// orderDetails records in details, under detailOrder, the order of a search
// of level: its fields, as the catalog names them, and directions
// (query.PrintOrder of the resolved order), never a value; "invalid" for one
// that does not parse or resolve, and nothing for no order.
func orderDetails(details map[string]string, o []query.OrderField, err error, level query.Level) {
	if err == nil && len(o) == 0 {
		return
	}
	if err == nil {
		o, err = resolveOrder(o, level)
	}
	if err != nil {
		details[detailOrder] = invalidValue
		return
	}
	details[detailOrder] = clip(query.PrintOrder(o), 512)
}

// sortRows sets q.SortRows from the tenant's search.sort-rows when q has an
// order: the most rows the database sorts for it.
func (c *core) sortRows(ctx context.Context, st tenant.Store, q *tenant.SearchQuery) error {
	if len(q.Order) == 0 {
		return nil
	}
	if c.seams.sortRows > 0 {
		q.SortRows = c.seams.sortRows
		return nil
	}
	n, err := c.values().OnTenant(st).SearchSortRows(ctx)
	if err != nil {
		return err
	}
	if c.seams.sortRowsRead != nil {
		c.seams.sortRowsRead(n)
	}
	q.SortRows = n
	return nil
}

// pageTokenContext is what a sealed page token is bound to beside the
// database's own binding: the method, the tenant and the resolved order, so
// a token sealed for one tenant or order does not open for another.
func pageTokenContext(tenantName string, order []query.OrderField) string {
	return "nopacs.v1.SearchService/Search\x00" + tenantName + "\x00" + query.PrintOrder(order)
}

// sealPageToken returns the page token of an ordered search's next page:
// the database's cursor, which holds the sort values of the page's last row
// (read from its files: a sort by PatientID puts a patient's identifier in
// it, and tokens end up in logs and URLs), sealed under the installation's
// key file (secret.Keys.SealCursor), so the caller can neither read nor
// alter it. The empty cursor, after the last page, stays empty.
func (c *core) sealPageToken(cursor, bound string) (string, error) {
	if cursor == "" {
		return "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", fault.Wrap(fault.Internal, err, "a page token cannot be sealed")
	}
	sealed, err := c.keys.SealCursor(bound, raw)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

// openPageToken returns the database's cursor a token sealPageToken made
// holds. A token that does not open (forged, altered, of another tenant or
// order, made under another key file, or an unsealed one) is refused with
// the message every refused page token has.
func (c *core) openPageToken(token, bound string) (string, error) {
	if token == "" {
		return "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err == nil {
		raw, err = c.keys.OpenCursor(bound, raw)
	}
	if err != nil {
		return "", listError(fault.New(fault.Invalid, "the page token does not open"), token)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}
