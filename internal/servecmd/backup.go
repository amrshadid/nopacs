// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/fileerr"
	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/snapshot"
)

// Backup returns the "backup" command, whose commands run on this machine:
// create and restore with the server stopped, and verify, which writes
// nothing.
func Backup(opts Options) *cobra.Command {
	opts = opts.withDefaults()
	cmd := &cobra.Command{
		Use:   "backup",
		Short: "Back up the installation, check a backup, or restore one, on this machine",
		Long: `Back up what the archive cannot make again from its storages (the master
database and each tenant's, without the catalog), encrypted with the
installation key file; check such a backup whole without writing anything; or
restore it into an empty data directory.

All run on this machine; create and restore with the server stopped. The
catalog is never in a backup: a restore rebuilds it from the storages.`,
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(backupCreate(opts), backupVerify(opts), backupRestore(opts))
	return cmd
}

// backupVerify returns "backup verify".
func backupVerify(opts Options) *cobra.Command {
	var keyFile string
	cmd := &cobra.Command{
		Use:   "verify FILE",
		Short: "Check a backup whole, writing nothing",
		Long: `Read the backup FILE whole and check it as a restore does before it writes
anything: every chunk authenticated with the installation key file, the
layout and every count of every line, each section's SHA-256 against the
footer, the end of the file, and each section's schema version against the
versions this nopacs restores. Nothing is written anywhere; the server may run.

It prints what the backup holds and what a restore of it could not bring
back. It does not read the storages: what a restore would find there (the
correction records, the owner records) is checked by the restore.

The key file is --key-file, or the key of the data directory --data-dir (or
NOPACS_DATA_DIR) names.`,
		Example: `  nopacs-server backup verify /backups/nopacs-2026-11-22.backup --key-file /safe/nopacs.key`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if keyFile == "" {
				dir, err := dataDir(cmd, opts.Getenv)
				if err != nil {
					return fault.New(fault.Invalid, "give the key file the backup was made with (--key-file), or the data directory that holds it")
				}
				keyFile = filepath.Join(dir, KeyFileName)
			}
			return runBackupVerify(opts, args[0], keyFile)
		},
	}
	cmd.Flags().StringVar(&keyFile, "key-file", "", "the installation key file the backup was made with; default the data directory's")
	return cmd
}

// runBackupVerify checks the backup in file with the key file at keyFile
// and prints what it found.
func runBackupVerify(opts Options, file, keyFile string) error {
	keys, err := secret.LoadKeyFile(keyFile)
	if err != nil {
		return err
	}
	f, err := os.Open(file) // #nosec G304 -- the file a person named on the command line.
	if err != nil {
		return fault.Wrap(fault.Invalid, err, "the backup "+file+" cannot be opened"+fileerr.Why(err))
	}
	defer func() { _ = f.Close() }()
	v, err := backup.Verify(f, keys)
	if err != nil {
		return err
	}
	if err := v.CheckVersions(); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The backup %s of installation %s, made at %s, is whole: every chunk opened with the key file,\n"+
		"every line in its layout and every count right, each section's SHA-256 the footer's, nothing after the footer,\n"+
		"and every schema version one this nopacs restores. Nothing was written.\n",
		file, output.Clean(v.Header.Installation), v.Header.Time.UTC().Format(time.RFC3339))
	for i, s := range v.Sums {
		name := "master"
		if s.Tenant != "" {
			name = "tenant " + output.Clean(s.Tenant)
		}
		p := v.Ends[i].Point
		fmt.Fprintf(&b, "  %-24s as of %s: %d tables, %d rows (schema version %d), SHA-256 %s\n", name,
			p.SnapshotTime.UTC().Format(time.RFC3339), s.Tables, s.Rows, p.SchemaVersion, s.SHA256)
	}
	for _, l := range v.Lost {
		var files int64
		for _, r := range l.Receptions {
			files += r.Files
		}
		fmt.Fprintf(&b, "  a restore of tenant %s could not bring back %d files of unfinished receptions, nor the bytes of %d held\n"+
			"    quarantined files, which were in incoming\n", output.Clean(l.Tenant), files, l.QuarantineFiles)
	}
	b.WriteString("The storages were not read: a restore checks their owner records and correction records.\n")
	_, err = io.WriteString(opts.Stdout, b.String())
	return err
}

