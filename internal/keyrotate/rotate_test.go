// SPDX-License-Identifier: Apache-2.0

package keyrotate

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/auditseal"
	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/sealedplace"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// masterValues and tenantValues are how many values the rig's master and
// each of its tenants hold: two rows of worklist steps, three secrets and
// one of every other kind in a tenant; the key check, the secrets of the
// webhook and of the backup bucket, and an address for each tenant in the
// master.
const (
	masterValues = 3
	tenantValues = 12
)

// mustRotate rotates and fails on an error.
func mustRotate(r *rig) Result {
	r.t.Helper()
	res, err := Rotate(r.ctx, r.cfg)
	r.ok("Rotate", err)
	return res
}

// wantVersions fails unless every database of rep holds values under
// version alone.
func wantVersions(t *testing.T, rep Report, version uint32) {
	t.Helper()
	for _, d := range rep.Databases {
		if d.Left != "" || len(d.Values) != 1 || d.Values[version] == 0 {
			t.Errorf("database %q: %s; want every value under version %d", d.Tenant, d.Text(), version)
		}
	}
	if len(rep.Unopened) > 0 {
		t.Errorf("values that do not open: %v", rep.Unopened)
	}
}

// TestRotate guards the whole of a rotation on both databases: the key file
// holds its old lines byte for byte and one new version; every value of the
// master and of each tenant is under it, counted as many as there are; each
// opens as it was sealed, read as the server reads it; a second rotation
// does the same once more; and the audit logs say the versions and counts,
// the master's whole and each tenant's its own, with no secret.
func TestRotate(t *testing.T) {
	backends(t, func(t *testing.T, postgres bool) {
		r := newRig(t, postgres, "lab", "ward")
		before, err := os.ReadFile(r.cfg.KeyFile)
		r.ok("reading the key file", err)
		rep, err := Status(r.ctx, r.cfg)
		r.ok("Status", err)
		wantVersions(t, rep, 1)
		res := mustRotate(r)
		total := int64(masterValues + 2 + 2*tenantValues)
		if !res.Added || res.Version != 2 || res.Resealed != total {
			t.Fatalf("added %v, version %d, %d values; want version 2 added and %d values", res.Added, res.Version, res.Resealed, total)
		}
		wantVersions(t, res.After, 2)
		after, err := os.ReadFile(r.cfg.KeyFile)
		r.ok("reading the key file", err)
		if !bytes.HasPrefix(after, before) || len(after) == len(before) {
			t.Error("the key file does not hold its old lines first, as they were")
		}
		r.opensAll()
		if res = mustRotate(r); !res.Added || res.Version != 3 || res.Resealed != total {
			t.Errorf("a second rotation: added %v, version %d, %d values", res.Added, res.Version, res.Resealed)
		}
		r.opensAll()

		log := r.entries(r.cfg.Master)
		if len(log) != 8 {
			t.Fatalf("the master's log holds %d entries of two rotations, want 4 each", len(log))
		}
		if d := log[0].Details; d["from_version"] != "1" || d["to_version"] != "2" {
			t.Errorf("the first entry says %v, want from version 1 to 2", d)
		}
		if d := log[3].Details; d["to_version"] != "2" || d[master.DetailResealed] != fmt.Sprint(total) || d["values_older"] != "0" || d["tenants_left"] != "0" {
			t.Errorf("the last entry says %v", d)
		}
		for _, e := range log {
			r.noSecret("the master's log", fmt.Sprintf("%+v", e))
		}
		r.withStore(r.keys(), r.tenants["lab"].ID, func(st tenantStore) {
			own := r.entries(st)
			if len(own) != 2 || own[0].Details[master.DetailResealed] != fmt.Sprint(tenantValues) {
				t.Errorf("the tenant's log says %+v, want one entry a rotation with its count", own)
			}
			for _, e := range own {
				r.noSecret("the tenant's log", fmt.Sprintf("%+v", e))
			}
		})
	})
}

