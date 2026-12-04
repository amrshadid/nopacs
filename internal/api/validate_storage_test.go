// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/master"
)

// storageSteps writes a storage test's steps as STEP=OUTCOME[/FAULT],
// space-separated, for an assertion that reads as the answer does.
func storageSteps(res *v1.TestStorageResponse) string {
	var out []string
	for _, r := range res.GetResults() {
		s := strings.TrimPrefix(r.GetStep().String(), "STORAGE_TEST_STEP_") + "=" + strings.TrimPrefix(r.GetOutcome().String(), "STORAGE_TEST_OUTCOME_")
		if r.GetFault() != v1.StorageFault_STORAGE_FAULT_UNSPECIFIED {
			s += "/" + strings.TrimPrefix(r.GetFault().String(), "STORAGE_FAULT_")
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

// TestCreateStorageValidateOnly guards CreateStorage with validate_only: on a
// directory that can be written every step passes and is answered, the
// entry says validate_only and passed, and nothing is saved (no storage is
// listed, and the directory made for the test is gone, so the add itself
// then succeeds on the same path); a directory that cannot be written is
// answered as a failed write, not an error, and is left as empty as it
// was; a name the tenant holds is refused as the add refuses it, by the
// store's own check; an operator and a masked admin are refused as for the
// add.
func TestCreateStorageValidateOnly(t *testing.T) {
	f := newPlaceFixture(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	mustCall[*v1.CreateStorageResponse](t, "add", createStorage("lab1", dirStorage("held", "fast", "held"))(f.as(f.lab1Admin)))
	validate := func(name, path string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.storages.CreateStorage, &v1.CreateStorageRequest{Tenant: "lab1", Storage: dirStorage(name, "fast", path), ValidateOnly: true})
		}
	}
	readOnly := filepath.Join(f.root, "lab1", "ro")
	if err := os.MkdirAll(readOnly, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(readOnly, 0o500); err != nil { //nolint:gosec // G302: a directory the server may enter and not write.
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(readOnly, 0o700) }) //nolint:gosec // G302: a directory needs its execute bit to be entered.
	f.run(t, []tcase{
		{name: "operator", as: f.lab1Operator, call: validate("main", "mri"), code: connect.CodePermissionDenied},
		{name: "masked admin", as: masked, call: validate("main", "mri"), code: connect.CodePermissionDenied, audit: maskedRefusal()},
		{name: "a name held", as: f.lab1Admin, call: validate("held", "other"), code: connect.CodeAlreadyExists, msg: "held"},
		{name: "good", as: f.lab1Admin, call: validate("main", "mri"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"validate_only": "true", "passed": "true", "type": "directory"}},
			check: func(t *testing.T, o outcome) {
				res := o.res.(*v1.CreateStorageResponse)
				if want := "WRITE=PASSED READ=PASSED COMPARE=PASSED REMOVE=PASSED"; !res.GetTest().GetPassed() || storageSteps(res.GetTest()) != want {
					t.Errorf("steps %q", storageSteps(res.GetTest()))
				}
				if res.GetStorage().GetName() != "main" || res.GetStorage().GetCreateTime() != nil {
					t.Errorf("answered %v", res.GetStorage())
				}
				if _, err := os.Lstat(filepath.Join(f.root, "lab1", "mri")); !os.IsNotExist(err) {
					t.Errorf("the directory made for the test is still there: %v", err)
				}
			}},
		{name: "not saved", as: f.lab1Admin, call: func(c clients) outcome {
			return call(c.storages.GetStorage, &v1.GetStorageRequest{Tenant: "lab1", Name: "main"})
		}, code: connect.CodeNotFound},
	})
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		f.run(t, []tcase{{name: "a directory that cannot be written", as: f.lab1Admin, call: validate("ro", "ro"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"validate_only": "true", "passed": "false"}},
			check: func(t *testing.T, o outcome) {
				res := o.res.(*v1.CreateStorageResponse)
				if got := storageSteps(res.GetTest()); res.GetTest().GetPassed() || !strings.HasPrefix(got, "WRITE=FAILED/") || !strings.HasSuffix(got, "READ=SKIPPED COMPARE=SKIPPED REMOVE=SKIPPED") {
					t.Errorf("steps %q", got)
				}
				if names, err := os.ReadDir(readOnly); err != nil || len(names) != 0 {
					t.Errorf("the directory holds %v (%v)", names, err)
				}
			}}})
	}
	// The add itself on the path the test used: the directory is absent
	// again, so it is not refused as not empty.
	mustCall[*v1.CreateStorageResponse](t, "add after the test", createStorage("lab1", dirStorage("main", "fast", "mri"))(f.as(f.lab1Admin)))
}

