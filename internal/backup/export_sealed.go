// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/sealedplace"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/snapshot"
)

// The sealed values of a tenant's database as its rows pass by, on an
// export and an import. Where they are is the list a rotation of the key
// file uses (sqlkit.TenantSealed), and what each is sealed under is
// sealedplace's: a list of this package's own once missed six of the nine
// places, whose values then opened on no importing installation.

// sealedAt is where one sealed value is in a table's rows.
type sealedAt struct {
	kind master.SealedKind
	// value is the position of the sealed column, row those of the columns
	// that name the row, -1 for one the table does not have.
	value int
	row   []int
}

// sealedIn returns where the sealed values are in the rows of a tenant's
// table with these columns.
func sealedIn(table string, cols []snapshot.Column) []sealedAt {
	at := func(name string) int {
		return slices.IndexFunc(cols, func(c snapshot.Column) bool { return c.Name == name })
	}
	var out []sealedAt
	for _, c := range sqlkit.TenantSealed {
		if c.Table != table || at(c.Column) < 0 {
			continue
		}
		s := sealedAt{kind: c.Kind, value: at(c.Column)}
		for _, name := range c.Row {
			s.row = append(s.row, at(name))
		}
		out = append(out, s)
	}
	return out
}

// read returns the sealed value in values, its context and what a message
// calls it; a nil value for a row that holds none.
func (s sealedAt) read(tenantID string, values []any) (sealed []byte, under, name string, err error) {
	if values[s.value] == nil {
		return nil, "", "", nil
	}
	wrong := fault.New(fault.Invalid, "backup: a "+sealedplace.Name(s.kind, nil)+"is not of its column's kind")
	sealed, ok := values[s.value].([]byte)
	if !ok {
		return nil, "", "", wrong
	}
	if len(sealed) == 0 {
		return nil, "", "", nil // No value, as NULL is.
	}
	row := s.names(values)
	if row == nil {
		return nil, "", "", wrong
	}
	under, err = sealedplace.Context(tenantID, s.kind, row)
	return sealed, under, sealedplace.Name(s.kind, row), err
}

// names returns what names the row of values, nil when a part is missing.
func (s sealedAt) names(values []any) []string {
	row := make([]string, len(s.row))
	for i, at := range s.row {
		if at < 0 {
			return nil
		}
		switch v := values[at].(type) {
		case string:
			row[i] = v
		case int64:
			row[i] = strconv.FormatInt(v, 10)
		default:
			return nil
		}
	}
	return row
}

// carry opens the sealed value in values with from and puts it back sealed
// under to, with the same context.
func (s sealedAt) carry(tenantID string, from, to *secret.Keys, values []any) error {
	sealed, under, name, err := s.read(tenantID, values)
	if err != nil || sealed == nil {
		return err
	}
	plain, err := from.Open(under, sealed)
	if err != nil {
		return fault.Wrap(fault.Invalid, err, "backup: the "+name+" does not open; it cannot be carried. "+
			"Give it its value again or remove what holds it; nopacs-server key status, with the server stopped, names every one and says how")
	}
	again, err := to.Seal(under, plain)
	clear(plain)
	if err != nil {
		return err
	}
	values[s.value] = again
	return nil
}

// namedUnopened is how many values that do not open a refusal names.
const namedUnopened = 10

// unopenedRows finds, as an export is first read, the sealed values its
// transfer key does not open: versions before the list above was shared
// left some under the exporting installation's key.
type unopenedRows struct {
	keys     *secret.Keys
	tenantID string
	table    string
	at       []sealedAt
	// all are every one, and needed those no import may leave out
	// (dropRules).
	all, needed namedValues
}

// namedValues counts values and keeps the first of their names.
type namedValues struct {
	names []string
	count int
}

// add counts one more.
func (n *namedValues) add(name string) {
	n.count++
	if len(n.names) < namedUnopened {
		n.names = append(n.names, name)
	}
}

// text returns the names kept, and how many more there are.
func (n namedValues) text() string {
	s := strings.Join(n.names, "; ")
	if more := n.count - len(n.names); more > 0 {
		s += fmt.Sprintf(" and %d more", more)
	}
	return s
}

// row takes one row of the section being read.
func (u *unopenedRows) row(table string, cols []snapshot.Column, values []any) {
	if table != u.table {
		u.table, u.at = table, sealedIn(table, cols)
	}
	for _, s := range u.at {
		sealed, under, name, err := s.read(u.tenantID, values)
		if err == nil && sealed == nil {
			continue
		}
		_, droppable := dropRules[s.kind]
		if err == nil {
			var plain []byte
			plain, err = u.keys.Open(under, sealed)
			clear(plain)
		} else {
			droppable = false
			name = sealedplace.Name(s.kind, nil) + "(a row that is not whole)"
		}
		if err == nil {
			continue
		}
		u.all.add(name)
		if !droppable {
			u.needed.add(name)
		}
	}
}

// refuse returns why an export holding such values is not imported, before
// anything is written. They cannot be stored as if good: nothing on this
// installation opens them, which would be seen only when each is first used.
// With drop the import goes on without them, but for those it needs.
func (u *unopenedRows) refuse(tenantName string, drop bool) error {
	if u == nil || u.all.count == 0 || drop && u.needed.count == 0 {
		return nil
	}
	again := "Bring the exporting installation to this version, take the tenant back there (nopacs tenant reclaim " + tenantName + ") and export it again"
	if u.needed.count > 0 {
		return fault.New(fault.Precondition, "backup: the export holds "+strconv.Itoa(u.needed.count)+" sealed value(s) its transfer key does not open and "+
			"the tenant cannot be without: "+u.needed.text()+". Nothing was written, and "+dropFlag+" does not leave them out. "+again)
	}
	return fault.New(fault.Precondition, "backup: the export holds "+strconv.Itoa(u.all.count)+" sealed value(s) its transfer key does not open: "+
		u.all.text()+". An earlier version of NoPACs made it and left them under the exporting installation's key file, so nothing here could open them. "+
		"Nothing was written. "+again+"; or, when it cannot export again, import with "+dropFlag+
		", which leaves these out, turns off or ends what held them, and says how each is given again")
}