// TestEveryKindIsSealedByTheRig guards the rig the other tests stand on: it
// holds a value of every kind this package knows, so a kind added without
// one is not rotated unseen.
func TestEveryKindIsSealedByTheRig(t *testing.T) {
	r := newRig(t, false, "lab")
	seen := map[master.SealedKind]bool{}
	note := func(v master.SealedValue) error { seen[v.Kind] = true; return nil }
	r.ok("the master's values", r.cfg.Master.(master.SealedStore).SealedValues(r.ctx, note))
	r.withStore(r.keys(), r.tenants["lab"].ID, func(st tenantStore) {
		r.ok("the tenant's values", st.(master.SealedStore).SealedValues(r.ctx, note))
	})
	for _, k := range sealedplace.Kinds() {
		if !seen[k] {
			t.Errorf("no value of the kind %s", k)
		}
	}
}

// TestRotateFinishesAStoppedOne guards a rotation stopped right after the
// key file got its version: rotating again seals every value under it and
// adds no version.
func TestRotateFinishesAStoppedOne(t *testing.T) {
	r := newRig(t, false, "lab")
	_, err := secret.AddKeyVersion(r.cfg.KeyFile)
	r.ok("AddKeyVersion", err)
	r.opensAll()
	res := mustRotate(r)
	if res.Added || res.Version != 2 || len(res.After.Versions) != 2 {
		t.Fatalf("added %v, version %d of %v; want version 2 finished", res.Added, res.Version, res.After.Versions)
	}
	wantVersions(t, res.After, 2)
	r.opensAll()
}

// TestRotateSyncsTheKeyFileBeforeItFinishes guards a rotation stopped between
// the rename of the key file and its sync: the next one flushes the
// directory before it seals anything under the version, and seals nothing
// when that fails.
func TestRotateSyncsTheKeyFileBeforeItFinishes(t *testing.T) {
	r := newRig(t, false, "lab")
	_, err := secret.AddKeyVersion(r.cfg.KeyFile)
	r.ok("AddKeyVersion", err)
	before := r.snapshot()
	cfg := r.cfg
	synced := ""
	cfg.seams.syncKeyFile = func(path string) error {
		synced = path
		return errors.New("a disk error")
	}
	if _, err := Rotate(r.ctx, cfg); err == nil {
		t.Error("a rotation went on though the key file could not be synced")
	}
	if synced != r.cfg.KeyFile {
		t.Errorf("synced %q, want the key file", synced)
	}
	if !reflect.DeepEqual(before, r.snapshot()) {
		t.Error("values were sealed under a version a power loss may take back")
	}
}

// TestResealComparesWhatItMade guards the last look at a value before it
// replaces the old one: one that does not open, or opens to something else,
// is not stored, in the tenant it is in or in the master, and the old one
// stays.
func TestResealComparesWhatItMade(t *testing.T) {
	for name, sealed := range map[string]func(*secret.Keys, string, []byte, []byte) []byte{
		"does not open": func(_ *secret.Keys, _ string, _, again []byte) []byte { return again[:len(again)-1] },
		"opens to something else": func(k *secret.Keys, under string, plain, _ []byte) []byte {
			b, err := k.Seal(under, append([]byte("x"), plain...))
			if err != nil {
				t.Error(err)
			}
			return b
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, false, "lab")
			before := r.snapshot()
			cfg := r.cfg
			cfg.seams.sealed = sealed
			if _, err := Rotate(r.ctx, cfg); err == nil || !strings.Contains(fault.Message(err), "does not open as it was") {
				t.Errorf("Rotate: %v, want it stopped at the first value", err)
			}
			after := r.snapshot()
			delete(before, "key-file")
			delete(after, "key-file")
			if !reflect.DeepEqual(before, after) {
				t.Error("a value that does not open as it was took the old one's place")
			}
			r.opensAll()
			wantVersions(t, mustRotate(r).After, 2)
		})
	}
}

