// SPDX-License-Identifier: Apache-2.0

package keyrotate

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/sealedplace"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// spoil seals the tenant's values of the kinds again under a key file of
// another installation, which is how an import once left them.
func (r *rig) spoil(st tenantStore, kinds ...master.SealedKind) {
	r.t.Helper()
	_, foreign, err := secret.NewTransferKey()
	r.ok("another key", err)
	_, err = st.(master.SealedStore).ResealValues(r.ctx, func(v master.SealedValue) ([]byte, error) {
		if !slices.Contains(kinds, v.Kind) {
			return nil, nil
		}
		return foreign.Seal("another place", []byte(marker))
	}, r.audit())
	r.ok("spoiling values", err)
}

// refusal runs Rotate, which must refuse and change nothing, and returns what
// it says: its error, and the report a person is shown with it.
func (r *rig) refusal() (string, Report) {
	r.t.Helper()
	before := r.snapshot()
	res, err := Rotate(r.ctx, r.cfg)
	if fault.KindOf(err) != fault.Precondition {
		r.t.Fatalf("Rotate: %v, want it refused", err)
	}
	after := r.snapshot()
	for k, v := range before {
		if after[k] != v {
			r.t.Errorf("a refused rotation changed %s", k)
		}
	}
	if strings.Contains(fault.Message(err), "\n") {
		r.t.Errorf("the refusal is more than a line: %q", fault.Message(err))
	}
	return fault.Message(err), res.After
}

// remedy is what a person does about one kind of value, as the server's
// handlers do it through the port.
type remedy struct {
	kind master.SealedKind
	do   func(r *rig, st tenantStore, id string, keys *secret.Keys) error
}

// givenAgain are the remedies that give a value again or let the server end
// what holds it.
var givenAgain = []remedy{
	{master.SealedStorageSecret, func(r *rig, st tenantStore, id string, keys *secret.Keys) error {
		sealed, err := place.SealSecret(keys, id, "bucket", marker+"s3")
		r.ok("sealing", err)
		_, err = st.UpdateStorage(r.ctx, tenant.Storage{Name: "bucket", Type: tenant.StorageS3, S3: tenant.S3Storage{AccessKeyID: "AKIDEXAMPLE", SealedSecret: sealed}},
			[]tenant.StorageField{tenant.FieldS3AccessKeyID, tenant.FieldS3SecretKey}, instant.Add(time.Second), r.audit(), nil)
		return err
	}},
	{master.SealedSenderCredential, func(r *rig, st tenantStore, id string, keys *secret.Keys) error {
		sealed, err := place.SealCredential(keys, id, "web", marker+"sender")
		r.ok("sealing", err)
		_, err = st.UpdateSender(r.ctx, tenant.Sender{Name: "web", Type: tenant.SenderSTOW, STOW: tenant.STOWSender{SealedCredential: sealed}},
			[]tenant.SenderField{tenant.FieldSTOWCredential}, instant.Add(time.Second), r.audit(), nil)
		return err
	}},
	{master.SealedNodeCredential, func(r *rig, st tenantStore, id string, keys *secret.Keys) error {
		sealed, err := place.SealNodeCredential(keys, id, "cloud", marker+"node")
		r.ok("sealing", err)
		_, err = st.SetNode(r.ctx, tenant.Node{Name: "cloud", Type: tenant.NodeDICOMweb, Web: tenant.WebNode{SealedCredential: sealed}},
			[]tenant.NodeField{tenant.FieldNodeCredential}, instant.Add(time.Second), r.audit(), nil)
		return err
	}},
	{master.SealedWebhookCredential, func(r *rig, st tenantStore, id string, keys *secret.Keys) error {
		sealed, err := place.SealWebhookCredential(keys, id, "fhir", marker+"fhir")
		r.ok("sealing", err)
		_, err = st.SetWebhook(r.ctx, tenant.WebhookChange{Name: "fhir", Fields: []tenant.WebhookField{tenant.WebhookFieldCredential}, SealedCredential: sealed,
			Now: instant.Add(time.Second)}, r.audit(), nil)
		return err
	}},
	{master.SealedWebhookSecret, func(r *rig, st tenantStore, id string, keys *secret.Keys) error {
		_, err := st.RotateWebhookSecret(r.ctx, tenant.WebhookRotation{Name: "fhir", Version: 2, Sealed: r.webhookSecret(keys, id, "fhir", 2),
			Now: instant.Add(time.Second)}, r.audit(), nil)
		return err
	}},
	{master.SealedRetrieveSelection, func(r *rig, st tenantStore, _ string, _ *secret.Keys) error {
		_, err := st.CancelJob(r.ctx, "job-1", instant.Add(time.Second), r.audit(), nil)
		return err
	}},
	{master.SealedCommitmentRequest, func(r *rig, st tenantStore, _ string, _ *secret.Keys) error {
		_, err := st.DecideCommitments(r.ctx, "scanner", "c1", false, true, instant.Add(2*time.Hour))
		r.ok("deciding the commitment", err)
		_, err = st.EndCommitment(r.ctx, tenant.CommitmentEnd{ID: "c1", State: tenant.CommitmentUndelivered, Reason: "the request's sealed copy could not be opened",
			Now: instant.Add(2 * time.Hour)}, r.audit())
		return err
	}},
	{master.SealedWorklistStep, func(r *rig, st tenantStore, id string, keys *secret.Keys) error {
		for i, step := range []string{"st00000", "st00001"} {
			sealed, err := place.SealWorklistStep(keys, id, step, []byte(marker+step))
			r.ok("sealing", err)
			if _, err := st.UpdateWorklistStep(r.ctx, tenant.WorklistStepChange{Step: tenant.WorklistStep{ID: step, Modality: "MR", StartDate: "20261201",
				StartTime: "093000", JoinKey: strings.Repeat("a", 63) + string(rune('0'+i)), JoinKeyAsReceived: strings.Repeat("b", 63) + string(rune('0'+i)),
				Sealed: sealed, RemoveAt: instant.Add(time.Hour)}, Now: instant.Add(time.Second)}, r.audit(), nil); err != nil {
				return err
			}
		}
		return nil
	}},
}

