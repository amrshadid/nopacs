// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"testing"
	"unsafe"
)

// CountSQLite records every statement the stores, each a master's or a
// tenant's database opened on SQLite, send from now on.
//
// The driver opens its pools itself and gives no way to watch them, and a
// way made for tests alone does not belong in it. So the pools are found
// in the store by reflection and given a connector that wraps each connection
// they open from then on; the connections open now are closed first. A store
// whose pools are not found where they are now fails the test here, never
// counts nothing. Call it before a store is used by more than the test.
func CountSQLite(tb testing.TB, stores ...any) *Statements {
	tb.Helper()
	s := &Statements{}
	var pools []*sql.DB
	for _, store := range stores {
		found := sqlitePools(reflect.ValueOf(store), 0)
		if len(found) != 2 {
			tb.Fatalf("%T holds %d SQLite pools, want the write one and the read one: CountSQLite no longer finds them", store, len(found))
		}
		pools = append(pools, found...)
	}
	for _, db := range pools {
		// What database/sql keeps idle is its default of two or the pool's own
		// limit; the driver sets both alike.
		keep := db.Stats().MaxOpenConnections
		f := reflect.ValueOf(db).Elem().FieldByName("connector")
		if !f.IsValid() || f.Type() != reflect.TypeFor[driver.Connector]() {
			tb.Fatal("database/sql keeps its connector elsewhere: CountSQLite cannot wrap it")
		}
		at := (*driver.Connector)(unsafe.Pointer(f.UnsafeAddr())) // #nosec G103 -- the field's address and type were just checked; no interface gives a pool another connector.
		*at = countConnector{Connector: *at, s: s}
		db.SetMaxIdleConns(-1)
		db.SetMaxIdleConns(keep)
	}
	return s
}

// sqlitePools returns the connection pools found in v's fields, at most a
// few structs deep: a store embeds its base, which points to its pools.
func sqlitePools(v reflect.Value, depth int) []*sql.DB {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return nil
		}
		if v.Type() == reflect.TypeFor[*sql.DB]() {
			return []*sql.DB{(*sql.DB)(v.UnsafePointer())}
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct || depth > 3 {
		return nil
	}
	var out []*sql.DB
	for i := range v.NumField() {
		// The pools' struct, the embedded base, and the pools themselves;
		// any other field holds none.
		switch name := v.Type().Field(i).Name; name {
		case "base", "p", "write", "read":
			out = append(out, sqlitePools(v.Field(i), depth+1)...)
		}
	}
	return out
}

// countConnector opens connections that record their statements in s.
type countConnector struct {
	driver.Connector
	s *Statements
}

// Connect opens one connection, wrapped.
func (c countConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	full, ok := conn.(sqliteConn)
	if !ok {
		_ = conn.Close() // The mismatch is the failure reported.
		return nil, errors.New("the SQLite driver's connection lacks an interface the count forwards")
	}
	return &countConn{sqliteConn: full, s: c.s}, nil
}

// sqliteConn is what database/sql uses of the SQLite driver's connection.
type sqliteConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

// countConn is a connection whose executions are recorded.
type countConn struct {
	sqliteConn
	s *Statements
}

// ExecContext records one execution.
func (c *countConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.s.record(query)
	return c.sqliteConn.ExecContext(ctx, query, args)
}

// QueryContext records one execution.
func (c *countConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.s.record(query)
	return c.sqliteConn.QueryContext(ctx, query, args)
}

// PrepareContext returns a statement whose executions are recorded; the
// preparing is not one.
func (c *countConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	st, err := c.sqliteConn.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	full, ok := st.(sqliteStmt)
	if !ok {
		_ = st.Close() // The mismatch is the failure reported.
		return nil, errors.New("the SQLite driver's statement lacks an interface the count forwards")
	}
	return &countStmt{sqliteStmt: full, s: c.s, query: query}, nil
}

// sqliteStmt is what database/sql uses of the SQLite driver's statement.
type sqliteStmt interface {
	driver.Stmt
	driver.StmtExecContext
	driver.StmtQueryContext
}

// countStmt is a prepared statement whose executions are recorded.
type countStmt struct {
	sqliteStmt
	s     *Statements
	query string
}

// ExecContext records one execution.
func (c *countStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	c.s.record(c.query)
	return c.sqliteStmt.ExecContext(ctx, args)
}

// QueryContext records one execution.
func (c *countStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	c.s.record(c.query)
	return c.sqliteStmt.QueryContext(ctx, args)
}