// TestRotateRefusesAValueThatDoesNotOpen guards the check before anything
// starts: one value no version opens stops the rotation, which names the
// value's place and not its bytes, and leaves the key file and every value
// as they were.
func TestRotateRefusesAValueThatDoesNotOpen(t *testing.T) {
	backends(t, func(t *testing.T, postgres bool) {
		r := newRig(t, postgres, "lab", "ward")
		keys, id := r.keys(), r.tenants["ward"].ID
		sealed, err := place.SealCredential(keys, id, "another", marker+"moved")
		r.ok("sealing under another row's context", err)
		r.withStore(keys, id, func(st tenantStore) {
			_, err := st.CreateSender(r.ctx, tenant.Sender{Name: "moved", Type: tenant.SenderSTOW, STOW: tenant.STOWSender{
				URL: "https://pacs.example/dicom-web", Authentication: tenant.StowAuthBearer, SealedCredential: sealed}}, instant, r.audit(), nil)
			r.ok("making a sender", err)
		})
		before := r.snapshot()
		_, err = Rotate(r.ctx, r.cfg)
		if fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "tenant ward: sender credential moved") {
			t.Fatalf("Rotate: %v, want a refusal naming the sender", err)
		}
		r.noSecret("the refusal", err.Error())
		if after := r.snapshot(); !reflect.DeepEqual(before, after) {
			t.Error("a refused rotation changed the key file or a value")
		}
		if n := len(r.entries(r.cfg.Master)); n != 0 {
			t.Errorf("a refused rotation wrote %d entries", n)
		}
	})
}

// TestRotateLeavesATenantThatDoesNotAnswer guards a tenant whose database is
// gone: it is named and left with no file made in its place, the others are
// sealed again; another rotation then adds no version, since what it left
// cannot be told; and once the database is back, rotating finishes it.
func TestRotateLeavesATenantThatDoesNotAnswer(t *testing.T) {
	r := newRig(t, false, "lab", "ward")
	path, err := driver.SQLiteTenants{DataDir: r.cfg.DataDir}.Path("lab")
	r.ok("the tenant's file", err)
	r.ok("taking the file away", os.Rename(path, path+".away"))
	res := mustRotate(r)
	if left := res.After.Left(); !slices.Equal(left, []string{"lab"}) || res.Version != 2 {
		t.Fatalf("left %v at version %d, want lab at 2", left, res.Version)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("a database was made in place of the missing one")
	}
	log := r.entries(r.cfg.Master)
	if last := log[len(log)-1]; last.Outcome != master.OutcomeFailed || last.Details["tenants_left"] != "1" {
		t.Errorf("the last entry: %s %v", last.Outcome, last.Details)
	}
	r.opensAll("lab")
	if _, err := Rotate(r.ctx, r.cfg); fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "lab") {
		t.Errorf("rotating again without it: %v, want a refusal naming lab", err)
	}
	if n := len(r.keys().VersionNumbers()); n != 2 {
		t.Errorf("the key file holds %d versions, want 2", n)
	}
	r.ok("bringing the file back", os.Rename(path+".away", path))
	r.opensAll()
	if res = mustRotate(r); res.Added || res.Resealed != tenantValues {
		t.Errorf("added %v, %d values; want the tenant's %d and no version", res.Added, res.Resealed, tenantValues)
	}
	wantVersions(t, res.After, 2)
	r.opensAll()
}