// backupCreate returns "backup create".
func backupCreate(opts Options) *cobra.Command {
	var out, masterEnv string
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Write an encrypted backup of the installation to a file",
		Long: `Write an encrypted backup of the installation in the data directory to --out:
the master database and every tenant's, each read as of one moment, without
the catalog. It opens only with the installation key file.

The server must be stopped: the command takes the data directory's lock. The
file is written beside --out and renamed over it only once it is whole, so a
failed backup leaves nothing. A tenant whose database does not answer fails
the backup: a backup is of the whole installation or nothing.

The data directory is --data-dir, or NOPACS_DATA_DIR.`,
		Example: `  nopacs-server backup create --data-dir /var/lib/nopacs --out /backups/nopacs-2026-11-22.backup`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := dataDir(cmd, opts.Getenv)
			if err != nil {
				return err
			}
			if out == "" {
				return fault.New(fault.Invalid, "--out is required: the file to write the backup to")
			}
			return runBackupCreate(cmd.Context(), opts, dir, masterEnv, out)
		},
	}
	cmd.Flags().StringVar(&out, "out", "", "the file to write the backup to")
	cmd.Flags().StringVar(&masterEnv, "master-env", "", "the name of an environment variable holding the master database's address, when it is not SQLite in the data directory")
	return cmd
}

// runBackupCreate writes the backup of the installation in dir to out.
func runBackupCreate(ctx context.Context, opts Options, dir, masterEnv, out string) (err error) {
	if err := checkMade(dir, masterEnv); err != nil {
		return err
	}
	lock, err := installation.TakeLock(dir)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	// Again under the lock: a restore or a reconcile interrupted since the
	// first look left its marker, and a backup of its databases would copy
	// them loaded or reconciled part way.
	if err := backup.CheckNotInterrupted(dir); err != nil {
		return err
	}
	keys, err := secret.LoadKeyFile(filepath.Join(dir, KeyFileName))
	if err != nil {
		return err
	}
	address, _, err := masterAddress(dir, masterEnv, opts.Getenv)
	if err != nil {
		return err
	}
	m, err := driver.OpenMaster(ctx, address)
	if err != nil {
		return err
	}
	defer func() { _ = m.Close() }()
	if err := checkNotEmpty(ctx, m); err != nil {
		return err
	}
	if err := checkIdentity(ctx, m, dir); err != nil {
		return err
	}
	if err := checkKeyFile(ctx, m, dir, keys); err != nil {
		return err
	}
	id, err := installation.ReadInstallationID(dir)
	if err != nil {
		return err
	}
	tenants, closeAll, err := backup.OpenTenants(ctx, m, keys, dir)
	if err != nil {
		return err
	}
	defer closeAll()
	sm, ok := m.(snapshot.Database)
	if !ok {
		return fault.New(fault.Internal, "this master database type cannot be backed up")
	}
	stage, err := os.CreateTemp(filepath.Dir(out), "."+filepath.Base(out)+".*.partial")
	if err != nil {
		return fault.Wrap(fault.Invalid, err, "the backup cannot be written beside "+out)
	}
	defer func() {
		if err != nil {
			_ = stage.Close()
			_ = os.Remove(stage.Name())
		}
	}()
	if err := stage.Chmod(0o600); err != nil {
		return fault.Wrap(fault.Internal, err, "the backup's file cannot be made private")
	}
	sum, err := backup.Create(ctx, backup.CreateConfig{Installation: id, Keys: keys, Master: sm, Tenants: tenants, Out: stage})
	if err != nil {
		return err
	}
	if err := stage.Sync(); err != nil {
		return fault.Wrap(fault.Internal, err, "the backup cannot be written to disk")
	}
	if err := stage.Close(); err != nil {
		return fault.Wrap(fault.Internal, err, "the backup cannot be written to disk")
	}
	if err := os.Rename(stage.Name(), out); err != nil {
		return fault.Wrap(fault.Internal, err, "the backup cannot be renamed to "+out)
	}
	return printSummary(opts, out, sum)
}