// TestDirectoryStorageTestHasADeadline guards the bound on a directory
// storage's test made for validate_only, which holds the lock of the
// installation's places until the directory made for it is removed: past
// its deadline the test stops at the driver's next check and is answered
// as not passed, the directory made for it is removed all the same, and
// the lock is free again. Unbounded, a root on a network mount that stops
// answering would stall every change of a place in the installation.
func TestDirectoryStorageTestHasADeadline(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	api.SetDirectoryProbeTimeout(f.handlers, time.Nanosecond)
	o := call(f.as(f.lab1Admin).storages.CreateStorage, &v1.CreateStorageRequest{Tenant: "lab1", Storage: dirStorage("main", "fast", "mri"), ValidateOnly: true})
	if o.err != nil {
		t.Fatal(o.err)
	}
	res := o.res.(*v1.CreateStorageResponse)
	if got := storageSteps(res.GetTest()); res.GetTest().GetPassed() || !strings.HasPrefix(got, "WRITE=FAILED") {
		t.Errorf("a test past its deadline is answered %q, passed %v", got, res.GetTest().GetPassed())
	}
	if _, err := os.Lstat(filepath.Join(f.root, "lab1", "mri")); !os.IsNotExist(err) {
		t.Errorf("the directory made for the test is still there: %v", err)
	}
	mustCall[*v1.CreateStorageResponse](t, "add after the test", createStorage("lab1", dirStorage("main", "fast", "mri"))(f.as(f.lab1Admin)))
}

// TestUpdateStorageValidateOnly guards UpdateStorage with validate_only: a move
// of a directory storage is tested at its new place and answered, the
// storage stays where it was, and the directory made for the test is
// removed; a change the store refuses (into another storage's directory)
// is refused as the change is.
func TestUpdateStorageValidateOnly(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	mustCall[*v1.CreateStorageResponse](t, "add a", createStorage("lab1", dirStorage("a", "fast", "mri"))(f.as(f.lab1Admin)))
	mustCall[*v1.CreateStorageResponse](t, "add b", createStorage("lab1", dirStorage("b", "fast", "ct"))(f.as(f.lab1Admin)))
	set := func(name, path string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.storages.UpdateStorage, &v1.UpdateStorageRequest{Tenant: "lab1", Storage: dirStorage(name, "fast", path),
				UpdateMask: mask("directory.path"), ValidateOnly: true})
		}
	}
	f.run(t, []tcase{
		{name: "into b", as: f.lab1Admin, call: set("a", "ct/sub"), code: connect.CodeFailedPrecondition, msg: "storage b"},
		{name: "a move", as: f.lab1Admin, call: set("a", "pet"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"validate_only": "true", "passed": "true"}},
			check: func(t *testing.T, o outcome) {
				res := o.res.(*v1.UpdateStorageResponse)
				if !res.GetTest().GetPassed() || res.GetStorage().GetDirectory().GetPath() != "pet" {
					t.Errorf("answered %v, steps %q", res.GetStorage(), storageSteps(res.GetTest()))
				}
				if _, err := os.Lstat(filepath.Join(f.root, "lab1", "pet")); !os.IsNotExist(err) {
					t.Errorf("the directory made for the test is still there: %v", err)
				}
			}},
		{name: "unchanged", as: f.lab1Admin, call: func(c clients) outcome {
			return call(c.storages.GetStorage, &v1.GetStorageRequest{Tenant: "lab1", Name: "a"})
		}, check: func(t *testing.T, o outcome) {
			if got := o.res.(*v1.GetStorageResponse).GetStorage().GetDirectory().GetPath(); got != "mri" {
				t.Errorf("the storage moved to %q", got)
			}
		}},
	})
}
