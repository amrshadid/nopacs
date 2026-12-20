// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"encoding/hex"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/auditseal"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/snapshot"
)

// tenantAudit appends n entries to the rig's tenant's audit log.
func (r *rig) tenantAudit(n int) { r.tenantAuditAt(n, time.Now()) }

// tenantAuditAt appends n entries dated from at to the rig's tenant's audit
// log.
func (r *rig) tenantAuditAt(n int, at time.Time) {
	r.t.Helper()
	es := make([]master.AuditEntry, n)
	for i := range es {
		es[i] = master.AuditEntry{ID: randid.ID(), Time: at.UTC().Add(time.Duration(i) * time.Millisecond), LocalUser: "501",
			Method: "/nopacs.v1.SettingsService/SetSetting", TenantName: "lab", Object: "setting/" + strconv.Itoa(i), Outcome: master.OutcomeDone}
	}
	if err := r.st.AppendAudit(r.ctx, es...); err != nil {
		r.t.Fatal(err)
	}
}

// sealTenant seals the rig's tenant's log to its end as installation with
// the audit key of keys, on the rig's clock: it archived on that one, which
// runs ahead of the machine's, so on a slow machine the entries are dated
// more than the skew a checkpoint allows past the machine's time.
func (r *rig) sealTenant(keys *secret.Keys, installation string) master.AuditCheckpoint {
	r.t.Helper()
	return r.sealTenantAt(keys, installation, r.clock.Now)
}

// sealTenantAt is sealTenant with the clock now.
func (r *rig) sealTenantAt(keys *secret.Keys, installation string, now func() time.Time) master.AuditCheckpoint {
	r.t.Helper()
	signer, err := auditseal.Signer(keys)
	if err != nil {
		r.t.Fatal(err)
	}
	last, ok, err := auditseal.SealWhole(r.ctx, r.st, installation, tenantID, signer, now)
	if err != nil || !ok {
		r.t.Fatalf("sealing the tenant's log: %v (sealed %v)", err, ok)
	}
	return last
}

// exportErr runs an export of the rig's tenant, with the master's anchors,
// into a file and returns its error.
func (r *rig) exportErr() error {
	r.t.Helper()
	var out strings.Builder
	_, _, err := ExportTenant(r.ctx, ExportConfig{Installation: r.id, Keys: r.keys, Tenant: "lab", TenantID: tenantID, Driver: master.SQLiteDriver,
		DB: r.st.(snapshot.Database), Store: r.st, Owners: r.ownerCheck(), Out: &out, Anchors: r.m})
	return err
}