// printSummary says what the backup holds and how to check it.
func printSummary(opts Options, out string, sum backup.Summary) error {
	w := opts.Stdout
	_, err := fmt.Fprintf(w, "Wrote a backup of installation %s to %s: %d bytes, SHA-256 %s, key version %d.\n",
		sum.Installation, out, sum.Size, hex.EncodeToString(sum.SHA256), sum.KeyVersion)
	for _, s := range sum.Sections {
		name := "master"
		if s.Tenant != "" {
			name = "tenant " + s.Tenant
		}
		if _, err := fmt.Fprintf(w, "  %-24s as of %s: %d tables, %d rows, SHA-256 %s\n", name,
			s.Point.SnapshotTime.Format("2006-01-02T15:04:05.000000Z07:00"), s.Tables, s.Rows, s.SHA256); err != nil {
			return err
		}
	}
	if err == nil {
		_, err = fmt.Fprintln(w, "It opens only with the installation key file; keep a copy of that file apart from the backup.")
	}
	return err
}

// backupRestore returns "backup restore".
func backupRestore(opts Options) *cobra.Command {
	var keyFile, masterEnv, scratch string
	var takeOver, reconcileOnly, skipObjects, dryRun bool
	var roots, endpoints, buckets, leave []string
	cmd := &cobra.Command{
		Use:   "restore FILE | --reconcile-only",
		Short: "Restore a backup into an empty data directory, or reconcile databases a site restored itself",
		Long: `Restore the backup FILE into the data directory, which must be absent, empty,
or hold only the key file. The server must not run: the restore takes the
data directory's lock, so neither a server nor a second restore runs on it.

The whole file is read and checked first (every chunk authenticated, every
section's SHA-256 against the footer, every schema version one this nopacs
knows); nothing is written if any of it fails. Then each database is loaded
and brought to this version's schema, and every key is suspended: a key
revoked after the backup would otherwise work again. The scheduled backups
are turned off (backup.interval 0), and backup.directory or the backup bucket
is removed from the configuration: a copy running beside the installation it
was made from would remove that one's backups from the place both name. The
last lines say what it was and how to set it again. To give a holder a
working key, the local operator rotates it on this machine's socket (nopacs key
rotate ID); the successor holds the same grants and is not suspended.

Each tenant is then reconciled with its storages: their owner records taken,
the correction records read, the catalog rebuilt from the storages, a new
event history begun. A correction record is not trusted alone: one with no
row in the backup becomes an unresolved correction an admin decides (a delete
holds its data, never purged nor undone by its record), and one that
disagrees with the backup's row leaves the row as it is and is reported.
What could not be brought back is printed, per tenant.

Every storage's owner record is read before anything of the restore's own
is written. One that names another installation was taken over by it (a
hand-off, or a restore of its own), which writes it now: that tenant is left
fenced (read only, serving no data), not reconciled, and the report names
it; the others are restored. --take-over, which takes every storage, is for
a claim known to be stale only. One that names another tenant, or this
installation at a later generation than the backup's, says a restore since
took the storage over: the restore refuses before writing anything; stop
whatever uses it, then give --take-over. One that is not the record the
backup's database wrote there, or none where it wrote one, says this is
another copy of the storage, such as the original the live installation
still writes: point the storage at its own copy. A tenant moved or fenced in the
backup stays so after --take-over until nopacs tenant reclaim. A rebuild the
backup holds not ended is canceled.

The installation's id is written last. A restore stopped half way leaves a
data directory the server refuses to start on, with a marker saying a restore
was interrupted: remove the data directory's contents except the key file
(and empty the Postgres schemas it filled), then run the restore again.

The key file is --key-file, or the data directory's key. A tenant on Postgres
is restored into the database its address names, which must be empty, and its
catalog is rebuilt in --scratch-schema, which must exist.

With --reconcile-only, no FILE is read: the site has restored the databases
itself, by its own point-in-time recovery (a Postgres recovery to a moment, a
copy of the SQLite files, a volume snapshot), into the installation in
place: its key file in the data directory (or --key-file), the master where
the data directory or --master-env says, each tenant's database at the
address the master holds. Each is brought to this version's schema, and the
same reconcile as after a restore runs: every key suspended, the scheduled backups
turned off and their directory or bucket removed from the settings, each
tenant's storages taken over, the correction records newer than the restored rows
applied, the catalog rebuilt from the storages, a new event history begun.
It refuses a data directory a server or a restore runs on (the lock), an
empty database, a master with no installation id or whose key check the key
file does not open (before anything is migrated), and one made from another
baseline schema. A tenant one of whose storages another installation's
owner record names is not reconciled: it is left fenced (read only), its
storages untouched, and the report names it; the others are reconciled. A
quarantined file whose bytes are in incoming whole is kept. A reconcile
stopped half way leaves a marker the server refuses to start on; run it
again.

Each storage is read where the restored databases name it: a directory
storage under the root storage.directory-roots names by absolute path, an S3
storage at its endpoint and bucket. Neither can be changed once the server
runs, so a restore on a machine that still reaches the original storages
would read them and take their owner records, fencing the live installation.
To restore onto copies, name them: --directory-root NAME=PATH gives the root
NAME the path of its copy; --s3-endpoint URL=URL moves an endpoint the
installation lists, and every S3 storage at it, to another; --s3-bucket
TENANT/STORAGE=BUCKET gives one S3 storage another bucket. Each is repeatable,
checked against the backup before anything is written (a name it does not
hold is refused), applied to the restored databases before any owner record
or storage is read, kept by the restored installation, named in the report
and in the restore's audit entry. Once any is given, every storage of every
tenant must be pointed at a copy, or named with --leave-storage
TENANT/STORAGE to be read where the backup names it; a storage left out is
refused by name, before anything is written. A replica and a primary with
replicas are pointed at copies the same way. With --reconcile-only too.

A running server renews a liveness record beside each storage's owner record
once a minute. A storage whose owner record the restore would take without
--take-over, and that holds a liveness record of this installation not
marked stopped (a server that stops cleanly marks its last one), is
watched for three minutes, whatever time the record carries, before
anything is written: renewed meanwhile, it is written by a
running server of this installation, and the restore refuses, naming it,
rather than take it and fence that server's tenant. Stop that server, or
point the restore at copies; give --take-over only when no server writes it.

--dry-run reads the backup with the key file and writes nothing: no data
directory is made, no database loaded, no owner record written, and each
storage is opened for reading only. It prints, for each tenant and each
storage, the place the restore would read it at (with "was" naming the
backup's place when a copy is given), whether that place answers, the owner
record found there (installation, tenant, generation, or none), and what the
restore would do with it: take it over at the generation named, leave it and
the tenant fenced, or refuse, and why. It checks the file, the flags and the
storages as the restore does, with the restore's refusals and exit status for
those; it does not open the databases the restore would load, so it cannot
meet a refusal that needs one or the lock: a Postgres master that is not
empty or does not answer, the data directory locked by another process, a
tenant database that does not open, a setting the master refuses. It reads
the storages' rows as the backup holds them, before the restore migrates
them. 0 says the restore would proceed as far as those checks go. Read it
before every restore on a machine that may reach the live storages.

After each tenant's catalog is rebuilt, every object it names is asked for
by its size on the storage its reads go to (a stat or an S3 HEAD, not a
read; a replica's copy is not asked). An object missing or of another size
is named in the report by its series' labels and recorded as a scrub finding
that marks its instance; an object its storage does not answer for, and an
instance the check did not reach, are counted as not checked. Any of these
leaves the installation restored, and the command then exits non-zero. The
bytes, and the replicas' copies, are read by a scrub of every storage the
restore queues to run when the server starts (none when scrub.interval is
0: run nopacs job scrub). --skip-object-check leaves the check out, for an
operator who will run a scrub.

The data directory is --data-dir, or NOPACS_DATA_DIR.`,
		Example: `  nopacs-server backup restore /backups/nopacs-2026-11-22.backup --data-dir /var/lib/nopacs --key-file /safe/nopacs.key
  nopacs-server backup restore /backups/nopacs-2026-11-22.backup --data-dir /srv/test/nopacs --key-file /safe/nopacs.key --directory-root fast=/srv/test/archive-copy
  MASTER_DB='postgres://...' nopacs-server backup restore --reconcile-only --data-dir /var/lib/nopacs --master-env MASTER_DB --scratch-schema rebuild`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := dataDir(cmd, opts.Getenv)
			if err != nil {
				return err
			}
			moved, err := parseRelocation(roots, endpoints, buckets, leave)
			if err != nil {
				return err
			}
			run := restoreRun{dir: dir, keyFile: keyFile, masterEnv: masterEnv, scratch: scratch, takeOver: takeOver, relocation: moved,
				skipObjects: skipObjects}
			if dryRun && reconcileOnly {
				return fault.New(fault.Invalid, "--dry-run reads a backup FILE and says what its restore would do; --reconcile-only reads none: "+
					"give one or the other")
			}
			if reconcileOnly {
				if len(args) != 0 {
					return fault.New(fault.Invalid, "--reconcile-only reads no backup: give no FILE, or leave out --reconcile-only to restore FILE")
				}
				return runReconcileOnly(cmd.Context(), opts, run)
			}
			if len(args) != 1 {
				return fault.New(fault.Invalid, "give the backup FILE to restore, or --reconcile-only for databases the site restored itself")
			}
			if dryRun {
				return runBackupRestoreDry(cmd.Context(), opts, args[0], run)
			}
			return runBackupRestore(cmd.Context(), opts, args[0], run)
		},
	}
	cmd.Flags().StringVar(&keyFile, "key-file", "", "the installation key file the backup was made with; default the data directory's")
	cmd.Flags().StringVar(&masterEnv, "master-env", "", "the name of an environment variable holding the address of the empty database to restore the master into (with --reconcile-only, of the master the site restored), when it is not SQLite in the data directory")
	cmd.Flags().StringVar(&scratch, "scratch-schema", "", "the Postgres schema the catalog of a tenant on Postgres is rebuilt in")
	cmd.Flags().BoolVar(&takeOver, "take-over", false, "take a storage over even when its owner record names another installation or tenant, a later generation than the backup's (or the restored database's), or a record that database did not write there, or when it holds none where that database wrote one; for another installation's, only when its claim is known to be stale; it also skips the three-minute watch for a running server's liveness record")
	cmd.Flags().BoolVar(&reconcileOnly, "reconcile-only", false, "read no backup: reconcile the databases the site restored itself, in place, with the storages")
	cmd.Flags().StringArrayVar(&roots, "directory-root", nil, "NAME=PATH: read the directory storages under the root NAME at PATH, a copy, and keep reading them there (repeatable)")
	cmd.Flags().StringArrayVar(&endpoints, "s3-endpoint", nil, "URL=URL: move an S3 endpoint the installation lists, and every S3 storage at it, to another, a copy's (repeatable)")
	cmd.Flags().StringArrayVar(&buckets, "s3-bucket", nil, "TENANT/STORAGE=BUCKET: read the S3 storage STORAGE of TENANT in BUCKET, a copy (repeatable)")
	cmd.Flags().StringArrayVar(&leave, "leave-storage", nil, "TENANT/STORAGE: with copies named, read this storage where the backup names it, on purpose (repeatable)")
	cmd.Flags().BoolVar(&skipObjects, "skip-object-check", false, "do not ask each object the rebuilt catalog names for its size on its storage; run a scrub instead")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "write nothing: print where each storage would be read, the owner record there, and what the restore would do with it")
	return cmd
}

