// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/auditseal"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/snapshot"
)

// rewriteExport opens the export at path with its transfer key, as anyone
// holding the key can, passes each row of its audit table to edit (which
// returns the row to keep, or false to drop it), puts the section's row
// count and digest right again, and encrypts the file again under the same
// key: a file that passes every check the transfer key alone can make.
func rewriteExport(t *testing.T, path string, key []byte, edit func(row string) (string, bool)) {
	t.Helper()
	tk, err := secret.TransferKeys(key)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path) // #nosec G304 -- the test's own file.
	if err != nil {
		t.Fatal(err)
	}
	br, err := secret.NewBackupReader(f, tk)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(br)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	inAudit, start, end, dropped := false, -1, -1, 0
	for _, l := range strings.SplitAfter(string(plain), "\n") {
		if l == "" {
			continue
		}
		switch {
		case strings.HasPrefix(l, `{"kind":"section"`):
			start = len(out)
		case strings.HasPrefix(l, `{"kind":"table"`):
			inAudit = strings.Contains(l, `"name":"audit"`)
		case inAudit && strings.HasPrefix(l, "["):
			row, keep := edit(l)
			if !keep {
				dropped++
				continue
			}
			l = row
		case strings.HasPrefix(l, `{"kind":"end"`):
			end = len(out)
			l = lessRows(t, l, dropped)
		}
		out = append(out, l)
	}
	if start < 0 || end < 0 {
		t.Fatal("the export holds no section")
	}
	h := sha256.New()
	for _, l := range out[start : end+1] {
		h.Write([]byte(l))
	}
	foot := out[len(out)-1]
	i := strings.Index(foot, `"sha256":"`) + len(`"sha256":"`)
	out[len(out)-1] = lessRows(t, foot[:i]+hex.EncodeToString(h.Sum(nil))+foot[i+64:], dropped)
	var buf bytes.Buffer
	bw, err := secret.NewBackupWriter(&buf, tk)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bw.Write([]byte(strings.Join(out, ""))); err != nil {
		t.Fatal(err)
	}
	if err := bw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

// lessRows returns the line l with its "rows" count lowered by dropped.
func lessRows(t *testing.T, l string, dropped int) string {
	t.Helper()
	i := strings.Index(l, `"rows":`)
	if dropped == 0 || i < 0 {
		return l
	}
	i += len(`"rows":`)
	j := i
	for j < len(l) && l[j] >= '0' && l[j] <= '9' {
		j++
	}
	n, err := strconv.Atoi(l[i:j])
	if err != nil {
		t.Fatal(err)
	}
	return l[:i] + strconv.Itoa(n-dropped) + l[j:]
}

// TestImportRefusesAnAuditLogChangedAfterTheExport guards the hand-off of
// the audit log against whoever holds the transfer key: an export whose
// sealed audit entries were changed or deleted after it was made, with
// every count and digest the transfer key covers put right, is refused by
// the export's signature (and, under it, by the log's own chain), and the
// target registers nothing. The target would otherwise seal the
// edited log under its own key and its verification would find it intact.
func TestImportRefusesAnAuditLogChangedAfterTheExport(t *testing.T) {
	edits := map[string]func(string) (string, bool){
		"an entry changed": func(l string) (string, bool) {
			return strings.Replace(l, `"setting/3"`, `"setting/X"`, 1), true
		},
		"an entry deleted": func(l string) (string, bool) { return l, !strings.Contains(l, `"setting/5"`) },
	}
	for name, edit := range edits {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, false)
			r.archive(studyFiles...)
			r.tenantAudit(10)
			r.sealTenant(r.keys, r.id)
			path, _, key := r.export()
			rewriteExport(t, path, key, edit)

			tg := newTarget(t, r)
			_, err := tg.importInto(r, path, key, false)
			if fault.KindOf(err) != fault.Invalid || !strings.Contains(fault.Message(err), "the file was changed after the export") {
				t.Fatalf("the import of an export whose audit log was edited: %v", err)
			}
			if _, err := tg.m.TenantByName(r.ctx, "lab"); fault.KindOf(err) != fault.NotFound {
				t.Fatalf("the refused import registered the tenant: %v", err)
			}
		})
	}
}

// ownerBytes returns the owner record of the rig's storage as it is.
func (r *rig) ownerBytes() []byte {
	r.t.Helper()
	rc, err := r.storage.Read(r.ctx, layout.OwnerKey, 0, -1)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(rc)
	if err != nil {
		r.t.Fatal(err)
	}
	return b
}

