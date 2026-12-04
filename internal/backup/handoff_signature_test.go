// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/auditseal"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/holds"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// exportEdit is what editExport does to an export: rows gets each row of
// each table, with the table's column names, and returns the rows to write
// in its place (none drops it); head, when not nil, changes the header's
// account of the audit log; signer, when not nil, signs the edited file's
// statement again with that key file, as a forger with a key of their own
// would; otherwise the exporting installation's signature is left as it was.
type exportEdit struct {
	rows   func(table string, cols []string, row []any) [][]any
	head   func(a *auditseal.HandOff)
	signer *secret.Keys
}

// editExport opens the export at path with its transfer key, as anyone
// holding the key can, applies e, puts every count and the section's
// digest right again, and encrypts it again under the same key: a file
// that passes every check the transfer key alone can make.
func editExport(t *testing.T, path string, key []byte, e exportEdit) {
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
	line := func(v any) string {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	decode := func(l string, v any) {
		d := json.NewDecoder(strings.NewReader(l))
		d.UseNumber()
		if err := d.Decode(v); err != nil {
			t.Fatal(err)
		}
	}
	var (
		out        []string
		head       Header
		start      SectionStart
		end        SectionEnd
		table      string
		cols       []string
		first, at  = -1, -1
		rows       int64
		footerLine Footer
	)
	for _, l := range strings.SplitAfter(string(plain), "\n") {
		switch {
		case l == "":
			continue
		case strings.HasPrefix(l, `{"kind":"header"`):
			decode(l, &head)
			if e.head != nil {
				e.head(head.Audit)
				l = line(head)
			}
		case strings.HasPrefix(l, `{"kind":"section"`):
			decode(l, &start)
			first = len(out)
		case strings.HasPrefix(l, `{"kind":"table"`):
			var tl tableLine
			decode(l, &tl)
			table, cols = tl.Name, nil
			for _, c := range tl.Columns {
				cols = append(cols, c[0])
			}
		case strings.HasPrefix(l, "["):
			var row []any
			decode(l, &row)
			kept := [][]any{row}
			if e.rows != nil {
				kept = e.rows(table, cols, row)
			}
			for _, k := range kept {
				out = append(out, line(k))
				rows++
			}
			continue
		case strings.HasPrefix(l, `{"kind":"end"`):
			decode(l, &end)
			end.Rows = rows
			l = line(end)
			at = len(out)
		case strings.HasPrefix(l, `{"kind":"footer"`):
			decode(l, &footerLine)
			h := sha256.New()
			for _, s := range out[first : at+1] {
				h.Write([]byte(s))
			}
			footerLine.Sections[0].Rows, footerLine.Sections[0].SHA256 = rows, hex.EncodeToString(h.Sum(nil))
			if e.signer != nil {
				text, err := exportStatement(head, start, footerLine.Sections[0], end.Point)
				if err != nil {
					t.Fatal(err)
				}
				sig, err := auditseal.SignStatement(e.signer, *head.Audit, text)
				if err != nil {
					t.Fatal(err)
				}
				footerLine.Signature = &sig
			}
			l = line(footerLine)
		}
		out = append(out, l)
	}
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

// dropTables returns a row edit that drops every row of the tables named.
func dropTables(names ...string) func(string, []string, []any) [][]any {
	return func(table string, _ []string, row []any) [][]any {
		if slices.Contains(names, table) {
			return nil
		}
		return [][]any{row}
	}
}

// refusedAsChanged fails t unless err refuses the file as changed after
// the export and tg holds no tenant "lab".
func refusedAsChanged(t *testing.T, r *rig, tg *target, err error) {
	t.Helper()
	if fault.KindOf(err) != fault.Invalid || !strings.Contains(fault.Message(err), "the file was changed after the export") {
		t.Fatalf("the import answered %v, want Invalid saying the file was changed after the export", err)
	}
	if _, err := tg.m.TenantByName(r.ctx, "lab"); fault.KindOf(err) != fault.NotFound {
		t.Fatalf("the refused import registered the tenant: %v", err)
	}
}

// TestAnExportWithAHoldDroppedIsRefused guards a hold across a hand-off
// against whoever holds the transfer key: an export whose hold and hold
// record rows were dropped, every count and digest the transfer key covers
// put right, fails the exporting installation's signature over the export
// and is refused before anything is written. Without it the target would
// take the tenant with no hold and seal its log as genuine.
func TestAnExportWithAHoldDroppedIsRefused(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles...)
	w, err := holds.New(holds.Config{Tenant: "lab", TenantID: tenantID, Keys: r.keys, Store: r.p.(holds.Store),
		Open: func(context.Context, string) (blob.Store, error) { return keptOpen{r.storage}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.Place(r.ctx, holds.Placing{Target: tenant.HoldTarget{Patient: r.patients(r.p)[0]}, Reason: "litigation", Audit: r.audit()}); err != nil {
		t.Fatal(err)
	}
	r.tenantAudit(2)
	r.sealTenant(r.keys, r.id)
	path, _, key := r.export()
	editExport(t, path, key, exportEdit{rows: dropTables("holds", "hold_records")})
	tg := newTarget(t, r)
	_, err = tg.importInto(r, path, key, false)
	refusedAsChanged(t, r, tg, err)
}

// TestAnExportWithACorrectionDroppedIsRefused guards a deletion across a
// hand-off: an export whose delete correction's rows were dropped would
// bring the deleted patient back on the target, its catalog rebuilt from
// the storages with nothing to hide it. The export's signature fails and
// the import is refused before anything is written.
func TestAnExportWithACorrectionDroppedIsRefused(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles...)
	del := r.deletePatient(r.engine(), r.patients(r.p)[0])
	r.tenantAudit(2)
	r.sealTenant(r.keys, r.id)
	path, _, key := r.export()
	dropped := 0
	editExport(t, path, key, exportEdit{rows: func(table string, cols []string, row []any) [][]any {
		for i, c := range cols {
			if (c == "correction_id" || (table == "corrections" && c == "id")) && row[i] == del.ID {
				dropped++
				return nil
			}
		}
		return [][]any{row}
	}})
	if dropped == 0 {
		t.Fatal("the export holds no row of the delete")
	}
	tg := newTarget(t, r)
	_, err := tg.importInto(r, path, key, false)
	refusedAsChanged(t, r, tg, err)
}

// TestAnImportNeedsTheSourceKeyOrSaysItIsUnverified guards who vouches for
// an export: an import given neither the exporting installation's audit
// key fingerprint nor the explicit choice to go without is refused before
// anything is written; one made without it is taken, and its audit entry
// and the hand-off's marker in the tenant's log say its source was not
// verified.
func TestAnImportNeedsTheSourceKeyOrSaysItIsUnverified(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles...)
	r.tenantAudit(2)
	r.sealTenant(r.keys, r.id)
	path, _, key := r.export()
	tg := newTarget(t, r)
	cfg := ImportConfig{File: path, TransferKey: key, Keys: tg.keys, Installation: tg.id, Master: tg.m, DataDir: tg.dataDir, RebuildTimeout: time.Minute}
	if _, err := ImportTenant(r.ctx, cfg); fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "--source-audit-key") {
		t.Fatalf("an import with no source key answered %v, want Precondition naming --source-audit-key", err)
	}
	if _, err := tg.m.TenantByName(r.ctx, "lab"); fault.KindOf(err) != fault.NotFound {
		t.Fatalf("the refused import registered the tenant: %v", err)
	}
	cfg.UnverifiedSource = true
	rep, err := ImportTenant(r.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if rep.SourceVerified {
		t.Error("an import with no source key reports its source verified")
	}
	es, _, err := tg.m.ListAudit(r.ctx, master.AuditFilter{}, master.Page{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, e := range es {
		if e.Method == ImportMethod {
			found = true
			if e.Details["audit_source_verified"] != "false" || !strings.Contains(e.Reason, "not verified") {
				t.Errorf("the import's audit entry says verified=%q, reason %q; want it to say its source was not verified",
					e.Details["audit_source_verified"], e.Reason)
			}
		}
	}
	if !found {
		t.Fatal("the import wrote no audit entry")
	}
	if d := handOffMarker(t, r, tg); d["source_verified"] != "false" || d["source_key"] != "" {
		t.Errorf("the hand-off's marker of an unverified import says verified=%q key=%q; want false and no key", d["source_verified"], d["source_key"])
	}
}

// TestAnExportSignedByAnotherKeyIsRefusedUnderTheSourceKey guards the
// fingerprint check against a forger who edits the export and signs it
// again with a key of their own, the header naming that key: an import
// held to the exporting installation's fingerprint refuses it.
func TestAnExportSignedByAnotherKeyIsRefusedUnderTheSourceKey(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles...)
	r.tenantAudit(2)
	r.sealTenant(r.keys, r.id)
	path, _, key := r.export()
	foreign, err := secret.LoadKeyFile(r.foreignKey())
	if err != nil {
		t.Fatal(err)
	}
	pub, err := auditseal.PublicKeys(foreign, r.id)
	if err != nil {
		t.Fatal(err)
	}
	editExport(t, path, key, exportEdit{rows: dropTables("holds"), signer: foreign, head: func(a *auditseal.HandOff) {
		a.Keys, a.Last = nil, nil
		for _, k := range pub {
			a.Keys = append(a.Keys, auditseal.HandOffKey{Version: k.Version, Key: base64.StdEncoding.EncodeToString(k.Key)})
		}
	}})
	tg := newTarget(t, r)
	_, err = tg.importInto(r, path, key, false)
	if fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "not signed by the installation whose key was given") {
		t.Fatalf("an export signed again by another key answered %v, want Precondition", err)
	}
}

// column returns the place of the column named in cols, failing t when it
// is not there.
func column(t *testing.T, cols []string, name string) int {
	t.Helper()
	i := slices.Index(cols, name)
	if i < 0 {
		t.Fatalf("no column %s in %v", name, cols)
	}
	return i
}

// TestAnUnsealedEntryAddedIsRefused guards the entries an export carries
// that no checkpoint covers: one added to the file by whoever holds the
// transfer key, which the import would otherwise seal as genuine under its
// own key, fails the export's signature over its section.
func TestAnUnsealedEntryAddedIsRefused(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles...)
	r.tenantAudit(3)
	r.sealTenant(r.keys, r.id)
	path, _, key := r.export()
	added := false
	editExport(t, path, key, exportEdit{rows: func(table string, cols []string, row []any) [][]any {
		if table != "audit" || added {
			return [][]any{row}
		}
		added = true
		forged := slices.Clone(row)
		forged[column(t, cols, "id")] = "forged00000000000000000001"
		forged[column(t, cols, "reason")] = "an entry no installation wrote"
		forged[column(t, cols, "seq")] = nil
		return [][]any{row, forged}
	}})
	tg := newTarget(t, r)
	_, err := tg.importInto(r, path, key, false)
	refusedAsChanged(t, r, tg, err)
}

// TestTheAuditChainRefusesAPruneNoPruningCovers guards the log's own check
// at an import against a range marked pruned by hand: the first checkpoint
// marked pruned and its entries dropped, every count put right, is refused
// because no pruning the server sealed in the log covers it, as a local
// verification refuses it, even were the export's statement signed again.
func TestTheAuditChainRefusesAPruneNoPruningCovers(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles...)
	r.tenantAudit(3)
	first := r.sealTenant(r.keys, r.id)
	r.tenantAudit(2)
	r.sealTenant(r.keys, r.id)
	path, _, key := r.export()
	dropped := int64(0)
	editExport(t, path, key, exportEdit{signer: r.keys, head: func(a *auditseal.HandOff) { a.Entries -= first.To - first.From + 1 },
		rows: func(table string, cols []string, row []any) [][]any {
			switch table {
			case "audit_checkpoints":
				if row[column(t, cols, "to_seq")] == json.Number(itoa(first.To)) {
					row[column(t, cols, "pruned")] = json.Number("1")
				}
			case "audit":
				if n, ok := row[column(t, cols, "seq")].(json.Number); ok {
					if v, _ := n.Int64(); v >= first.From && v <= first.To {
						dropped++
						return nil
					}
				}
			}
			return [][]any{row}
		}})
	if dropped == 0 {
		t.Fatal("no entry of the first checkpoint was dropped")
	}
	tg := newTarget(t, r)
	_, err := tg.importInto(r, path, key, false)
	if fault.KindOf(err) != fault.Invalid || !strings.Contains(fault.Message(err), "no pruning the server sealed") {
		t.Fatalf("an export with a range marked pruned by hand answered %v, want Invalid naming no pruning", err)
	}
}

// itoa returns n in decimal.
func itoa(n int64) string { return strconv.FormatInt(n, 10) }