// TestRotateLeavesAPostgresTenantThatDoesNotAnswer is the same on Postgres:
// an address nothing answers at is left with a reason that does not repeat
// its password, and the address itself is sealed again.
func TestRotateLeavesAPostgresTenantThatDoesNotAnswer(t *testing.T) {
	r := newRig(t, false, "lab")
	id := "T0000000000099"
	address := "postgres://nopacs:" + marker + "password@127.0.0.1:1/none?sslmode=disable&connect_timeout=2"
	sealed, err := r.keys().Seal("tenant/"+id+"/database", []byte(address))
	r.ok("sealing the address", err)
	r.ok("making the tenant", r.cfg.Master.CreateTenant(r.ctx, master.Tenant{ID: id, Name: "away", Driver: master.PostgresDriver,
		SealedAddress: sealed, State: master.StateUnreachable, Created: instant}, r.audit(), master.Server()))
	res := mustRotate(r)
	if left := res.After.Left(); !slices.Equal(left, []string{"away"}) {
		t.Fatalf("left %v, want away", left)
	}
	r.noSecret("the report", fmt.Sprintf("%+v", res))
	row, err := r.cfg.Master.Tenant(r.ctx, id)
	r.ok("reading the tenant", err)
	if v, _ := secret.SealedVersion(row.SealedAddress); v != 2 {
		t.Errorf("the address is under version %d, want 2", v)
	}
	r.opensAll("away")
}

// TestResealUndoesAWholeDatabase guards the one transaction of a database:
// when one value's sealing fails after others were replaced, none is, and
// no entry is written.
func TestResealUndoesAWholeDatabase(t *testing.T) {
	backends(t, func(t *testing.T, postgres bool) {
		r := newRig(t, postgres, "lab")
		before := r.snapshot()
		next, err := secret.LoadKeyFile(r.cfg.KeyFile)
		r.ok("loading the key file", err)
		r.withStore(r.keys(), r.tenants["lab"].ID, func(st tenantStore) {
			calls := 0
			n, err := st.(master.SealedStore).ResealValues(r.ctx, func(v master.SealedValue) ([]byte, error) {
				if calls++; calls == tenantValues {
					return nil, fault.New(fault.Internal, "a failure of the test's")
				}
				return next.Seal("any", []byte("x"))
			}, entry("a test"))
			if err == nil || n != 0 || calls != tenantValues {
				t.Errorf("%d values after %d calls, %v; want none and an error", n, calls, err)
			}
			if got := len(r.entries(st)); got != 0 {
				t.Errorf("%d entries of a change undone", got)
			}
		})
		if !reflect.DeepEqual(before, r.snapshot()) {
			t.Error("a failed sealing changed a value")
		}
	})
}

// TestWhatWasMadeBeforeStillVerifies guards what the old versions made: a
// backup made before a rotation verifies after it with the same file; both
// audit logs, sealed before and after, verify whole, with checkpoints of
// both versions; and a masked key's date secret is the same.
func TestWhatWasMadeBeforeStillVerifies(t *testing.T) {
	backends(t, func(t *testing.T, postgres bool) {
		r := newRig(t, postgres, "lab")
		keys, id := r.keys(), r.tenants["lab"].ID
		shift, err := keys.MaskShiftSecret([]byte("a masked key"))
		r.ok("MaskShiftSecret", err)
		seal := func(keys *secret.Keys) {
			t.Helper()
			signer, err := auditseal.Signer(keys)
			r.ok("the audit's signer", err)
			_, _, err = auditseal.SealWhole(r.ctx, r.cfg.Master.(master.AuditSeals), r.cfg.InstallationID, master.MasterAuditLog, signer, time.Now)
			r.ok("sealing the master's log", err)
			r.withStore(keys, id, func(st tenantStore) {
				_, _, err = auditseal.SealWhole(r.ctx, st.(master.AuditSeals), r.cfg.InstallationID, id, signer, time.Now)
				r.ok("sealing the tenant's log", err)
			})
		}
		seal(keys)
		dbs, closeAll, err := backup.OpenTenants(r.ctx, r.cfg.Master, keys, r.cfg.DataDir)
		r.ok("OpenTenants", err)
		var file bytes.Buffer
		_, err = backup.Create(r.ctx, backup.CreateConfig{Installation: r.cfg.InstallationID, Keys: keys, Master: snapshotOf(r.cfg.Master), Tenants: dbs, Out: &file})
		closeAll()
		r.ok("backup.Create", err)

		mustRotate(r)
		keys = r.keys()
		seal(keys)
		_, err = backup.Verify(bytes.NewReader(file.Bytes()), keys)
		r.ok("verifying the backup made before", err)
		pub, err := auditseal.PublicKeys(keys, r.cfg.InstallationID)
		r.ok("PublicKeys", err)
		verify := func(log string, st master.AuditSealReads) {
			t.Helper()
			v, err := auditseal.Verify(r.ctx, st, auditseal.VerifyOptions{Installation: r.cfg.InstallationID, Log: log, Keys: pub})
			r.ok("verifying "+log, err)
			if !v.Intact || v.Unsealed != 0 || v.Last == nil || v.Last.KeyVersion != 2 {
				t.Errorf("the log %s: %+v; want it intact, its last checkpoint under version 2", log, v)
			}
		}
		verify(master.MasterAuditLog, r.cfg.Master.(master.AuditSealReads))
		r.withStore(keys, id, func(st tenantStore) { verify(id, st.(master.AuditSealReads)) })
		again, err := keys.MaskShiftSecret([]byte("a masked key"))
		if err != nil || !bytes.Equal(shift, again) {
			t.Errorf("a masked key's date secret changed with the rotation (%v)", err)
		}
	})
}

