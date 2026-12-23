// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"fmt"
	"testing"

	"connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestGrantHoldersSayWhenMoreKeysExistThanWereRead guards the HOLDER column
// of a tenant's grants: the keys are read in at most five pages, so a key
// past them is shown as "more keys than shown" and never as a dash, which
// reads as a key with no holder; a dash stays for a caller who may not list
// keys, and every holder read is shown as it is.
func TestGrantHoldersSayWhenMoreKeysExistThanWereRead(t *testing.T) {
	const keys = maxHolderPages*pageSize + 1
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addTenants(f, 1)
		for i := range keys {
			id := fmt.Sprintf("k%011d", i+1)
			f.AddKey(&v1.Key{Id: id, Holder: fmt.Sprintf("holder-%d", i+1)})
			f.AddGrant(id, tenantScope("t000"), v1.Role_ROLE_READER)
		}
	})
	holders, beyond := readHolders(context.Background(), r.m.c.client, "t000")
	if !beyond || len(holders) != maxHolderPages*pageSize {
		t.Fatalf("read %d holders, beyond %v: want %d and more to read", len(holders), beyond, maxHolderPages*pageSize)
	}
	first, last := fmt.Sprintf("k%011d", 1), fmt.Sprintf("k%011d", keys)
	if got := holderCell(holders, beyond, first); got != "holder-1" {
		t.Errorf("a key that was read is shown as %q", got)
	}
	if got := holderCell(holders, beyond, last); got != "more keys than shown" {
		t.Errorf("a key past the pages read is shown as %q, want it said that more keys exist", got)
	}
	if got := holderCell(nil, false, last); got != "-" {
		t.Errorf("a key no list was allowed is shown as %q, want a dash", got)
	}
	if got := holderCell(map[string]string{first: ""}, false, first); got != "-" {
		t.Errorf("a key with an empty holder is shown as %q, want a dash", got)
	}

	few := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addTenants(f, 1)
		f.AddKey(&v1.Key{Id: first, Holder: "ana"})
		f.AddGrant(first, tenantScope("t000"), v1.Role_ROLE_READER)
	})
	holders, beyond = readHolders(context.Background(), few.m.c.client, "t000")
	if beyond || holders[first] != "ana" {
		t.Errorf("a short list read %v, beyond %v", holders, beyond)
	}

	// A page that fails after others were read leaves keys unread: it says
	// more keys exist, as the page limit does.
	broken := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addTenants(f, 1)
		for i := range pageSize + 1 {
			id := fmt.Sprintf("k%011d", i+1)
			f.AddKey(&v1.Key{Id: id, Holder: "h"})
			f.AddGrant(id, tenantScope("t000"), v1.Role_ROLE_READER)
		}
		f.FailAfter(nopacsv1connect.AccessServiceListKeysProcedure, 1, connect.CodeUnavailable, "down")
	})
	holders, beyond = readHolders(context.Background(), broken.m.c.client, "t000")
	if !beyond || len(holders) != pageSize {
		t.Errorf("a second page that failed read %d holders, beyond %v: want %d and beyond", len(holders), beyond, pageSize)
	}
}
