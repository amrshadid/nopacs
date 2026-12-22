// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/servecmd"
)

// TestBackupCommands guards "nopacs-server backup create", "nopacs-server backup verify"
// and "nopacs-server backup restore" on this machine: create refuses while a server
// holds the data directory and leaves no file; with the server stopped it
// writes the backup and says its size and SHA-256; verify says the backup
// is whole and that nothing was written, and refuses one cut short;
// restore into a new directory, with
// the key file given from the old one, says the keys are suspended and how
// to start the server, writes the installation's id last, and a server
// then starts on the restored directory; a second restore into it is
// refused as not empty.
func TestBackupCommands(t *testing.T) {
	dir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dir); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(filepath.Dir(dir), "inst.backup")
	running := startChild(t, "serve", "--data-dir", dir)
	waitServing(t, dir, running)
	if _, err := run(t, nil, "backup", "create", "--data-dir", dir, "--out", out); err == nil ||
		!strings.Contains(err.Error(), "another nopacs-server serve is running") {
		t.Fatalf("a backup beside a running server answered %v", err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("a refused backup left its file")
	}
	if err := running.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := <-running.done; err == nil {
		t.Fatal("the server exited cleanly after it was killed")
	}
	text, err := run(t, nil, "backup", "create", "--data-dir", dir, "--out", out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "Wrote a backup of installation") || !strings.Contains(text, "SHA-256") {
		t.Fatalf("create says:\n%s", text)
	}
	text, err = run(t, nil, "backup", "verify", out, "--data-dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"is whole", "every schema version one this nopacs restores", "Nothing was written", "master"} {
		if !strings.Contains(text, want) {
			t.Fatalf("verify does not say %q:\n%s", want, text)
		}
	}
	cut := filepath.Join(filepath.Dir(dir), "cut.backup")
	whole, err := os.ReadFile(out) // #nosec G304 -- the test's own file.
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cut, whole[:len(whole)-1], 0o600); err != nil { // #nosec G703 -- the test's own file in its own directory.
		t.Fatal(err)
	}
	if _, err := run(t, nil, "backup", "verify", cut, "--key-file", filepath.Join(dir, servecmd.KeyFileName)); err == nil ||
		!strings.Contains(err.Error(), "does not open") {
		t.Fatalf("verify of a backup cut short answered %v", err)
	}
	target := shortDir(t)
	text, err = run(t, nil, "backup", "restore", out, "--data-dir", target, "--key-file", filepath.Join(dir, servecmd.KeyFileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Restored installation", "Keys: all 0 suspended", "nopacs-server serve --data-dir " + target} {
		if !strings.Contains(text, want) {
			t.Fatalf("restore does not say %q:\n%s", want, text)
		}
	}
	a, _ := installation.ReadInstallationID(dir)
	b, err := installation.ReadInstallationID(target)
	if err != nil || a != b {
		t.Fatalf("the restored directory's id is %q (%v), want %q", b, err, a)
	}
	restored := startChild(t, "serve", "--data-dir", target)
	waitServing(t, target, restored)
	if err := restored.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := <-restored.done; err == nil {
		t.Fatal("the restored server exited cleanly after it was killed")
	}
	if _, err := run(t, nil, "backup", "restore", out, "--data-dir", target, "--key-file", filepath.Join(dir, servecmd.KeyFileName)); err == nil ||
		!strings.Contains(err.Error(), "not empty") {
		t.Fatalf("a second restore into the same directory answered %v", err)
	}
}

// TestRestoreCopyFlags guards the flags that point "nopacs-server backup
// restore" at copies of the storages: a value not in its form is refused
// naming the form, and a root or a storage to leave in place the backup's
// installation does not name is refused before the data directory is
// made; a reconcile in place takes the S3 flags too, and refuses an
// endpoint the installation does not list before it writes anything.
func TestRestoreCopyFlags(t *testing.T) {
	dir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dir); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(dir), "inst.backup")
	if _, err := run(t, nil, "backup", "create", "--data-dir", dir, "--out", file); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, servecmd.KeyFileName)
	target := filepath.Join(shortDir(t), "never")
	for _, c := range []struct {
		flag, value, want string
	}{
		{"--directory-root", "fast", "--directory-root is NAME=PATH"},
		{"--s3-endpoint", "https://s3.example.org", "--s3-endpoint is URL=URL"},
		{"--s3-bucket", "lab1=copy", "--s3-bucket is TENANT/STORAGE=BUCKET"},
		{"--directory-root", "fast=/srv/copy", "the root fast, which the backup's installation does not name; its roots are: none"},
		{"--leave-storage", "lab1", "--leave-storage is TENANT/STORAGE"},
		{"--leave-storage", "lab1/cloud", "--leave-storage names lab1/cloud, which is not a storage of the backup"},
	} {
		if _, err := run(t, nil, "backup", "restore", file, "--data-dir", target, "--key-file", key, c.flag, c.value); err == nil ||
			!strings.Contains(err.Error(), c.want) {
			t.Fatalf("restore with %s %s answered %v, want %q", c.flag, c.value, err, c.want)
		}
		if _, err := os.Stat(target); err == nil {
			t.Fatalf("restore with %s %s, refused, made the data directory", c.flag, c.value)
		}
	}
	var stdout, stderr bytes.Buffer
	root := newRoot(servecmd.Options{Stdout: &stdout, Stderr: &stderr, Getenv: func(string) string { return "" }})
	root.SetArgs([]string{"backup", "restore", "--reconcile-only", "--data-dir", dir, "--s3-endpoint", "https://a.example.org=https://b.example.org"})
	if err := root.ExecuteContext(context.Background()); err == nil || !strings.Contains(err.Error(), "does not list in storage.s3-endpoints") {
		t.Fatalf("a reconcile with --s3-endpoint of an endpoint the installation does not list answered %v", err)
	}
	if backup.ReconcileInterrupted(dir) {
		t.Fatal("a reconcile refused for its S3 flag wrote its marker")
	}
}