// restoreRun is what a restore or a reconcile was given on its command
// line.
type restoreRun struct {
	dir, keyFile, masterEnv, scratch string
	takeOver, skipObjects            bool
	relocation                       backup.Relocation
}

// parseRelocation reads the values of --directory-root (NAME=PATH),
// --s3-endpoint (URL=URL), --s3-bucket (TENANT/STORAGE=BUCKET) and
// --leave-storage (TENANT/STORAGE); the restore checks each against the
// backup.
func parseRelocation(roots, endpoints, buckets, leave []string) (backup.Relocation, error) {
	var out backup.Relocation
	for _, v := range leave {
		tenantName, storage, ok := strings.Cut(v, "/")
		if !ok || tenantName == "" || storage == "" || strings.Contains(storage, "/") {
			return out, fault.New(fault.Invalid, "--leave-storage is TENANT/STORAGE, such as lab1/cloud: a storage to read where the backup names it")
		}
		out.Leave = append(out.Leave, backup.StorageRef{Tenant: tenantName, Storage: storage})
	}
	for _, v := range roots {
		name, path, ok := strings.Cut(v, "=")
		if !ok || name == "" || path == "" {
			return out, fault.New(fault.Invalid, "--directory-root is NAME=PATH, such as fast=/srv/archive-copy: the root's name and the absolute path of its copy")
		}
		out.Roots = append(out.Roots, settings.DirectoryRoot{Name: name, Path: path})
	}
	for _, v := range endpoints {
		// An endpoint holds no "=": it is a URL with no path, query or
		// fragment (tenant.NormalizeEndpoint).
		from, to, ok := strings.Cut(v, "=")
		if !ok || from == "" || to == "" {
			return out, fault.New(fault.Invalid, "--s3-endpoint is URL=URL, such as https://s3.example.org=https://s3-copy.example.org: "+
				"an endpoint the installation lists, then the one to read instead")
		}
		out.Endpoints = append(out.Endpoints, backup.EndpointMove{From: from, To: to})
	}
	for _, v := range buckets {
		ref, bucket, ok := strings.Cut(v, "=")
		tenantName, storage, ok2 := strings.Cut(ref, "/")
		if !ok || !ok2 || tenantName == "" || storage == "" || bucket == "" {
			return out, fault.New(fault.Invalid, "--s3-bucket is TENANT/STORAGE=BUCKET, such as lab1/cloud=archive-copy: the S3 storage, then the "+
				"bucket of its copy")
		}
		out.Buckets = append(out.Buckets, backup.BucketMove{Tenant: tenantName, Storage: storage, Bucket: bucket})
	}
	return out, nil
}

