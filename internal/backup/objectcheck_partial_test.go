// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// heldOf returns every instance the rig's tenant holds, each with its
// series' labels.
func (r *rig) heldOf(t *testing.T) ([]tenant.SeriesInstance, []label.Path) {
	t.Helper()
	page, err := r.p.ListSeries(r.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	var held []tenant.SeriesInstance
	var paths []label.Path
	for _, s := range page.Items {
		p := label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label}
		ins, _, err := r.p.ListHeldInstances(r.ctx, p, master.Page{Limit: 1000})
		if err != nil {
			t.Fatal(err)
		}
		for _, in := range ins {
			held, paths = append(held, in), append(paths, p)
		}
	}
	return held, paths
}

// TestTheCheckNeverCallsAllWhatItDidNotReach guards the check's count of
// what it reached, on the machine's own clock (no test clock for the
// check): the instances were archived on a clock ahead of this machine's,
// so the check's job holds none of them, and the restore ends with the
// installation restored and an error of kind Precondition
// (ErrObjectsNotWhole) counting every instance the catalog holds as not
// reached; the report says so and never that all were checked.
func TestTheCheckNeverCallsAllWhatItDidNotReach(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles[:3]...)
	held, _ := r.heldOf(t)
	path, _ := r.backup()
	_ = r.st.Close()
	_ = r.m.Close()

	cfg := r.restoreConfig(path, "restored")
	cfg.seams.checkNow = nil
	rep, err := Restore(r.ctx, cfg)
	if !errors.Is(err, ErrObjectsNotWhole) || fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "not reached") {
		t.Fatalf("the restore whose check reached nothing answered %v, want ErrObjectsNotWhole saying what it did not reach", err)
	}
	if id, err := installation.ReadInstallationID(cfg.DataDir); err != nil || id != r.id || Interrupted(cfg.DataDir) {
		t.Fatalf("the installation is not restored: id %q (%v), marker %v", id, err, Interrupted(cfg.DataDir))
	}
	o := rep.Tenants[0].Objects
	if o.NotChecked != int64(len(held)) || o.Checked+o.Unanswered+o.NotChecked != int64(len(held)) || o.Whole() {
		t.Fatalf("the check found %+v, want the %d instances held counted, those it did not reach as not reached", o, len(held))
	}
	var out strings.Builder
	if err := rep.Print(&out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if strings.Contains(text, "objects: all") || !strings.Contains(text, "the catalog counts NOT reached") || !strings.Contains(text, "Not reached") {
		t.Fatalf("the report of a check that reached nothing does not say so:\n%s", text)
	}
}

// TestAnObjectTheStorageDoesNotAnswerForDoesNotStopTheRestore guards the
// check of a storage that fails to answer for some objects (a permission
// error, an S3 error), on each database type: the restore goes on past
// them, ends with the installation restored and an error of kind
// Precondition (ErrObjectsNotWhole) counting them not answered, and the
// report names their series, never their keys, and no finding is made of
// them.
func TestAnObjectTheStorageDoesNotAnswerForDoesNotStopTheRestore(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permissions do not stop this user's reads here")
	}
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		r.archive(studyFiles[:3]...)
		held, paths := r.heldOf(t)
		path, _ := r.backup()
		copyRoot := filepath.Join(filepath.Dir(r.dataDir), "copy")
		copyTree(t, r.root, copyRoot)
		_ = r.st.Close()
		_ = r.m.Close()
		// Every object of the first instance's series, behind a directory
		// this user may not search once the rebuild has read the manifests.
		locked := filepath.Dir(filepath.Join(copyRoot, "lab", filepath.FromSlash(held[0].Key)))
		var inLocked int64
		for i, in := range held {
			if filepath.Dir(filepath.Join(copyRoot, "lab", filepath.FromSlash(in.Key))) == locked && paths[i] == paths[0] {
				inLocked++
			}
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) }) // #nosec G302 -- the test's own directory, given back its mode.

		cfg := r.restoreConfig(path, "restored")
		cfg.Relocation = Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: copyRoot}}}
		cfg.seams.beforeCheck = func() {
			if err := os.Chmod(locked, 0); err != nil {
				t.Error(err)
			}
		}
		rep, err := Restore(r.ctx, cfg)
		if !errors.Is(err, ErrObjectsNotWhole) || fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "did not answer for") {
			t.Fatalf("the restore whose storage did not answer for some objects answered %v, want ErrObjectsNotWhole counting them", err)
		}
		if id, err := installation.ReadInstallationID(cfg.DataDir); err != nil || id != r.id || Interrupted(cfg.DataDir) {
			t.Fatalf("the installation is not restored: id %q (%v), marker %v", id, err, Interrupted(cfg.DataDir))
		}
		o := rep.Tenants[0].Objects
		if o.Unanswered != inLocked || o.Checked != int64(len(held))-inLocked || o.Bad() != 0 || o.NotChecked != 0 ||
			len(o.UnansweredAt) != 1 || o.UnansweredAt[0].Path != paths[0] || o.UnansweredAt[0].Finding != "" {
			t.Fatalf("the check found %+v, want %d unanswered in the series %v and the others checked", o, inLocked, paths[0])
		}
		var out strings.Builder
		if err := rep.Print(&out); err != nil {
			t.Fatal(err)
		}
		text := out.String()
		want := "unanswered storage main, series " + paths[0].Patient + "/" + paths[0].Study + "/" + paths[0].Series + "\n"
		if strings.Contains(text, "objects: all") || !strings.Contains(text, want) || strings.Contains(text, held[0].Key) {
			t.Fatalf("the report does not name the series not answered for (want %q), or names a key:\n%s", want, text)
		}
	})
}
