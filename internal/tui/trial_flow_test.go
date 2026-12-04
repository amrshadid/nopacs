// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// The procedures the trial flow's test spec calls.
const (
	createStorageProc = "/nopacs.v1.StorageService/CreateStorage"
	updateStorageProc = "/nopacs.v1.StorageService/UpdateStorage"
)

// trialProbe records what the test spec's land and reread were asked.
type trialProbe struct {
	landed string
	reread int
}

// storageTrialSpec is a trial spec over directory storages of t000, made for
// the tests of the flow: its test is CreateStorage (or UpdateStorage) with
// validate_only, and a path of "unwritable" makes the write step fail as a
// real root that is not writable would. existing, when set, makes it a
// change of that storage, read with etag.
func storageTrialSpec(p *trialProbe, existing map[string]string, etag string) trialSpec {
	paths := map[string]string{"Path": "directory.path", "Capacity": "capacity_bytes"}
	spec := trialSpec{
		heading: "Add a storage to t000", noun: "storage", topic: topicStorages, types: []string{"directory", "s3"},
		fieldsFor: func(_ *ctx, typ string, prev map[string]string) []formField {
			keep := func(l string) field {
				if v, ok := prev[l]; ok {
					return field{}.set(v)
				}
				return field{}.set(existing[l])
			}
			fs := []formField{{label: "Name", in: keep("Name")}}
			if typ == "directory" {
				fs = append(fs, formField{label: "Path", in: keep("Path")})
			} else {
				fs = append(fs, formField{label: "Bucket", in: keep("Bucket")})
			}
			return append(fs, formField{label: "Capacity", in: keep("Capacity")})
		},
		cmdOf: func(v trialValues, testOnly bool) string {
			cmd := "nopacs storage create t000 " + v.get("Name") + " --type " + v.typ + " --path " + v.get("Path")
			if testOnly {
				cmd += " --test-only"
			}
			return cmd
		},
		test: func(ctx context.Context, cl *client.Client, v trialValues) (trialResult, error) {
			var res *v1.TestStorageResponse
			if existing != nil {
				r, err := cl.Storages.UpdateStorage(ctx, &v1.UpdateStorageRequest{Tenant: "t000", Storage: storageOfValues(v), UpdateMask: maskOf(v, paths), ValidateOnly: true})
				if err != nil {
					return trialResult{}, err
				}
				res = r.GetTest()
			} else {
				r, err := cl.Storages.CreateStorage(ctx, &v1.CreateStorageRequest{Tenant: "t000", Storage: storageOfValues(v), ValidateOnly: true})
				if err != nil {
					return trialResult{}, err
				}
				res = r.GetTest()
			}
			var out trialResult
			for i, s := range res.GetResults() {
				step := trialStep{name: output.StorageTestStep(s.GetStep()), outcome: stepPassed}
				if v.get("Path") == "unwritable" {
					step.outcome = stepSkipped
					if i == 0 {
						step.outcome, step.phrase = stepFailed, "permission denied"
					}
				}
				out.steps = append(out.steps, step)
			}
			out.warnings = []string{"the path is new: it is made on the first write"}
			return out, nil
		},
		save: func(ctx context.Context, cl *client.Client, v trialValues, etag, idemKey string) (string, error) {
			if existing != nil {
				if etag == "stale" {
					return "", fault.New(fault.Aborted, "the storage changed since it was read")
				}
				_, err := cl.Storages.UpdateStorage(ctx, &v1.UpdateStorageRequest{Tenant: "t000", Storage: storageOfValues(v), UpdateMask: maskOf(v, paths), Etag: etag})
				return v.get("Name"), err
			}
			_, err := cl.Storages.CreateStorage(ctx, &v1.CreateStorageRequest{Tenant: "t000", Storage: storageOfValues(v), IdempotencyKey: idemKey})
			return v.get("Name"), err
		},
		land: func(_ *ctx, ref string) tea.Cmd { p.landed = ref; return nil },
		undo: func(ref string) string { return "nopacs storage delete t000 " + ref },
	}
	if existing != nil {
		spec.heading, spec.change, spec.typ, spec.etag = "Change storage "+existing["Name"], true, "directory", etag
		spec.reread = func(*ctx) tea.Cmd { p.reread++; return nil }
	}
	return spec
}

// storageOfValues is the directory storage a trial form's values describe.
func storageOfValues(v trialValues) *v1.Storage {
	return &v1.Storage{Name: v.get("Name"), Type: &v1.Storage_Directory{Directory: &v1.DirectoryStorage{Root: "fast", Path: v.get("Path")}}}
}

