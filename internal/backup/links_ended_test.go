// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// openLinks makes a study link and a download package of an instance the rig
// archived, both open for a day, and returns their ids.
func (r *rig) openLinks() (link, pkg string) {
	r.t.Helper()
	page, err := r.p.ListSeries(r.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: 1})
	if err != nil || len(page.Items) != 1 {
		r.t.Fatalf("the rig's series: %v, %v", page.Items, err)
	}
	s := page.Items[0]
	study, err := r.p.CatalogStudy(r.ctx, s.PatientLabel, s.StudyLabel)
	if err != nil {
		r.t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	const owner = "Alice1234567"
	if _, err := r.p.CreateStudyLink(r.ctx, tenant.NewStudyLink{ID: "lnk-open", OwnerKey: owner, StudyID: study.ID, StudyUID: study.StudyUID,
		Expires: now.Add(24 * time.Hour), TokenSHA256: tenant.SHA256{1}}, now, r.audit()); err != nil {
		r.t.Fatal(err)
	}
	held, _, err := r.p.ListHeldInstances(r.ctx, label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label}, master.Page{Limit: 1})
	if err != nil || len(held) != 1 {
		r.t.Fatalf("the series' instances: %v, %v", held, err)
	}
	uid := held[0].SOPInstanceUID
	sums, err := r.p.InstanceChecksums(r.ctx, []string{uid})
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.p.CreatePackage(r.ctx, tenant.NewPackage{ID: "pkg-open", OwnerKey: owner, Expires: now.Add(24 * time.Hour), State: tenant.PackageReady,
		Format: tenant.PackageTar, Layout: tenant.PackagePlain, PathTemplate: "{patient}/{study}/{series}/{sop}.dcm", FixedTime: now, SafePathVersion: 1,
		TokenSHA256: tenant.SHA256{2}, ETag: "e-1"}, []tenant.PackageMember{{SOPInstanceUID: uid, Path: "a/" + uid + ".dcm", Size: 100,
		SHA256: sums[uid].ArchivedSHA256, CRC32: sums[uid].CRC32}}, nil, now, r.audit()); err != nil {
		r.t.Fatal(err)
	}
	return "lnk-open", "pkg-open"
}

// wantLinksEnded fails unless the result counts the two links of openLinks
// ended and says so, and the database holds both revoked.
func (r *rig) wantLinksEnded(what string, res TenantResult, p tenant.Pipeline) {
	r.t.Helper()
	if res.StudyLinksEnded != 1 || res.PackageLinksEnded != 1 || !strings.Contains(res.LinksText(), "1 study links and 1 download package links") {
		r.t.Errorf("%s ended %d study links and %d package links, and says %q; want one of each", what, res.StudyLinksEnded, res.PackageLinksEnded, res.LinksText())
	}
	if l, err := p.StudyLink(r.ctx, "lnk-open"); err != nil || l.Revoked.IsZero() || l.Open(time.Now()) {
		r.t.Errorf("%s: a study link the copy held open is open again: %+v, %v", what, l, err)
	}
	if k, err := p.Package(r.ctx, "pkg-open"); err != nil || k.Revoked.IsZero() {
		r.t.Errorf("%s: a package's link the copy held open is open again: %+v, %v", what, k, err)
	}
}

// TestABroughtBackCopyOpensNoLink guards the links an outsider reads by
// across every way a copy of a tenant's database is brought back: one revoked
// after the copy was made is open in the copy, so a restore, a reconcile of a
// site's own copy and an import of an export each revoke every open one, and
// report it, the restore in its audit entry too.
func TestABroughtBackCopyOpensNoLink(t *testing.T) {
	t.Run("restore", func(t *testing.T) {
		r := newRig(t, false)
		r.archive(studyFiles[:1]...)
		link, pkg := r.openLinks()
		path, _ := r.backup()
		// What the copy does not know: both are revoked after it.
		if _, err := r.p.RevokeStudyLink(r.ctx, link, time.Now(), r.audit()); err != nil {
			t.Fatal(err)
		}
		if _, err := r.p.RevokePackage(r.ctx, pkg, time.Now(), r.audit()); err != nil {
			t.Fatal(err)
		}
		_, _ = r.st.Close(), r.m.Close()
		cfg := r.restoreConfig(path, "restored")
		rep, err := Restore(r.ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		r.dataDir, r.masterAddr = cfg.DataDir, cfg.MasterAddress
		r.openMaster()
		r.openTenant()
		r.wantLinksEnded("a restore", rep.Tenants[0], r.p)
		entries, _, err := r.m.ListAudit(r.ctx, master.AuditFilter{}, master.Page{Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		said := false
		for _, e := range entries {
			said = said || strings.Contains(e.Details["links_revoked"], "lab: 1 study links, 1 package links")
		}
		if !said {
			t.Errorf("no entry of the restore says the links were revoked: %+v", entries)
		}
		var out strings.Builder
		if err := rep.Print(&out); err != nil || !strings.Contains(out.String(), rep.Tenants[0].LinksText()) {
			t.Errorf("the report does not say it: %v\n%s", err, out.String())
		}
	})
	t.Run("reconcile", func(t *testing.T) {
		r := newRig(t, false)
		r.archive(studyFiles[:1]...)
		r.openLinks()
		_, _ = r.st.Close(), r.m.Close()
		rep, err := ReconcileOnly(r.ctx, r.reconcileConfig())
		if err != nil {
			t.Fatal(err)
		}
		r.openMaster()
		r.openTenant()
		r.wantLinksEnded("a reconcile", rep.Tenants[0], r.p)
	})
	t.Run("import", func(t *testing.T) {
		r := newRig(t, false)
		r.archive(studyFiles[:1]...)
		r.openLinks()
		path, _, key := r.export()
		tg := newTarget(t, r)
		rep, err := tg.importInto(r, path, key, false)
		if err != nil {
			t.Fatal(err)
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
		r.wantLinksEnded("an import", rep.Result, st.(tenant.Pipeline))
	})
}
