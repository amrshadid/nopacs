// SPDX-License-Identifier: Apache-2.0

package testkit_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestCountSQLiteSeesEveryStatement guards the count on SQLite: a read
// through the read pool and a write through the write pool are both seen,
// with their text, and the transaction around the write is not counted. A
// count that missed a pool would pass every operation that used it.
func TestCountSQLiteSeesEveryStatement(t *testing.T) {
	p := openSQLite(t)
	s := testkit.CountSQLite(t, p)
	if got := s.Take(); len(got) != 0 {
		t.Fatalf("counted before anything ran: %q", got)
	}
	if _, err := p.Storage(t.Context(), "none"); err == nil {
		t.Fatal("a storage that was never added is answered")
	}
	read := s.Take()
	if len(read) != 1 || !strings.HasPrefix(read[0], "SELECT") || !strings.Contains(read[0], "storages") {
		t.Errorf("one read of one row was counted as %q", read)
	}
	if _, err := testkit.GenerateTenant(t.Context(), p, testkit.TenantShape{Instances: 1, Seed: 1, Profiles: profiles(t)}); err != nil {
		t.Fatal(err)
	}
	wrote := s.Take()
	if !slices.ContainsFunc(wrote, func(q string) bool { return strings.HasPrefix(q, "INSERT INTO instances") }) {
		t.Errorf("the insert of an instance is not among the %d statements counted", len(wrote))
	}
	for _, q := range wrote {
		if l := strings.ToLower(q); strings.HasPrefix(l, "begin") || strings.HasPrefix(l, "commit") {
			t.Errorf("the transaction itself is counted: %s", q)
		}
	}
}

// TestGrowthIsSeenAndNamed guards the guard: an operation that reads once
// per row is a problem that names the operation, both counts and the
// statement that grew; the same operation with its rise listed is not, one
// whose cost at n is another than the one stated is, and a listed rise that
// is gone is.
func TestGrowthIsSeenAndNamed(t *testing.T) {
	p := openSQLite(t)
	s := testkit.CountSQLite(t, p)
	rows := 3
	perRow := testkit.GrowthOperation{Name: "a read per row", Rows: "rows", Statements: 3, Run: func(ctx context.Context) error {
		for range rows {
			if _, err := p.Storage(ctx, "none"); err == nil {
				t.Error("a storage that was never added is answered")
			}
		}
		return nil
	}}
	listed := perRow
	listed.Rise = testkit.GrowthRise{Statements: 9, Why: "one read per row", Known: true}
	gone := perRow
	gone.Rise = testkit.GrowthRise{Statements: 20, Why: "a page", Known: true}
	restated := listed
	restated.Statements = 2
	results := testkit.MeasureGrowth(t.Context(), t, testkit.GrowthCounters{Statements: s}, func() { rows = 12 },
		[]testkit.GrowthOperation{perRow, listed, gone, restated})

	for _, exact := range []bool{true, false} {
		got := results[0].Problem(exact)
		for _, want := range []string{"a read per row", "3 statements at n and 12 at 4n", "9 more: SELECT"} {
			if !strings.Contains(got, want) {
				t.Errorf("exact %v: the growth is reported as %q, without %q", exact, got, want)
			}
		}
		if got := results[1].Problem(exact); got != "" {
			t.Errorf("exact %v: a listed rise is a problem: %s", exact, got)
		}
	}
	if got := results[2].Problem(true); !strings.Contains(got, "no longer so") {
		t.Errorf("a listed rise that is smaller now is reported as %q", got)
	}
	if got := results[3].Problem(true); !strings.Contains(got, "states 2 statements") {
		t.Errorf("a cost other than the one stated is reported as %q", got)
	}
}

// caughtTB is a test that keeps what it is failed with.
type caughtTB struct {
	testing.TB
	said string
}

// Fatalf keeps the message and ends the goroutine, as a test's own does.
func (c *caughtTB) Fatalf(format string, args ...any) {
	c.said = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// TestAnUnsteadyCostNamesWhatChanged guards the message of an operation
// that something ran beside: the run that differs, whether it cost more or
// less, fails with the operation, both counts and the statement, so nobody
// has to see it happen again to find what it was.
func TestAnUnsteadyCostNamesWhatChanged(t *testing.T) {
	p := openSQLite(t)
	s := testkit.CountSQLite(t, p)
	for word, twiceAt := range map[string]int{"more": 3, "fewer": 2} {
		run := 0
		once := testkit.GrowthOperation{Name: "a read", Rows: "rows", Statements: 1, Run: func(ctx context.Context) error {
			run++
			reads := 1
			if run == twiceAt {
				reads = 2
			}
			for range reads {
				if _, err := p.Storage(ctx, "none"); err == nil {
					t.Error("a storage that was never added is answered")
				}
			}
			return nil
		}}
		caught := &caughtTB{TB: t}
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			testkit.MeasureGrowth(t.Context(), caught, testkit.GrowthCounters{Statements: s}, func() {}, []testkit.GrowthOperation{once})
		}()
		<-ended
		for _, want := range []string{"a read at n is not steady", "1 statements", "2 and 0", "1 " + word + ": SELECT"} {
			if word == "fewer" {
				want = strings.NewReplacer("1 statements", "2 statements", "2 and 0", "1 and 0").Replace(want)
			}
			if !strings.Contains(caught.said, want) {
				t.Errorf("a cost that changed is reported as %q, without %q", caught.said, want)
			}
		}
	}
}