// maskOf is the update mask of the fields a trial form changed.
func maskOf(v trialValues, paths map[string]string) *fieldmaskpb.FieldMask {
	m := &fieldmaskpb.FieldMask{}
	for _, l := range v.changed {
		m.Paths = append(m.Paths, paths[l])
	}
	return m
}

// lastCreate is the last CreateStorage request the fake received.
func lastCreate(r *rig) *v1.CreateStorageRequest {
	req, _ := r.fake.LastRequest(createStorageProc).(*v1.CreateStorageRequest)
	return req
}

// TestTrialFlowAddsOnlyAfterATestPassed guards the flow of an add: the form
// shows the command with --test-only, enter tests with validate_only and
// saves nothing, the steps screen offers Add (and not Add anyway) when every
// step passed, the command loses --test-only there, and Add makes the one
// real request with the flow's idempotency key, then lands on the thing with
// a note that ends with its undo.
func TestTrialFlowAddsOnlyAfterATestPassed(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		p := &trialProbe{}
		r := newRig(t, w, h, func(f *fakeserver.Server) { addTenants(f, 1) })
		r.exec(newTrialFlow(r.m.c, storageTrialSpec(p, nil, "")))
		r.expect("Add a storage to t000", "Type", "[directory]", "nothing is saved until")
		r.put("Name", "main2")
		r.put("Path", "p1")
		r.expect("$ nopacs storage create t000 main2 --type directory --path p1 --test-only")
		r.submit()
		r.expect("Every step passed; nothing is saved yet.", "● passed", "write", "compare", "Warnings", "the path is new",
			"> Add", "Change the values", "Cancel", "$ nopacs storage create t000 main2 --type directory --path p1")
		r.refuse("Add anyway", "--test-only")
		if n, req := r.calls("CreateStorage"), lastCreate(r); n != 1 || !req.GetValidateOnly() {
			t.Fatalf("after the test: %d CreateStorage, last validate_only %v", n, req.GetValidateOnly())
		}
		r.key("enter")
		req := lastCreate(r)
		if n := r.calls("CreateStorage"); n != 2 || req.GetValidateOnly() || len(req.GetIdempotencyKey()) != 16 {
			t.Fatalf("after Add: %d CreateStorage, last %v", n, req)
		}
		if p.landed != "main2" {
			t.Errorf("the flow landed on %q, want main2", p.landed)
		}
		r.expect("storage main2 added; undo: nopacs storage delete t000 main2")
	})
}

// TestTrialFlowFailedTestKeepsValuesAndAsks guards a test that failed: the
// steps screen names the step and the server's phrase and offers no Add;
// Change the values goes back with every value kept; Add anyway asks first,
// naming the failed step, and no keeps everything unsaved; yes saves, with
// the same idempotency key as any earlier attempt of the flow.
func TestTrialFlowFailedTestKeepsValuesAndAsks(t *testing.T) {
	p := &trialProbe{}
	r := newRig(t, 100, 30, func(f *fakeserver.Server) { addTenants(f, 1) })
	r.exec(newTrialFlow(r.m.c, storageTrialSpec(p, nil, "")))
	r.put("Name", "slow")
	r.put("Path", "unwritable")
	r.submit()
	r.expect("The step write failed; nothing is saved.", "● failed", "permission denied", "○ skipped", "Add anyway")
	r.refuse("> Add ")
	r.key("enter") // Change the values
	if f := r.formOnTop(); f.valueOf("Name") != "slow" || f.valueOf("Path") != "unwritable" {
		t.Fatalf("the values were not kept: %v", formValues(f))
	}
	r.submit()
	r.key("down", "enter") // Add anyway
	r.expect("The test failed at the step write: permission denied.", "Add the storage anyway?", "[no]")
	r.submit()
	r.expect("nothing saved", "Add anyway")
	if n, req := r.calls("CreateStorage"), lastCreate(r); n != 2 || !req.GetValidateOnly() {
		t.Fatalf("after no: %d CreateStorage, last validate_only %v", n, req.GetValidateOnly())
	}
	r.key("enter")
	r.pick("Save anyway", "yes")
	r.submit()
	if n, req := r.calls("CreateStorage"), lastCreate(r); n != 3 || req.GetValidateOnly() || req.GetStorage().GetDirectory().GetPath() != "unwritable" {
		t.Fatalf("after yes: %d CreateStorage, last %v", n, req)
	}
	if p.landed != "slow" {
		t.Errorf("the flow landed on %q", p.landed)
	}
}

