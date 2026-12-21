// SPDX-License-Identifier: Apache-2.0

package record

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

// TestOwnerAliveAuthenticated guards the liveness record: it reads back as
// written and verifies; one whose run, counter, time, installation, tenant
// or stopped mark is changed is refused as unauthenticated, so a running
// record cannot be passed off as a stopped one; one written without the
// mark reads as running; its MAC is no owner record's, nor
// an owner record's its, though both are made with one key; it is never
// written without keys; and a record missing its run or counter is refused as
// not a record.
func TestOwnerAliveAuthenticated(t *testing.T) {
	a := OwnerAlive{Format: Format, Installation: "inst_A", Tenant: "lab1", Run: "run1", Counter: 7, Written: t0}
	good, err := EncodeOwnerAlive(a, testKeys)
	if err != nil {
		t.Fatal(err)
	}
	read, err := DecodeOwnerAlive(bytes.NewReader(good))
	if err != nil {
		t.Fatal(err)
	}
	if read.Run != "run1" || read.Counter != 7 || !read.Written.Equal(t0) || read.Stopped || bytes.Contains(good, []byte("stopped")) ||
		VerifyOwnerAlive(read, testKeys) != nil {
		t.Fatalf("a good record reads %+v", read)
	}
	for name, change := range map[string]func(*OwnerAlive){
		"run":          func(x *OwnerAlive) { x.Run = "run2" },
		"counter":      func(x *OwnerAlive) { x.Counter = 8 },
		"written":      func(x *OwnerAlive) { x.Written = x.Written.Add(time.Second) },
		"installation": func(x *OwnerAlive) { x.Installation = "inst_B" },
		"tenant":       func(x *OwnerAlive) { x.Tenant = "lab2" },
		"stopped":      func(x *OwnerAlive) { x.Stopped = true },
	} {
		x := read
		change(&x)
		if err := VerifyOwnerAlive(x, testKeys); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("%s changed: err = %v, want unauthenticated", name, err)
		}
	}
	owner, err := EncodeOwner(Owner{Format: Format, Installation: "inst_A", Tenant: "lab1", Generation: 1, Written: t0}, testKeys)
	if err != nil {
		t.Fatal(err)
	}
	o, err := DecodeOwner(bytes.NewReader(owner))
	if err != nil {
		t.Fatal(err)
	}
	if x := read; func() error { x.MAC = o.MAC; return VerifyOwnerAlive(x, testKeys) }() == nil {
		t.Error("an owner record's MAC verifies a liveness record")
	}
	if _, err := DecodeOwner(bytes.NewReader(good)); err == nil {
		t.Error("a liveness record reads as an owner record")
	}
	if b, err := EncodeOwnerAlive(a, fakeKeys{}); err == nil {
		t.Errorf("written with no keys: %s", b)
	}
	for name, x := range map[string]OwnerAlive{
		"no run":     {Format: Format, Installation: "inst_A", Tenant: "lab1", Counter: 1, Written: t0},
		"no counter": {Format: Format, Installation: "inst_A", Tenant: "lab1", Run: "run1", Written: t0},
	} {
		if _, err := EncodeOwnerAlive(x, testKeys); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: err = %v, want a format error", name, err)
		}
	}
}