// runReconcileOnly reconciles the installation in run.dir, whose databases
// the site restored by its own point-in-time recovery, with its storages.
func runReconcileOnly(ctx context.Context, opts Options, run restoreRun) error {
	keyFile := run.keyFile
	if keyFile == "" {
		keyFile = filepath.Join(run.dir, KeyFileName)
	}
	keys, err := secret.LoadKeyFile(keyFile)
	if err != nil {
		return err
	}
	address, _, err := masterAddress(run.dir, run.masterEnv, opts.Getenv)
	if err != nil {
		return err
	}
	rep, err := backup.ReconcileOnly(ctx, backup.ReconcileConfig{Keys: keys, DataDir: run.dir, MasterAddress: address, Scratch: run.scratch,
		TakeOver: run.takeOver, IncomingRoot: filepath.Join(run.dir, IncomingDirName), Relocation: run.relocation, SkipObjectCheck: run.skipObjects})
	return printRestore(opts, run.dir, rep, err)
}

// runBackupRestore restores file into run.dir.
func runBackupRestore(ctx context.Context, opts Options, file string, run restoreRun) error {
	keyFile := run.keyFile
	if keyFile == "" {
		keyFile = filepath.Join(run.dir, KeyFileName)
	}
	abs, err := filepath.Abs(keyFile)
	if err != nil {
		return fault.Wrap(fault.Invalid, err, "the key file "+keyFile+" is not a usable path")
	}
	keys, err := secret.LoadKeyFile(abs)
	if err != nil {
		return err
	}
	address, _, err := masterAddress(run.dir, run.masterEnv, opts.Getenv)
	if err != nil {
		return err
	}
	rep, err := backup.Restore(ctx, backup.RestoreConfig{File: file, Keys: keys, KeyFile: abs, DataDir: run.dir, MasterAddress: address,
		Scratch: run.scratch, TakeOver: run.takeOver, Relocation: run.relocation, SkipObjectCheck: run.skipObjects})
	return printRestore(opts, run.dir, rep, err)
}