// TestHandOffResealsTheAuditLog guards the audit log across a hand-off: the
// export verifies the tenant's log whole with the source's key and says
// what it found; the import keeps every entry, drops the source's
// checkpoints and the anchor of the source's master, and seals the whole
// log under the target's key, so the target's own verification, with the
// target's keys alone, finds it intact with no entry left unsealed and no
// checkpoint naming the source; the import's entry ties the source's last
// checkpoint, by seq and digest, to the target's.
func TestHandOffResealsTheAuditLog(t *testing.T) {
	r := newRig(t, false)
	// The import seals on the machine's clock: the fast one the archive runs
	// on starts behind it, so it is not past the skew on a slow machine.
	r.clock.start = time.Now().Add(time.Minute)
	r.archive(studyFiles...)
	r.tenantAudit(30)
	src := r.sealTenantAt(r.keys, r.id, time.Now)
	if err := r.st.SetAuditAnchor(r.ctx, master.AuditAnchor{Log: master.MasterAuditLog, To: 1, Digest: master.AuditDigest{1}}); err != nil {
		t.Fatal(err)
	}
	r.tenantAudit(4) // written after the last seal: they travel unsealed
	before, err := r.st.CountUnsealedAudit(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	path, _, key := r.export()

	tg := newTarget(t, r)
	rep, err := tg.importInto(r, path, key, false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Audit.Source.To != src.To || rep.Audit.Source.Digest != hex.EncodeToString(src.Digest[:]) || rep.Audit.Source.Unsealed != before ||
		rep.Audit.Source.Entries != src.To || rep.Audit.Checked.Entries != src.To || rep.Audit.Checked.Unsealed != before {
		t.Fatalf("what the export and the import found of the log: %+v %+v, the source's last checkpoint %d %x, %d unsealed",
			rep.Audit.Source, rep.Audit.Checked, src.To, src.Digest, before)
	}
	srcPub, err := auditseal.PublicKeys(r.keys, r.id)
	if err != nil {
		t.Fatal(err)
	}
	want, err := auditseal.KeyFingerprint(srcPub[len(srcPub)-1].Key)
	if err != nil || rep.Audit.Checked.Fingerprint != want {
		t.Fatalf("the source's key fingerprint %s, want %s (%v)", rep.Audit.Checked.Fingerprint, want, err)
	}
	row, err := tg.m.TenantByName(r.ctx, "lab")
	if err != nil {
		t.Fatal(err)
	}
	st, err := OpenTenant(r.ctx, tg.keys, tg.dataDir, row)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	pub, err := auditseal.PublicKeys(tg.keys, tg.id)
	if err != nil {
		t.Fatal(err)
	}
	v, err := auditseal.Verify(r.ctx, st, auditseal.VerifyOptions{Installation: tg.id, Log: tenantID, Keys: pub})
	if err != nil {
		t.Fatal(err)
	}
	if !v.Intact || v.Unsealed != 0 || v.Last == nil || v.Last.Installation != tg.id || v.EntriesChecked < src.To+before ||
		!rep.Audit.Sealed || v.Last.To != rep.Audit.Last.To || v.Last.Digest != rep.Audit.Last.Digest {
		t.Fatalf("the target's verification of the moved log: %+v (import said %+v)", v, rep.Audit)
	}
	cps, err := st.AuditCheckpoints(r.ctx, 1, master.MaxPageLimit)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cps {
		if c.Installation != tg.id {
			t.Fatalf("a checkpoint of the moved log names %s, not the target", c.Installation)
		}
	}
	if as, err := st.AuditAnchors(r.ctx); err != nil || len(as) != 0 {
		t.Fatalf("the moved log keeps the source master's anchor: %+v %v", as, err)
	}
	entries, _, err := tg.m.ListAudit(r.ctx, master.AuditFilter{TenantName: "lab"}, master.Page{Limit: 10})
	if err != nil || len(entries) != 1 {
		t.Fatalf("the import's entry: %+v %v", entries, err)
	}
	d := entries[0].Details
	if d["audit_source_to_seq"] != strconv.FormatInt(src.To, 10) || d["audit_source_digest"] != hex.EncodeToString(src.Digest[:]) ||
		d["audit_to_seq"] != strconv.FormatInt(rep.Audit.Last.To, 10) || d["audit_digest"] != hex.EncodeToString(rep.Audit.Last.Digest[:]) ||
		d["audit_source_key"] != rep.Audit.Checked.Fingerprint || d["audit_source_signature"] == "" || d["audit_source_checkpoint"] == "" {
		t.Fatalf("the import's entry does not tie the two chains: %v", d)
	}
	// The master anchors the moved log at its new last checkpoint.
	as, err := tg.m.AuditAnchors(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	anchored := false
	for _, a := range as {
		anchored = anchored || (a.Log == tenantID && a.To == rep.Audit.Last.To && a.Digest == rep.Audit.Last.Digest)
	}
	if !anchored {
		t.Fatalf("the target's master does not anchor the moved log at its last checkpoint: %+v", as)
	}
	// The log holds the server's marker of the hand-off, sealed with the rest.
	page, err := st.SealedAudit(r.ctx, 1, master.MaxAuditSealBatch)
	if err != nil {
		t.Fatal(err)
	}
	marked := false
	for _, s := range page {
		marked = marked || (s.Entry.Method == auditseal.HandOffMethod && s.Entry.Details["source_digest"] == hex.EncodeToString(src.Digest[:]))
	}
	if !marked {
		t.Fatalf("the moved log holds no marker of the hand-off")
	}
	// The marker says, in the tenant's own log, that the source was proven
	// and by which key.
	if d := handOffMarker(t, r, tg); d["source_verified"] != "true" || d["source_key"] != want {
		t.Fatalf("the hand-off's marker says verified=%q key=%q; want true and %s", d["source_verified"], d["source_key"], want)
	}
}

// handOffMarker returns the details of the hand-off's marker in the log of
// the tenant lab imported into tg.
func handOffMarker(t *testing.T, r *rig, tg *target) map[string]string {
	t.Helper()
	row, err := tg.m.TenantByName(r.ctx, "lab")
	if err != nil {
		t.Fatal(err)
	}
	st, err := OpenTenant(r.ctx, tg.keys, tg.dataDir, row)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	page, err := st.SealedAudit(r.ctx, 1, master.MaxAuditSealBatch)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range page {
		if s.Entry.Method == auditseal.HandOffMethod {
			return s.Entry.Details
		}
	}
	t.Fatal("the moved log holds no marker of the hand-off")
	return nil
}

// TestExportRefusesALogThatDoesNotVerify guards the check before a
// hand-off: a tenant's log sealed by a key that is not the installation's
// (someone with the database alone), or whose checkpoint the master's
// anchor disagrees with, is refused before any owner record moves, naming
// the problem; the target would otherwise seal it again under its own key
// and vouch for it.
func TestExportRefusesALogThatDoesNotVerify(t *testing.T) {
	t.Run("forged checkpoint", func(t *testing.T) {
		r := newRig(t, false)
		r.archive(studyFiles...)
		r.tenantAudit(5)
		foreign, err := secret.LoadKeyFile(r.foreignKey())
		if err != nil {
			t.Fatal(err)
		}
		r.sealTenant(foreign, r.id)
		err = r.exportErr()
		if fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "bad signature") {
			t.Fatalf("an export of a log sealed with another key: %v", err)
		}
		if _, err := r.storage.Stat(r.ctx, layout.OwnerKey); fault.KindOf(err) != fault.NotFound {
			t.Fatalf("the refused export wrote an owner record: %v", err)
		}
	})
	t.Run("anchor disagrees", func(t *testing.T) {
		r := newRig(t, false)
		r.archive(studyFiles...)
		r.tenantAudit(5)
		last := r.sealTenant(r.keys, r.id)
		if err := r.m.SetAuditAnchor(r.ctx, master.AuditAnchor{Log: tenantID, To: last.To, Digest: master.AuditDigest{9}}); err != nil {
			t.Fatal(err)
		}
		err := r.exportErr()
		if fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "anchor disagrees") {
			t.Fatalf("an export of a log its master's anchor disagrees with: %v", err)
		}
	})
}

// foreignKey writes a key file that is not the rig's and returns its path.
func (r *rig) foreignKey() string {
	r.t.Helper()
	p := filepath.Join(r.t.TempDir(), "foreign.key")
	if err := secret.CreateKeyFile(p); err != nil {
		r.t.Fatal(err)
	}
	return p
}