// removed are the remedies that remove what holds the value.
var removed = []remedy{
	{master.SealedSenderCredential, func(r *rig, st tenantStore, _ string, _ *secret.Keys) error {
		_, _, err := st.DeleteSender(r.ctx, "web", false, instant.Add(time.Second), r.audit(), nil)
		return err
	}},
	{master.SealedNodeCredential, func(r *rig, st tenantStore, _ string, _ *secret.Keys) error {
		_, canceled := st.CancelJob(r.ctx, "job-1", instant.Add(time.Second), r.audit(), nil)
		_, err := st.RemoveNode(r.ctx, "cloud", r.audit(), nil)
		return errors.Join(canceled, err)
	}},
	{master.SealedWebhookCredential, func(r *rig, st tenantStore, _ string, _ *secret.Keys) error {
		_, err := st.RemoveWebhook(r.ctx, "fhir", r.audit(), nil)
		return err
	}},
	{master.SealedWebhookSecret, func(*rig, tenantStore, string, *secret.Keys) error { return nil }}, // Removed with the webhook above.
	{master.SealedWorklistStep, func(r *rig, st tenantStore, _ string, _ *secret.Keys) error {
		for _, step := range []string{"st00000", "st00001"} {
			if _, err := st.SetWorklistStepStatus(r.ctx, tenant.WorklistStatusChange{ID: step, Status: tenant.WorklistCanceled,
				RemoveAt: instant.Add(time.Hour), Now: instant.Add(time.Second)}, r.audit(), nil); err != nil {
				return err
			}
		}
		_, err := st.RemoveWorklistSteps(r.ctx, instant.Add(2*time.Hour), 10)
		return err
	}},
}

// TestAValueThatDoesNotOpenBlocksNoRotationForGood guards an installation
// that holds values of another one's key file, as an import of an earlier
// version left them: a rotation is refused naming the tenant, each place and
// what to do about it; doing that, each way the refusal names, lets the next
// rotation through.
func TestAValueThatDoesNotOpenBlocksNoRotationForGood(t *testing.T) {
	for _, way := range []struct {
		name     string
		remedies []remedy
	}{{"given again", givenAgain}, {"removed", removed}} {
		t.Run(way.name, func(t *testing.T) {
			backends(t, func(t *testing.T, postgres bool) {
				r := newRig(t, postgres, "lab", "ward")
				keys, id := r.keys(), r.tenants["ward"].ID
				var kinds []master.SealedKind
				for _, m := range way.remedies {
					kinds = append(kinds, m.kind)
				}
				r.withStore(keys, id, func(st tenantStore) { r.spoil(st, kinds...) })
				said, rep := r.refusal()
				steps := strings.Join(rep.WhatToDo(), "\n")
				r.noSecret("the refusal", said+steps)
				for _, k := range kinds {
					if want := "tenant ward: " + sealedplace.Name(k, nil); !strings.Contains(said, want) {
						t.Errorf("the refusal does not name %q: %s", want, said)
					}
					if !strings.Contains(steps, remedies[k]) {
						t.Errorf("the refusal does not say what to do about %s: %s", k, steps)
					}
				}
				r.withStore(keys, id, func(st tenantStore) {
					for _, m := range way.remedies {
						if err := m.do(r, st, id, keys); err != nil {
							t.Fatalf("%s: %v", m.kind, err)
						}
					}
				})
				res := mustRotate(r)
				wantVersions(t, res.After, 2)
			})
		})
	}
}