// TestTrialFlowEscSavesNothing guards that leaving the flow anywhere saves
// nothing: esc on the form, esc on the steps (back to the form), and Cancel;
// the fake saw only validate-only requests.
func TestTrialFlowEscSavesNothing(t *testing.T) {
	p := &trialProbe{}
	r := newRig(t, 80, 24, func(f *fakeserver.Server) { addTenants(f, 1) })
	r.exec(newTrialFlow(r.m.c, storageTrialSpec(p, nil, "")))
	r.put("Name", "x")
	r.put("Path", "p")
	r.submit()
	r.key("esc")
	r.expect("Add a storage to t000", "Name")
	r.submit()
	r.key("down", "down", "enter") // Cancel, after Add and Change the values
	if _, ok := r.m.top().(menuScreen); !ok {
		t.Fatalf("Cancel left %T on top", r.m.top())
	}
	r.exec(newTrialFlow(r.m.c, storageTrialSpec(p, nil, "")))
	r.key("esc")
	if n, req := r.calls("CreateStorage"), lastCreate(r); n != 2 || !req.GetValidateOnly() {
		t.Fatalf("%d CreateStorage, last validate_only %v: something was saved", n, req.GetValidateOnly())
	}
	if p.landed != "" {
		t.Errorf("the flow landed on %q though nothing was saved", p.landed)
	}
}

// TestTrialFlowChangeSendsTheEtagAndTheChangedFields guards a change: the
// values are preset from the thing, nothing changed is refused before any
// call, the test and the save name in the update mask only the field that
// changed, the save sends the etag the thing was read with, and a save
// refused because the thing changed meanwhile says so and offers to read it
// again.
func TestTrialFlowChangeSendsTheEtagAndTheChangedFields(t *testing.T) {
	p := &trialProbe{}
	r := newRig(t, 100, 30, func(f *fakeserver.Server) { addTenants(f, 1) })
	if _, err := r.m.c.client.Storages.CreateStorage(context.Background(), &v1.CreateStorageRequest{Tenant: "t000",
		Storage: &v1.Storage{Name: "main", Type: &v1.Storage_Directory{Directory: &v1.DirectoryStorage{Root: "fast", Path: "a"}}}}); err != nil {
		t.Fatal(err)
	}
	existing := map[string]string{"Name": "main", "Path": "a"}
	r.exec(newTrialFlow(r.m.c, storageTrialSpec(p, existing, "e1")))
	r.expect("Change storage main", "Change the values, then enter tests the change")
	r.submit()
	r.expect("nothing changed")
	if n := r.calls("UpdateStorage"); n != 0 {
		t.Fatalf("%d UpdateStorage with nothing changed", n)
	}
	r.focus("Path")
	r.key("ctrl+u")
	r.typeText("b")
	r.submit()
	r.expect("Save the change")
	r.key("enter")
	req, _ := r.fake.LastRequest(updateStorageProc).(*v1.UpdateStorageRequest)
	if n := r.calls("UpdateStorage"); n != 2 || req.GetValidateOnly() || req.GetEtag() != "e1" || !slices.Equal(req.GetUpdateMask().GetPaths(), []string{"directory.path"}) {
		t.Fatalf("the change sent %d UpdateStorage, last %v", n, req)
	}

	r.exec(newTrialFlow(r.m.c, storageTrialSpec(p, existing, "stale")))
	r.focus("Path")
	r.key("ctrl+u")
	r.typeText("c")
	r.submit()
	r.key("enter")
	r.expect("changed since you opened it", "Read it again")
	r.refuse("Save the change")
	r.key("enter")
	if p.reread != 1 {
		t.Errorf("Read it again read it %d times", p.reread)
	}
}

// TestTrialFlowTypeChangeKeepsWhatApplies guards a change of type on the
// form: the type's own fields replace the other's, and a value typed in a
// field both types have is kept.
func TestTrialFlowTypeChangeKeepsWhatApplies(t *testing.T) {
	r := newRig(t, 80, 24, func(f *fakeserver.Server) { addTenants(f, 1) })
	r.exec(newTrialFlow(r.m.c, storageTrialSpec(&trialProbe{}, nil, "")))
	r.put("Name", "kept")
	r.pick("Type", "s3")
	f := r.formOnTop()
	if f.index("Bucket") < 0 || f.index("Path") >= 0 || f.valueOf("Name") != "kept" {
		t.Fatalf("after s3 the fields are %v", formValues(f))
	}
}