// TestImportRefusesAnUnencodableEntryBeforeTakingTheStorages guards the
// order of an import: an audit entry the chain cannot encode (a reason that
// is not UTF-8, written into the database by hand) refuses the import while
// it reads the file, before any owner record moves, so the exporting
// installation can still take its tenant back. The import used to find it
// only when it sealed the log, after the storages were taken over, which
// left the tenant held by neither installation.
func TestImportRefusesAnUnencodableEntryBeforeTakingTheStorages(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles...)
	r.tenantAudit(3)
	r.sealTenant(r.keys, r.id)
	dbPath, err := (driver.SQLiteTenants{DataDir: r.dataDir}).Path("lab")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO audit (id, at, key_id, local_user, remote_addr, method, tenant_name, object, outcome, reason, details, request_id)
		VALUES ('bad-row', ?, '', '', '', 'X', '', '', 'done', CAST(X'FF' AS TEXT), '{}', '')`, time.Now().UnixMicro())
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}
	path, _, key := r.export()
	owner := r.ownerBytes()

	tg := newTarget(t, r)
	_, err = tg.importInto(r, path, key, false)
	if fault.KindOf(err) != fault.Invalid || !strings.Contains(fault.Message(err), "cannot be encoded") {
		t.Fatalf("the import of an export holding an unencodable entry: %v", err)
	}
	if got := r.ownerBytes(); !bytes.Equal(got, owner) {
		t.Fatalf("the refused import moved the owner record:\nbefore %s\nafter  %s", owner, got)
	}
	if err := r.ownerCheck().Reclaimable(r.ctx, tenantID, "lab", r.st); err != nil {
		t.Fatalf("the exporting installation cannot take its tenant back after the refused import: %v", err)
	}
}

// TestHandOffAndBackLeavesTheLogAnchored guards a tenant handed over and
// handed back (A to B, then B to A) after A pruned the oldest part of its
// log: the log B sealed anew is shorter than the one A's master anchored,
// so an anchor A kept from before would call it a log gone back. A's
// master drops the anchor when the tenant is removed, and anchors the log
// handed back at its new last checkpoint: the log verifies against A's
// anchors, and A can hand it on again.
func TestHandOffAndBackLeavesTheLogAnchored(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles...)
	// The oldest part was sealed long enough ago for retention to prune it.
	old := time.Now().Add(-settings.MinAuditRetention - time.Hour)
	r.tenantAuditAt(40, old)
	first := r.sealTenantAt(r.keys, r.id, func() time.Time { return old.Add(time.Second) })
	r.tenantAudit(5)
	r.sealTenant(r.keys, r.id)
	pruned, err := r.st.PruneAudit(r.ctx, first.Time.Add(time.Microsecond), master.MaxAuditPruneBatch, master.AuditEntry{
		ID: "prune-1", Time: time.Now().UTC(), LocalUser: auditseal.ServerUser, RemoteAddress: "local", Method: auditseal.RetentionMethod,
		TenantName: "lab", Object: "audit", Outcome: master.OutcomeDone})
	if err != nil || pruned.Checkpoints != 1 {
		t.Fatalf("pruning A's oldest checkpoint: %+v %v", pruned, err)
	}
	src := r.sealTenant(r.keys, r.id) // the pruning's own entry
	// A's master anchors the log, as its sealer does.
	if err := r.m.SetAuditAnchor(r.ctx, master.AuditAnchor{Log: tenantID, To: src.To, Digest: src.Digest}); err != nil {
		t.Fatal(err)
	}
	path, _, key := r.export()
	tg := newTarget(t, r)
	if _, err := tg.importInto(r, path, key, false); err != nil {
		t.Fatal(err)
	}

	// A removes the tenant it handed over.
	if err := r.st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.m.DeleteTenant(r.ctx, tenantID, r.masterAudit(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	dbPath, err := (driver.SQLiteTenants{DataDir: r.dataDir}).Path("lab")
	if err != nil {
		t.Fatal(err)
	}
	for _, sfx := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(dbPath + sfx); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}

	// B hands it back.
	row, err := tg.m.TenantByName(r.ctx, "lab")
	if err != nil {
		t.Fatal(err)
	}
	bst, err := OpenTenant(r.ctx, tg.keys, tg.dataDir, row)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bst.Close() })
	back := path + ".back"
	f, err := os.OpenFile(back, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600) // #nosec G304 -- the test's own directory.
	if err != nil {
		t.Fatal(err)
	}
	bOwners := OwnerCheck{Installation: tg.id, Keys: tg.keys, Opener: place.Opener{Values: settingvalue.Reader{Master: tg.m}, Keys: tg.keys, StaleUploadAge: -1}}
	_, backKey, err := ExportTenant(r.ctx, ExportConfig{Installation: tg.id, Keys: tg.keys, Tenant: "lab", TenantID: tenantID, Driver: master.SQLiteDriver,
		DB: bst.(snapshot.Database), Store: bst, Owners: bOwners, Out: f, Anchors: tg.m})
	_ = f.Close()
	if err != nil {
		t.Fatalf("B's export of the tenant it took over: %v", err)
	}
	rep, err := ImportTenant(r.ctx, ImportConfig{File: back, TransferKey: backKey, Keys: r.keys, Installation: r.id, Master: r.m, DataDir: r.dataDir,
		RebuildTimeout: time.Minute, SourceAuditKey: auditKeyOf(t, tg.keys, tg.id)})
	if err != nil {
		t.Fatalf("A's import of the tenant handed back: %v", err)
	}

	// A's master anchors the log at its new last checkpoint, and the log
	// verifies against it.
	ast, err := OpenTenant(r.ctx, r.keys, r.dataDir, mustTenant(t, r.ctx, r.m, "lab"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ast.Close() })
	all, err := r.m.AuditAnchors(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	var mine []master.AuditAnchor
	for _, a := range all {
		if a.Log == tenantID {
			mine = append(mine, a)
		}
	}
	if rep.Audit.Last.To >= src.To {
		t.Fatalf("the log handed back ends at %d, not before A's old anchor at %d: the case is not made", rep.Audit.Last.To, src.To)
	}
	if len(mine) != 1 || mine[0].To != rep.Audit.Last.To || mine[0].Digest != rep.Audit.Last.Digest {
		t.Fatalf("A's anchors of the log handed back: %+v, its last checkpoint %d %x", mine, rep.Audit.Last.To, rep.Audit.Last.Digest)
	}
	if _, err := auditseal.HandOffCheck(r.ctx, ast, r.keys, r.id, tenantID, mine); err != nil {
		t.Fatalf("the log handed back does not verify against A's anchors: %v", err)
	}
}

// mustTenant returns the tenant named name in m.
func mustTenant(t *testing.T, ctx context.Context, m master.Store, name string) master.Tenant {
	t.Helper()
	row, err := m.TenantByName(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

// TestImportHoldsTheExportToTheSourceAuditKey guards SourceAuditKey: the
// transfer key says nothing of who made a file, so an import given the
// fingerprint of the exporting installation's audit key refuses an export
// whose log another key signed, before anything is written, and takes one
// whose last checkpoint that key signed, whatever the case of the hex.
func TestImportHoldsTheExportToTheSourceAuditKey(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles...)
	r.tenantAudit(4)
	r.sealTenant(r.keys, r.id)
	path, _, key := r.export()
	pub, err := auditseal.PublicKeys(r.keys, r.id)
	if err != nil {
		t.Fatal(err)
	}
	right, err := auditseal.KeyFingerprint(pub[len(pub)-1].Key)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := secret.LoadKeyFile(r.foreignKey())
	if err != nil {
		t.Fatal(err)
	}
	other, err := auditseal.PublicKeys(foreign, r.id)
	if err != nil {
		t.Fatal(err)
	}
	wrong, err := auditseal.KeyFingerprint(other[0].Key)
	if err != nil {
		t.Fatal(err)
	}
	tg := newTarget(t, r)
	importWith := func(fp string) (ImportReport, error) {
		return ImportTenant(r.ctx, ImportConfig{File: path, TransferKey: key, Keys: tg.keys, Installation: tg.id, Master: tg.m, DataDir: tg.dataDir,
			RebuildTimeout: time.Minute, SourceAuditKey: fp})
	}
	_, err = importWith(wrong)
	if fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), right) {
		t.Fatalf("an import held to another installation's audit key: %v", err)
	}
	if _, err := tg.m.TenantByName(r.ctx, "lab"); fault.KindOf(err) != fault.NotFound {
		t.Fatalf("the refused import registered the tenant: %v", err)
	}
	rep, err := importWith(strings.ToUpper(right))
	if err != nil {
		t.Fatalf("an import held to the exporting installation's own audit key: %v", err)
	}
	if rep.Audit.Checked.Fingerprint != right {
		t.Fatalf("the import names the source key %s, want %s", rep.Audit.Checked.Fingerprint, right)
	}
}
