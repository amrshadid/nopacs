// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
)

// TestMCPFailHidesWhereTheServerIs guards what an assistant is told of a call
// that got no answer: the reason and the call, without the server's address
// (or a local socket's path), which goes to standard error only.
func TestMCPFailHidesWhereTheServerIs(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() // nothing listens there now: the call is refused
	c, err := client.New(client.Config{Server: "http://" + addr, Getenv: func(k string) string {
		if k == client.EnvKey {
			return "nopacs_k00000000001_" + strings.Repeat("S", 44)
		}
		return ""
	}})
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	tools := &mcpTools{a: &app{env: Env{Stderr: &stderr}.withDefaults()}, c: c}
	_, err = mcpCall(context.Background(), tools, "list tenants", func(ctx context.Context) (*v1.ListTenantsResponse, error) {
		return c.Tenants.ListTenants(ctx, &v1.ListTenantsRequest{})
	})
	if err == nil || err.Error() != "UNAVAILABLE: list tenants: the archive did not answer; try again" {
		t.Errorf("the assistant is told %v", err)
	}
	if !strings.Contains(stderr.String(), addr) {
		t.Errorf("standard error does not say where: %q", stderr.String())
	}
}

// TestExportRowsBounds guards how export_search reads the server's stream:
// it reads to the end line (so the server records the export as done), keeps
// rows only within the byte bound and counts the rest, takes "more" from the
// end line, and refuses a stream without its end or with rows past the
// limit.
func TestExportRowsBounds(t *testing.T) {
	var b strings.Builder
	for i := range 10 {
		fmt.Fprintf(&b, `{"series":"%d","pad":"%s"}`+"\n", i, strings.Repeat("x", 90))
	}
	body := b.String()
	got, err := exportRows(strings.NewReader(body+`{"_end": true, "rows": 10, "more": true}`+"\n"), 10, 350)
	if err != nil || len(got.rows) != 3 || got.dropped != 7 || !got.more {
		t.Errorf("kept %d, dropped %d, more %v, %v; want 3, 7, true", len(got.rows), got.dropped, got.more, err)
	}
	for _, r := range got.rows {
		if !json.Valid(r) {
			t.Errorf("a row kept is not JSON: %s", r)
		}
	}
	if _, err := exportRows(strings.NewReader(body), 10, 1<<20); err == nil || !strings.Contains(err.Error(), "ended before") {
		t.Errorf("a stream without its end line: %v", err)
	}
	if _, err := exportRows(strings.NewReader(body+`{"_end": true, "rows": 10}`+"\n"), 5, 1<<20); err == nil || !strings.Contains(err.Error(), "more rows than the limit") {
		t.Errorf("rows past the limit: %v", err)
	}
}

// TestMCPRunReadsNoEnvironment guards a command run for a tool: it reads no
// variable of this process's environment, so even a flag that names one
// (here --db-env, which the tools refuse before it gets this far) finds it
// empty and the value never travels.
func TestMCPRunReadsNoEnvironment(t *testing.T) {
	a := &app{env: Env{Getenv: func(k string) string {
		if k == "LAB_DB" {
			return "postgres://user:a-password@db/lab"
		}
		return ""
	}}.withDefaults()}
	tools := &mcpTools{a: a}
	_, err := tools.runArgv(context.Background(), "tenant create", []string{"tenant", "create", "--db-env=LAB_DB", "--json", "--", "lab9"}, nil)
	if err == nil || !strings.Contains(err.Error(), "LAB_DB, which is not set or is empty") {
		t.Errorf("the run read the environment: %v", err)
	}
}