// TestRestoreDryRun guards "nopacs-server backup restore --dry-run": it
// prints that nothing was written and that the restore would proceed, and
// makes no data directory; a relocation the backup does not fit is refused
// with the restore's own error, before any data directory is made; and
// --dry-run with --reconcile-only is refused, printing nothing.
func TestRestoreDryRun(t *testing.T) {
	dir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dir); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(dir), "inst.backup")
	if _, err := run(t, nil, "backup", "create", "--data-dir", dir, "--out", file); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, servecmd.KeyFileName)
	target := filepath.Join(shortDir(t), "never")
	text, err := run(t, nil, "backup", "restore", file, "--data-dir", target, "--key-file", key, "--dry-run")
	if err != nil {
		t.Fatalf("the dry run: %v\n%s", err, text)
	}
	for _, want := range []string{"Dry run of a restore of installation", "Nothing was written", "The restore would proceed"} {
		if !strings.Contains(text, want) {
			t.Fatalf("the dry run does not say %q:\n%s", want, text)
		}
	}
	if _, err := os.Stat(target); err == nil {
		t.Fatal("the dry run made the data directory")
	}
	_, dryErr := run(t, nil, "backup", "restore", file, "--data-dir", target, "--key-file", key, "--dry-run", "--directory-root", "fast=/srv/copy")
	_, realErr := run(t, nil, "backup", "restore", file, "--data-dir", target, "--key-file", key, "--directory-root", "fast=/srv/copy")
	if dryErr == nil || realErr == nil || dryErr.Error() != realErr.Error() {
		t.Fatalf("the dry run refused with %v; the restore with %v", dryErr, realErr)
	}
	if _, err := os.Stat(target); err == nil {
		t.Fatal("a refused dry run made the data directory")
	}
	var stdout, stderr bytes.Buffer
	root := newRoot(servecmd.Options{Stdout: &stdout, Stderr: &stderr, Getenv: func(string) string { return "" }})
	root.SetArgs([]string{"backup", "restore", "--reconcile-only", "--dry-run", "--data-dir", dir})
	if err := root.ExecuteContext(context.Background()); err == nil || !strings.Contains(err.Error(), "--dry-run reads a backup FILE") {
		t.Fatalf("a dry run with --reconcile-only answered %v", err)
	}
	if stdout.Len()+stderr.Len() != 0 {
		t.Fatalf("a refused dry run printed:\n%s%s", stdout.String(), stderr.String())
	}
}

// TestRestoreThatStopsSaysSo guards the report "nopacs-server backup
// restore" prints when it fails after it has read the backup: it says the
// restore did not finish, never "Restored installation", and says nothing of
// how to start the server, so an operator who reads the report and not the
// error after it does not start a server on a data directory it did not
// fill. The failure used is a data directory another process holds locked.
func TestRestoreThatStopsSaysSo(t *testing.T) {
	dir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dir); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(dir), "inst.backup")
	if _, err := run(t, nil, "backup", "create", "--data-dir", dir, "--out", file); err != nil {
		t.Fatal(err)
	}
	target := shortDir(t)
	if err := installation.EnsurePrivateDir(target); err != nil {
		t.Fatal(err)
	}
	held, err := installation.TakeLock(target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Release() })
	var stdout, stderr bytes.Buffer
	root := newRoot(servecmd.Options{Stdout: &stdout, Stderr: &stderr, Getenv: func(string) string { return "" }})
	root.SetArgs([]string{"backup", "restore", file, "--data-dir", target, "--key-file", filepath.Join(dir, servecmd.KeyFileName)})
	if err := root.ExecuteContext(context.Background()); err == nil || !strings.Contains(err.Error(), "locked by another process") {
		t.Fatalf("a restore into a locked directory answered %v", err)
	}
	report := stderr.String()
	for _, want := range []string{"did NOT finish", "What it had done when it stopped", "Keys: 0 suspended before it stopped"} {
		if !strings.Contains(report, want) {
			t.Errorf("the report of a stopped restore lacks %q:\n%s", want, report)
		}
	}
	for _, refused := range []string{"Restored installation", "nopacs-server serve", "the restore's own entry"} {
		if strings.Contains(report+stdout.String(), refused) {
			t.Errorf("the report of a stopped restore says %q:\n%s%s", refused, report, stdout.String())
		}
	}
}
