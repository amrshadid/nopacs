// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/settings"
)

// TestBackupDirectorySettings guards the settings of the scheduled backups
// as they are changed: none is scheduled without a directory, nor the
// directory taken away while one is; the directory lies apart from every
// storage and import root, from either side of the change, which its disk
// being away does not hinder; and only the
// installation's admin reads its path, which no audit entry, no line of the
// log and no refusal holds.
func TestBackupDirectorySettings(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	set := func(name, value string) outcome {
		return call(f.as(f.instAdmin).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: name, Scope: installation(), Value: value}})
	}
	unset := func(name string) outcome {
		return call(f.as(f.instAdmin).settings.UnsetSetting, &v1.UnsetSettingRequest{Name: name, Scope: installation()})
	}
	const pre = connect.CodeFailedPrecondition
	dir := filepath.Join(f.dir, "backups")
	if err := os.Symlink(f.root, filepath.Join(f.dir, "fast-alias")); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	wantCode(t, "an interval with no directory", set(settings.BackupInterval, "1d"), pre, settings.BackupDirectory)
	wantCode(t, "a relative directory", set(settings.BackupDirectory, "backups"), connect.CodeInvalidArgument, "setting.value")
	for what, path := range map[string]string{
		"in a storage root":           filepath.Join(f.root, "backups"),
		"around a storage root":       filepath.Dir(f.root),
		"in a storage root by a link": filepath.Join(f.dir, "fast-alias", "backups"),
		"whose parent is missing":     filepath.Join(f.dir, "not-mounted", "backups"),
	} {
		o := set(settings.BackupDirectory, path)
		wantCode(t, "a directory "+what, o, pre, "")
		if strings.Contains(o.err.Error(), f.dir) {
			t.Errorf("the refusal of a directory %s holds its path: %v", what, o.err)
		}
	}
	if o := set(settings.BackupDirectory, dir); o.err != nil {
		t.Fatal(o.err)
	}
	if o := set(settings.BackupInterval, "1d"); o.err != nil {
		t.Fatal(o.err)
	}
	wantCode(t, "the directory emptied", set(settings.BackupDirectory, ""), pre, settings.BackupInterval)
	wantCode(t, "the directory unset", unset(settings.BackupDirectory), pre, settings.BackupInterval)
	wantCode(t, "a storage root around it", set(settings.StorageDirectoryRoots, "fast="+f.root+"\nall="+dir), pre, settings.BackupDirectory)
	wantCode(t, "an import root in it", set(settings.ImportRoots, "in="+dir), pre, settings.BackupDirectory)

	// Its disk away, another root may still be made: only that they lie
	// apart is asked.
	disk := filepath.Join(f.dir, "disk")
	if err := os.Mkdir(disk, 0o700); err != nil {
		t.Fatal(err)
	}
	if o := set(settings.BackupDirectory, filepath.Join(disk, "backups")); o.err != nil {
		t.Fatal(o.err)
	}
	if err := os.Remove(disk); err != nil {
		t.Fatal(err)
	}
	for _, days := range []string{"1d", "0"} {
		if o := set(settings.BackupInterval, days); o.err != nil {
			t.Fatal(o.err)
		}
		if o := set(settings.StorageDirectoryRoots, "fast="+f.root+"\nmore="+filepath.Join(f.dir, "more")); o.err != nil {
			t.Errorf("a storage root with the backup disk away and an interval of %s: %v", days, o.err)
		}
		if o := set(settings.ImportRoots, "in="+filepath.Join(f.dir, "in-"+days)); o.err != nil {
			t.Errorf("an import root with the backup disk away and an interval of %s: %v", days, o.err)
		}
		wantCode(t, "an import root around it, its disk away", set(settings.ImportRoots, "in="+disk), pre, settings.BackupDirectory)
	}
	for name, value := range map[string]string{settings.BackupDirectory: dir, settings.BackupInterval: "1d"} {
		if o := set(name, value); o.err != nil {
			t.Fatal(o.err)
		}
	}

	get := func(c caller) string {
		o := call(f.as(c).settings.GetSetting, &v1.GetSettingRequest{Name: settings.BackupDirectory, Scope: installation()})
		if o.err != nil {
			t.Fatal(o.err)
		}
		return o.res.(*v1.GetSettingResponse).GetSetting().GetValue()
	}
	if got := get(f.instAdmin); got != dir {
		t.Errorf("the installation's admin reads %q, want the path", got)
	}
	if got := get(f.instReader); got != "" {
		t.Errorf("a reader on the installation reads %q, want nothing", got)
	}
	defs := call(f.as(f.instReader).settings.ListSettingDefinitions, &v1.ListSettingDefinitionsRequest{Scope: installation()})
	if defs.err != nil || strings.Contains(defs.res.(*v1.ListSettingDefinitionsResponse).String(), dir) {
		t.Errorf("the definitions a reader lists hold the path, or: %v", defs.err)
	}
	if o := unset(settings.BackupInterval); o.err != nil {
		t.Error(o.err)
	}
	if o := unset(settings.BackupDirectory); o.err != nil {
		t.Error(o.err)
	}
	f.flush()
	for _, e := range f.masterLog() {
		for _, d := range e.Details {
			if strings.Contains(d, dir) {
				t.Errorf("an audit entry holds the path: %+v", e)
			}
		}
	}
	if strings.Contains(f.log.String(), dir) {
		t.Error("the log holds the path")
	}
}
