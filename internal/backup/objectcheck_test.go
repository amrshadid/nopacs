// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRestoreChecksEveryObject guards the check after a restore's rebuild,
// on each database type: restored onto a copy of the storage from which
// one instance's object was removed and another's cut short, the restore
// ends in an error of kind Precondition (ErrObjectsNotWhole) with the
// installation restored (its id written, no marker), its report counts
// every object checked, one missing and one of another size, names each by
// its series' labels and never by its key or SOP Instance UID; each is
// recorded as a scrub finding (missing, damaged) that marks its instance;
// and the same restore onto an untouched copy with the check skipped ends
// without an error, its report saying the objects were not checked.
func TestRestoreChecksEveryObject(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		ctx := r.ctx
		r.archive(studyFiles[:3]...)
		page, err := r.p.ListSeries(ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: 1000})
		if err != nil {
			t.Fatal(err)
		}
		var held []tenant.SeriesInstance
		var paths []label.Path
		for _, s := range page.Items {
			p := label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label}
			ins, _, err := r.p.ListHeldInstances(ctx, p, master.Page{Limit: 1000})
			if err != nil {
				t.Fatal(err)
			}
			for _, in := range ins {
				held, paths = append(held, in), append(paths, p)
			}
		}
		if len(held) < 2 {
			t.Fatalf("the corpus gives %d instances, want two or more", len(held))
		}
		path, _ := r.backup()
		damaged := filepath.Join(filepath.Dir(r.dataDir), "damaged")
		whole := filepath.Join(filepath.Dir(r.dataDir), "whole")
		copyTree(t, r.root, damaged)
		copyTree(t, r.root, whole)
		objectFile := func(root string, in tenant.SeriesInstance) string {
			return filepath.Join(root, "lab", filepath.FromSlash(in.Key))
		}
		if err := os.Remove(objectFile(damaged, held[0])); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(objectFile(damaged, held[1]), held[1].Size/2); err != nil {
			t.Fatal(err)
		}
		_ = r.st.Close()
		_ = r.m.Close()

		cfg := r.restoreConfig(path, "restored")
		cfg.Relocation = Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: damaged}}}
		rep, err := Restore(ctx, cfg)
		if !errors.Is(err, ErrObjectsNotWhole) || fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "found 2 wrong") {
			t.Fatalf("the restore over a damaged copy answered %v (objects %+v), want ErrObjectsNotWhole counting 2", err, rep.Tenants)
		}
		if id, err := installation.ReadInstallationID(cfg.DataDir); err != nil || id != r.id || Interrupted(cfg.DataDir) {
			t.Fatalf("the installation is not restored: id %q (%v), marker %v", id, err, Interrupted(cfg.DataDir))
		}
		o := rep.Tenants[0].Objects
		if o.Checked != int64(len(held)) || o.Missing != 1 || o.WrongSize != 1 || len(o.MissingAt) != 1 || len(o.WrongSizeAt) != 1 ||
			o.MissingAt[0].Path != paths[0] || o.WrongSizeAt[0].Path != paths[1] || o.Job == "" || o.Unanswered != 0 || o.NotChecked != 0 ||
			o.Scrub == "" {
			t.Fatalf("the check found %+v, want %d checked, the first missing and the second of another size, and a scrub queued", o, len(held))
		}
		var out strings.Builder
		if err := rep.Print(&out); err != nil {
			t.Fatal(err)
		}
		text := out.String()
		for _, w := range []string{"1 MISSING from their storages,\n    1 NOT at their recorded size", "series " + paths[0].Patient + "/" +
			paths[0].Study + "/" + paths[0].Series + ", finding " + o.MissingAt[0].Finding, "nopacs job scrub lab",
			"read by scrub job " + o.Scrub + ", queued to run when the server starts"} {
			if !strings.Contains(text, w) {
				t.Fatalf("the report does not say %q:\n%s", w, text)
			}
		}
		for _, in := range held[:2] {
			if strings.Contains(text, in.SOPInstanceUID) || strings.Contains(text, in.Key) {
				t.Fatalf("the report names an object by its key or SOP Instance UID:\n%s", text)
			}
		}

		r.dataDir, r.masterAddr = cfg.DataDir, cfg.MasterAddress
		r.openMaster()
		r.openTenant()
		got, _, err := r.p.ListScrubFindings(ctx, tenant.ScrubFindingFilter{}, master.Page{Limit: 1000})
		if err != nil {
			t.Fatal(err)
		}
		kinds := map[string]tenant.ScrubFindingKind{}
		for _, f := range got {
			if f.Holds() && f.Job == o.Job {
				kinds[f.SOPInstanceUID] = f.Kind
			}
		}
		if len(kinds) != 2 || kinds[held[0].SOPInstanceUID] != tenant.FindingMissing || kinds[held[1].SOPInstanceUID] != tenant.FindingDamaged {
			t.Fatalf("the findings recorded are %+v, want the first instance missing and the second damaged", got)
		}
		for i, in := range held[:2] {
			h, err := r.p.HeldInstance(ctx, paths[i], in.SOPInstanceUID)
			if err != nil || !h.Damaged {
				t.Fatalf("instance %d is not marked damaged after the check: %+v (%v)", i, h, err)
			}
		}
		// The scrub a scheduled one follows is the one queued to read the
		// bytes, not the check that read none: the next scheduled scrub is
		// not put off a whole interval past the check.
		last, has, err := r.p.LastScrub(ctx, "main")
		if err != nil || !has || last.ID != o.Scrub || last.State.Ended() {
			t.Fatalf("the storage's last scrub is %+v (%v, %v), want the scrub %s queued, not the check's job %s", last, has, err, o.Scrub, o.Job)
		}
		_ = r.st.Close()
		_ = r.m.Close()

		cfg = r.restoreConfig(path, "skipped")
		cfg.Relocation = Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: whole}}}
		cfg.SkipObjectCheck = true
		rep, err = Restore(ctx, cfg)
		if err != nil || !rep.Tenants[0].Objects.Skipped {
			t.Fatalf("the restore with the check skipped answered %v, objects %+v", err, rep.Tenants[0].Objects)
		}
		out.Reset()
		if err := rep.Print(&out); err != nil || !strings.Contains(out.String(), "objects: NOT checked (--skip-object-check)") {
			t.Fatalf("the report of a restore that skipped the check does not say so (%v):\n%s", err, out.String())
		}
	})
}
