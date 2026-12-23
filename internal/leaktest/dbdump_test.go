// SPDX-License-Identifier: Apache-2.0

package leaktest

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// dumpTenantRows records every row of every table of the tenant database the
// receivers wrote, table by table, read straight from the database and not
// through a port: on Postgres with COPY TO STDOUT, the statement pg_dump
// --data-only reads each table with; on SQLite with a SELECT of each table
// of the file. A value the ports never show (a column the API leaves out, a
// row of a hidden instance) is searched for as well.
func dumpTenantRows(t *testing.T, s *site, w *world) map[string]string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if w.postgres != "" {
		return dumpPostgres(t, w.postgres)
	}
	path, err := (driver.SQLiteTenants{DataDir: s.dataDir}).Path(w.tenant)
	if err != nil {
		t.Fatal(err)
	}
	return dumpSQLite(ctx, t, path)
}

// dumpPostgres reads every table of the schema the address's search path
// names, as pg_dump --data-only does, one text per table, each bytea value
// added decoded.
func dumpPostgres(t *testing.T, address string) map[string]string {
	t.Helper()
	out := testkit.PostgresTableRows(t, address)
	if len(out) == 0 {
		t.Fatal("the tenant's Postgres schema holds no table")
	}
	for tb, text := range out {
		out[tb] = text + decodedBytea(text)
	}
	return out
}

// byteaText is a bytea value as COPY's text format writes it: \x and its
// bytes in hexadecimal, the backslash doubled by COPY's own escaping (\\x).
var byteaText = regexp.MustCompile(`\\\\x([0-9a-f]+)`)

// decodedBytea returns the bytes of every bytea value in a table's COPY
// text, one after another: pg_dump writes them in hexadecimal, in which no
// seeded value would be found, so they are searched decoded.
func decodedBytea(text string) string {
	var b strings.Builder
	for _, m := range byteaText.FindAllStringSubmatch(text, -1) {
		raw, err := hex.DecodeString(m[1])
		if err != nil {
			continue
		}
		b.WriteByte('\n')
		b.Write(raw)
	}
	return b.String()
}

// dumpSQLite reads every table of the tenant's SQLite file, one text per
// table, each row's values written one after another.
func dumpSQLite(ctx context.Context, t *testing.T, path string) map[string]string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	names, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`)
	if err != nil {
		t.Fatalf("the tenant's SQLite file %s: %v", path, err)
	}
	var tables []string
	for names.Next() {
		var n string
		if err := names.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	if err := names.Err(); err != nil {
		t.Fatal(err)
	}
	_ = names.Close()
	if len(tables) == 0 {
		t.Fatalf("the tenant's SQLite file %s holds no table", path)
	}
	out := map[string]string{}
	for _, tb := range tables {
		// The name is the file's own, from sqlite_master, quoted.
		rows, err := db.QueryContext(ctx, `SELECT * FROM "`+strings.ReplaceAll(tb, `"`, `""`)+`"`) // #nosec G202 -- a table name of the file, quoted.
		if err != nil {
			t.Fatalf("%s: %v", tb, err)
		}
		cols, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for rows.Next() {
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			for _, v := range vals {
				if bs, ok := v.([]byte); ok {
					b.Write(bs)
				} else {
					fmt.Fprint(&b, v)
				}
				b.WriteByte('\t')
			}
			b.WriteByte('\n')
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
		out[tb] = b.String()
	}
	return out
}

// rowsByDesign are the tables of a tenant's database that hold a seeded
// value by design, each with the reason; no table holds one a received file
// brought in. A receiver that de-identifies writes only what its profile
// gave, and a rejection note's references are kept as the profile maps them.
var rowsByDesign = map[string]string{
	"profile_versions": "the profile's text list, as an operator wrote it, holds the staff names it cleans out of free text",
}

// checkTenantRows requires no row of the tenant's database to hold an
// original value of a file a receiver that de-identifies took in, the hidden
// image's and the notes' among them, outside rowsByDesign. The file the
// receiver that archives as received took in is the control: its values are
// in the catalog by design, and finding them shows the rows were read.
func checkTenantRows(t *testing.T, s *site, w *world, all []seedFile, needles []needle) {
	t.Helper()
	raw := map[string]bool{}
	for _, f := range all {
		if f.name == "raw-dimse" {
			for _, v := range f.values {
				raw[v] = true
			}
		}
	}
	var own, control []needle
	for _, n := range needles {
		if raw[n.value] {
			control = append(control, n)
		} else {
			own = append(own, n)
		}
	}
	tables := dumpTenantRows(t, s, w)
	var items []surface
	size := 0
	for name, text := range tables {
		items = append(items, surface{label: "tenant-db rows " + name, who: w.tenant, text: text})
		size += len(text)
	}
	if len(search(items, control)) == 0 {
		t.Fatalf("no original value of the file archived as received is in the tenant database's %d tables (%d bytes): the search of its rows proves nothing", len(tables), size)
	}
	var shown []finding
	byDesign := map[string]int{}
	for _, f := range search(items, own) {
		if _, ok := rowsByDesign[strings.TrimPrefix(f.label, "tenant-db rows ")]; ok {
			byDesign[f.label]++
			continue
		}
		shown = append(shown, f)
	}
	for label, n := range byDesign {
		t.Logf("%s holds %d seeded forms by design (%s)", label, n, rowsByDesign[strings.TrimPrefix(label, "tenant-db rows ")])
	}
	if len(shown) > 0 {
		t.Errorf("the tenant database's rows hold an original value of a file a receiver de-identified:\n%s", describe(shown))
	}
	t.Logf("the tenant database's rows: %d tables, %d bytes, read on %s", len(tables), size, map[bool]string{true: "Postgres", false: "SQLite"}[w.postgres != ""])
}
