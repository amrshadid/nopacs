// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// maskedRefusal is a field a masked search may not name, and why.
type maskedRefusal struct {
	field, why string
}

// refused returns the first field of q's condition, order or facet the mask
// does not let a search name, or ok false when there is none. A withheld
// field would answer, by which rows match or how they sort, the values the
// answer withholds (a prefix, a range, an order, a facet, each a way to
// guess them); a date the mask moves would line the true date up with the
// moved one, and tell the shift.
func (m *readMask) refused(q tenant.SearchQuery) (maskedRefusal, bool) {
	check := func(f query.Field) (maskedRefusal, bool) {
		switch m.show(f) {
		case profile.MaskKept:
			return maskedRefusal{}, false
		case profile.MaskShifted:
			return maskedRefusal{field: query.FieldString(f), why: "the mask shows this key dates moved by a shift of its own, " +
				"and a condition, an order or a facet on the true date would tell the shift"}, true
		}
		return maskedRefusal{field: query.FieldString(f), why: "the mask withholds it from this key for series archived as received"}, true
	}
	var walk func(n query.Node) (maskedRefusal, bool)
	walk = func(n query.Node) (maskedRefusal, bool) {
		switch n := n.(type) {
		case *query.And:
			for _, c := range n.Children {
				if r, bad := walk(c); bad {
					return r, true
				}
			}
			return maskedRefusal{}, false
		case *query.Or:
			for _, c := range n.Children {
				if r, bad := walk(c); bad {
					return r, true
				}
			}
			return maskedRefusal{}, false
		case *query.Not:
			return walk(n.Child)
		case *query.Has:
			return walk(n.Child)
		case *query.Leaf:
			return check(n.Field)
		case nil:
			return maskedRefusal{}, false
		}
		// A node this check does not know is refused: what it compares
		// cannot be told shown.
		return maskedRefusal{field: "the condition", why: "it holds a comparison the mask cannot check"}, true
	}
	if q.Condition != nil {
		if r, bad := walk(q.Condition); bad {
			return r, true
		}
	}
	for _, o := range q.Order {
		if r, bad := check(o.Field); bad {
			return r, true
		}
	}
	if q.Facet != nil {
		return check(*q.Facet)
	}
	return maskedRefusal{}, false
}

// exactLookup reports whether q is the one search the mask allows on a
// withheld field when the tenant allows it (mask.exact-lookup): a patient's
// whole identifier compared exactly ("PatientID == ..."), alone, with no
// order, count or facet, so it answers whether that patient is held and
// nothing more.
func (m *readMask) exactLookup(q tenant.SearchQuery) bool {
	if !m.exact || len(q.Order) > 0 || q.Count || q.Facet != nil {
		return false
	}
	l, ok := q.Condition.(*query.Leaf)
	if !ok || l.Field.Catalog != "" || l.Field.Indexed || len(l.Field.Path) != 1 {
		return false
	}
	s := l.Field.Path[0]
	return s.Tag == tagPatientID && s.Creator == "" && l.Op == query.OpEqual && !l.Fold &&
		len(l.Values) == 1 && l.Values[0].Kind == query.KindText && l.Values[0].Text != ""
}

// maskSearch checks q, a masked key's search under the tenant's mask, and
// readies it: it returns the details the audit entry adds, whether q is an
// exact lookup, and the refusal of a field the mask withholds or of a
// search past the key's bound. command is how the caller's own key runs the
// same search, given in a refusal. A count or a facet is asked with the
// patients counted (tenant.SearchQuery.PatientFloor).
func (c *core) maskSearch(d access.Decision, m *readMask, q *tenant.SearchQuery, command string) (map[string]string, bool, error) {
	exact := m.exactLookup(*q)
	if !exact {
		if r, bad := m.refused(*q); bad {
			return map[string]string{access.DetailMask: access.MaskHiddenField, access.DetailMaskField: clip(r.field, 128)}, false,
				fault.New(fault.Denied, r.field+" may not be searched by this key: "+r.why+
					"; run the same search with a key that is not masked: "+command)
		}
	}
	details := map[string]string{access.DetailMask: access.MaskSearch}
	if exact {
		details[access.DetailMask] = access.MaskExactLookup
	}
	if q.Condition != nil {
		kind := bucketKind{name: "masked searches", size: float64(m.perHour), period: time.Hour}
		if c.bounds.take(c.now(), bucket{kind, keyOf(d) + "\x00" + m.tenant}) != "" {
			return details, exact, fault.New(fault.Exhausted, "this key has made "+strconv.FormatInt(m.perHour, 10)+
				" searches with a condition of tenant "+m.tenant+" in the last hour, the most the tenant's mask allows (mask.searches-per-hour); try again later")
		}
	}
	q.Hide = false
	if q.Count || q.Facet != nil {
		q.PatientFloor = maskFloor
	}
	return details, exact, nil
}