// TestStatusNamesWhatDoesNotOpen guards key status on an installation a
// rotation would refuse: it still counts the others and names the value.
func TestStatusNamesWhatDoesNotOpen(t *testing.T) {
	r := newRig(t, false, "lab")
	keys, id := r.keys(), r.tenants["lab"].ID
	r.withStore(keys, id, func(st tenantStore) {
		junk := make([]byte, 60)
		_, err := rand.Read(junk)
		r.ok("random bytes", err)
		_, err = st.CreateWorklistStep(r.ctx, tenant.WorklistStep{ID: "junk", Status: tenant.WorklistScheduled, Modality: "MR",
			JoinKey: strings.Repeat("d", 64), JoinKeyAsReceived: strings.Repeat("e", 64), Sealed: junk, StartDate: "20261201", StartTime: "093000",
			Created: instant, RemoveAt: instant.Add(time.Hour)}, r.audit(), nil)
		r.ok("making a worklist step", err)
	})
	rep, err := Status(r.ctx, r.cfg)
	r.ok("Status", err)
	if !slices.Equal(rep.Unopened, []string{"tenant lab: worklist step junk"}) || rep.Databases[1].Values[1] != tenantValues {
		t.Errorf("unopened %v, %s", rep.Unopened, rep.Databases[1].Text())
	}
}

// TestResealedValueOpensInPython guards a value sealed again against
// another implementation: scripts/check/seal.py, on Python's cryptography
// package, opens a storage's secret a rotation sealed, with the key file
// the rotation wrote. It runs only when NOPACS_CHECK_SEAL_PYTHON names an
// interpreter, as package secret's own check of the format does.
func TestResealedValueOpensInPython(t *testing.T) {
	python, asked := os.LookupEnv("NOPACS_CHECK_SEAL_PYTHON")
	if !asked {
		t.Skip("NOPACS_CHECK_SEAL_PYTHON is not set")
	}
	r := newRig(t, false, "lab")
	mustRotate(r)
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "check", "seal.py"))
	r.ok("the script's path", err)
	var v master.SealedValue
	r.withStore(r.keys(), r.tenants["lab"].ID, func(st tenantStore) { v = r.value(st, master.SealedStorageSecret) })
	if version, _ := secret.SealedVersion(v.Sealed); version != 2 {
		t.Fatalf("the value is under version %d, want 2", version)
	}
	ctx, cancel := context.WithTimeout(r.ctx, time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, python, "-I", script, r.cfg.KeyFile, place.SecretContext(r.tenants["lab"].ID, "bucket"), //nolint:gosec // G204, G702: the interpreter is the one the person running the test named.
		hex.EncodeToString(v.Sealed), hex.EncodeToString([]byte(marker+"s3")), "2").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "value ") {
		t.Fatalf("seal.py: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