// TestCountPostgresReadsTheWire guards the count on Postgres without a
// Postgres: what a client sends, cut into single bytes so that no message
// comes whole, is passed on unchanged, and of it the executions of a
// prepared statement, one by one, and a simple query are recorded, while
// preparing, a copy's rows, a transaction's own statements and the fold of
// the count of changes are not.
func TestCountPostgresReadsTheWire(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan []byte, 1)
	go func() {
		defer close(got)
		c, err := l.Accept()
		if err != nil {
			return
		}
		b, _ := io.ReadAll(c)
		got <- b
		_ = c.Close()
	}()
	t.Cleanup(func() { _ = l.Close() })

	address, s := testkit.CountPostgres(t, "postgres://u:p@"+l.Addr().String()+"/db?sslmode=require")
	if !strings.Contains(address, "sslmode=disable") || strings.Contains(address, l.Addr().String()) {
		t.Fatalf("the proxy's address is %s", address)
	}
	host := strings.TrimPrefix(address[:strings.Index(address, "/db")], "postgres://u:p@")
	c, err := net.Dial("tcp", host)
	if err != nil {
		t.Fatal(err)
	}
	// A client that first asks for encryption sends eight bytes with no type.
	sent := binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, 8), 80877103)
	for _, m := range []pgproto3.FrontendMessage{
		&pgproto3.StartupMessage{ProtocolVersion: pgproto3.ProtocolVersionNumber, Parameters: map[string]string{"user": "u"}},
		&pgproto3.Parse{Name: "s1", Query: "SELECT 1\n  FROM instances"},
		&pgproto3.Describe{ObjectType: 'S', Name: "s1"},
		&pgproto3.Sync{},
		&pgproto3.Query{String: "begin"},
		&pgproto3.Bind{PreparedStatement: "s1", Parameters: [][]byte{[]byte("a\x00b")}},
		&pgproto3.Execute{},
		&pgproto3.Bind{DestinationPortal: "p", PreparedStatement: "s1"},
		&pgproto3.Execute{Portal: "p"},
		&pgproto3.Sync{},
		&pgproto3.CopyData{Data: []byte(strings.Repeat("Q", 5000))},
		&pgproto3.Query{String: "SELECT 2"},
		&pgproto3.Query{String: "SELECT n FROM change_mark FOR UPDATE"},
		&pgproto3.Query{String: "commit"},
		&pgproto3.Terminate{},
	} {
		if sent, err = m.Encode(sent); err != nil {
			t.Fatal(err)
		}
	}
	for _, b := range sent {
		if _, err := c.Write([]byte{b}); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(c); err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	if b := <-got; string(b) != string(sent) {
		t.Errorf("the server was sent %d bytes that are not the %d the client sent", len(b), len(sent))
	}
	want := []string{"SELECT 1 FROM instances", "SELECT 1 FROM instances", "SELECT 2"}
	if got := s.Take(); !slices.Equal(got, want) {
		t.Errorf("recorded %q, want %q", got, want)
	}
}

// TestAStatementIsCountedWhereverTheWireIsCut guards the count against the
// network: a connection's first message, or any after it, that comes in two
// parts, cut at any byte, is read as the one that comes whole. Read before its
// end, the first message made the rest of the connection count nothing.
func TestAStatementIsCountedWhereverTheWireIsCut(t *testing.T) {
	sent := binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, 8), 80877103)
	var err error
	for _, m := range []pgproto3.FrontendMessage{
		&pgproto3.StartupMessage{ProtocolVersion: pgproto3.ProtocolVersionNumber, Parameters: map[string]string{"user": "u"}},
		&pgproto3.Parse{Name: "s1", Query: "SELECT 1"},
		&pgproto3.Bind{PreparedStatement: "s1"},
		&pgproto3.Execute{},
		&pgproto3.Sync{},
		&pgproto3.Query{String: "SELECT 2"},
	} {
		if sent, err = m.Encode(sent); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"SELECT 1", "SELECT 2"}
	for cut := range len(sent) + 1 {
		if got := testkit.ReadFrontend(sent[:cut], sent[cut:]); !slices.Equal(got, want) {
			t.Errorf("cut after %d of %d bytes: recorded %q, want %q", cut, len(sent), got, want)
		}
	}
}