// runBackupRestoreDry says what a restore of file into run.dir would do,
// writing nothing (backup.DryRun): the plan on standard output, and the
// restore's refusal, when it would refuse, as the command's error.
func runBackupRestoreDry(ctx context.Context, opts Options, file string, run restoreRun) error {
	keyFile := run.keyFile
	if keyFile == "" {
		keyFile = filepath.Join(run.dir, KeyFileName)
	}
	abs, err := filepath.Abs(keyFile)
	if err != nil {
		return fault.Wrap(fault.Invalid, err, "the key file "+keyFile+" is not a usable path")
	}
	keys, err := secret.LoadKeyFile(abs)
	if err != nil {
		return err
	}
	// Refused as the restore refuses it: a --master-env naming no variable.
	if _, _, err := masterAddress(run.dir, run.masterEnv, opts.Getenv); err != nil {
		return err
	}
	plan, err := backup.DryRun(ctx, backup.RestoreConfig{File: file, Keys: keys, KeyFile: abs, DataDir: run.dir, TakeOver: run.takeOver,
		Relocation: run.relocation})
	if plan.Installation != "" {
		if perr := plan.Print(opts.Stdout); perr != nil {
			return perr
		}
	}
	return err
}

// printRestore prints the report of a restore or a reconcile that ended
// with err: on standard error as one that did not finish, unless it
// finished with objects its check found wrong (backup.ErrObjectsNotWhole),
// which is printed as finished, with how to start the server, before err
// is returned.
func printRestore(opts Options, dir string, rep backup.Report, err error) error {
	if err != nil && !errors.Is(err, backup.ErrObjectsNotWhole) {
		if rep.Installation != "" {
			rep.Stopped = true
			_ = rep.Print(opts.Stderr)
		}
		return err
	}
	if perr := rep.Print(opts.Stdout); perr != nil {
		return perr
	}
	if _, perr := fmt.Fprintf(opts.Stdout, "\nStart the server with:\n  nopacs-server serve --data-dir %s\n", dir); perr != nil {
		return perr
	}
	if again := rep.BackupsStopped.Commands(); again != "" {
		if _, perr := fmt.Fprintf(opts.Stdout, "\nThis installation makes no backups of its own now. Once the one it was restored from no longer runs, or with\n"+
			"another place for them, set them up again with:\n%s", again); perr != nil {
			return perr
		}
	}
	return err
}