// TestAValueThatDoesNotOpenInAReadOnlyTenant guards a tenant that takes no
// change, moved or fenced, and holds a value that does not open: what to do
// begins with that tenant, since every remedy is refused in it; taken back
// and the value given again, or unregistered, it holds no rotation up.
func TestAValueThatDoesNotOpenInAReadOnlyTenant(t *testing.T) {
	for state, unregister := range map[master.TenantState]bool{master.StateMoved: false, master.StateFenced: true} {
		t.Run(string(state), func(t *testing.T) {
			backends(t, func(t *testing.T, postgres bool) {
				r := newRig(t, postgres, "lab", "ward")
				keys, id := r.keys(), r.tenants["ward"].ID
				r.withStore(keys, id, func(st tenantStore) { r.spoil(st, master.SealedSenderCredential) })
				r.ok("making it read only", r.cfg.Master.SetTenantState(r.ctx, id, state, "a test", r.audit(), master.LocalOperator()))
				_, rep := r.refusal()
				steps := rep.WhatToDo()
				first := slices.IndexFunc(steps, func(s string) bool { return strings.Contains(s, "nopacs tenant reclaim ward") })
				remove := slices.IndexFunc(steps, func(s string) bool { return strings.Contains(s, "nopacs tenant delete ward --yes") })
				then := slices.IndexFunc(steps, func(s string) bool { return strings.Contains(s, remedies[master.SealedSenderCredential]) })
				if first < 0 || remove < 0 || then < first || then < remove {
					t.Fatalf("what to do does not begin with the tenant that is read only:\n%s", strings.Join(steps, "\n"))
				}
				if strings.Contains(strings.Join(steps, "\n"), "tenant lab") {
					t.Error("a tenant that takes changes is named as read only")
				}
				if unregister {
					r.ok("unregistering it", r.cfg.Master.DeleteTenant(r.ctx, id, r.audit(), master.LocalOperator()))
					delete(r.tenants, "ward")
				} else {
					r.ok("taking it back", r.cfg.Master.SetTenantState(r.ctx, id, master.StateReady, "", r.audit(), master.LocalOperator()))
					r.withStore(keys, id, func(st tenantStore) {
						r.ok("giving the credential again", givenAgain[1].do(r, st, id, keys))
					})
				}
				wantVersions(t, mustRotate(r).After, 2)
				r.opensAll()
			})
		})
	}
}

// TestEveryKindHasARemedy guards the list of what a person does about a value
// that does not open: a kind added without a line would be refused with no
// way out named, and one without a test, with a way nobody tried. Two kinds
// nothing gives again say so.
func TestEveryKindHasARemedy(t *testing.T) {
	for _, k := range sealedplace.Kinds() {
		if !strings.HasPrefix(remedies[k], sealedplace.Name(k, nil)[:len(sealedplace.Name(k, nil))-1]+": ") {
			t.Errorf("the kind %s has no remedy that begins with its name: %q", k, remedies[k])
		}
		// The backup bucket's is the master's: TestABackupSecretThatDoesNotOpen.
		tried := k == master.SealedBackupSecret || slices.ContainsFunc(givenAgain, func(m remedy) bool { return m.kind == k })
		if !tried && !strings.Contains(remedies[k], "nothing gives it again") {
			t.Errorf("the remedy of %s is tried by no test", k)
		}
	}
}

// TestABackupSecretThatDoesNotOpen guards the way out of a backup bucket's
// secret of another key file: the rotation is refused naming the
// installation's value and what to do, and giving the secret again, or
// removing the bucket, lets the next one through.
func TestABackupSecretThatDoesNotOpen(t *testing.T) {
	for name, do := range map[string]func(r *rig) error{
		"given again": func(r *rig) error {
			sealed, err := place.SealBackupSecret(r.keys(), marker+"backup")
			r.ok("sealing", err)
			b, err := r.cfg.Master.BackupBucket(r.ctx)
			r.ok("reading the bucket", err)
			b.SealedSecret = sealed
			return r.cfg.Master.SetBackupBucket(r.ctx, b, r.audit(), master.LocalOperator())
		},
		"removed": func(r *rig) error { return r.cfg.Master.DeleteBackupBucket(r.ctx, r.audit(), master.LocalOperator()) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, false)
			_, foreign, err := secret.NewTransferKey()
			r.ok("another key", err)
			_, err = r.cfg.Master.(master.SealedStore).ResealValues(r.ctx, func(v master.SealedValue) ([]byte, error) {
				if v.Kind != master.SealedBackupSecret {
					return nil, nil
				}
				return foreign.Seal("another place", []byte(marker))
			}, r.audit())
			r.ok("spoiling the value", err)
			said, rep := r.refusal()
			if !strings.Contains(said, sealedplace.Name(master.SealedBackupSecret, nil)) || !slices.ContainsFunc(rep.WhatToDo(), func(s string) bool {
				return strings.Contains(s, remedies[master.SealedBackupSecret])
			}) {
				t.Errorf("the refusal says %q and %v", said, rep.WhatToDo())
			}
			r.noSecret("the refusal", said)
			r.ok("the remedy", do(r))
			wantVersions(t, mustRotate(r).After, 2)
		})
	}
}
