// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
)

// importFlags are the flags of "tenant import".
type importFlags struct {
	transferKey, masterEnv, dbEnv, scratch, sourceAuditKey string
	takeOver, unverifiedSource, dropUnopened               bool
}

// TenantImport returns the "tenant import" command, which runs on this
// machine with the server stopped.
func TenantImport(opts Options) *cobra.Command {
	opts = opts.withDefaults()
	var f importFlags
	cmd := &cobra.Command{
		Use:   "import FILE --transfer-key FILE",
		Short: "Load a tenant another installation exported, on this machine",
		Long: `Load the tenant another installation exported (nopacs tenant export there)
into the installation in the data directory, with its transfer key. The server
must be stopped: the command takes the data directory's lock.

The whole file is read and checked under the transfer key first; nothing is
written if any of it fails. Then the tenant's database is loaded, every sealed
value in it (the naming, UID and date secrets, the credentials of storages,
senders, nodes and webhooks, and what worklist steps, retrieves and
commitment requests hold) opened with the transfer key and sealed again with
this installation's key file, so labels, remapped UIDs and date shifts stay
the same. The tenant keeps its name and its id. An export an earlier version
made may hold values its transfer key does not open: it is refused, each
value named, and is made again by this version at the exporting installation.

When that installation cannot export again, --drop-unopened-values imports
without those values. Each is left out, and what held it cannot run without
it: a sender is turned off, a webhook paused, a node refused every retrieve, a
retrieve canceled, a commitment request ended as undelivered, a worklist step
removed. The output names each with the command that gives it again, and the
audit logs name it too. The tenant's own naming, UID and date secrets and the
credentials of its storages are never left out: an export in which one does
not open is refused.

Its storages stay where they are: this installation must list their roots
(storage.directory-roots, by the same root names) or their endpoints. Before
the tenant opens, each storage is taken over: its owner record is written
naming this installation, one generation past the export's, so the exporting
installation, started again against the same storages, fences the tenant
(read only) rather than writing beside this one. A storage whose owner record
names another installation than the exporting one, a later generation, or is
not the record the exporting database wrote there, is refused unless
--take-over is given, before any storage is taken. Every correction record is written again
under this installation's key, the catalog is rebuilt from the storages, and
a new event history begins. Keys and grants stay with the exporting
installation: give this installation's keys grants on the tenant. The
tenant's values of the settings an installation decides for its tenants
(receiver.ports, the quotas, deid.pixel-limit and every other one only an
admin of the installation sets) were the exporting installation's
allotment: they are dropped, each named in the output and in the import's
audit entry, and this installation's admin sets them anew. A setting this
version does not know (a later version's) is dropped the same way, so it
never takes effect unseen after an upgrade.

The transfer key opens the file but says nothing of who made it: anyone who
holds it can change the file and seal it again. So the exporting installation
signs the whole export (every row of the tenant's database and its audit log)
with its audit key, and the import needs --source-audit-key: the fingerprint
of that key (the SHA-256 of its public key in DER), learned from the exporting
installation itself, for example from nopacs audit public-key there piped to
openssl pkey -pubin -outform DER | sha256sum. A match proves the file is, row
for row, what the installation holding that key exported; a file signed by any
other key, or changed after the export, is refused before anything is
written. --unverified-source imports without it: the file is then checked
only against itself, which proves nothing of who made it, and the import's
audit entry and its output say so.

The tenant's audit log comes with it: the import recomputes the exporting
installation's chain from the file and checks it against the last checkpoint
that installation signed. The log is then sealed again under this
installation's key.

A tenant of the same name or id here refuses the import. An import stopped
half way leaves the tenant's database, named in the message, and no tenant:
remove it, then run the import again.

The transfer key is the file nopacs tenant export wrote, readable by its owner
alone. A tenant on Postgres is loaded into the empty schema whose address the
variable --db-env names, its catalog rebuilt in --scratch-schema.

The data directory is --data-dir, or NOPACS_DATA_DIR.`,
		Example: `  nopacs-server tenant import lab1.export --transfer-key lab1.key --source-audit-key 3f2a…e9 --data-dir /var/lib/nopacs`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := dataDir(cmd, opts.Getenv)
			if err != nil {
				return err
			}
			if f.transferKey == "" {
				return fault.New(fault.Invalid, "--transfer-key is required: the file nopacs tenant export wrote the transfer key to")
			}
			return runTenantImport(cmd.Context(), opts, dir, args[0], f)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.transferKey, "transfer-key", "", "the file holding the export's transfer key")
	fl.StringVar(&f.masterEnv, "master-env", "", "the name of an environment variable holding the master database's address, when it is not SQLite in the data directory")
	fl.StringVar(&f.dbEnv, "db-env", "", "the name of an environment variable holding the address of the empty Postgres schema to load the tenant into; without it the tenant is SQLite in the data directory")
	fl.StringVar(&f.scratch, "scratch-schema", "", "the Postgres schema a tenant on Postgres has its catalog rebuilt in")
	fl.StringVar(&f.sourceAuditKey, "source-audit-key", "", "the fingerprint of the exporting installation's audit key, learned from that installation; a file another key signed, or changed after the export, is refused (required unless --unverified-source)")
	fl.BoolVar(&f.unverifiedSource, "unverified-source", false, "import without --source-audit-key: the file is checked only against itself, which proves nothing of who made it; the import's audit entry records it")
	fl.BoolVar(&f.dropUnopened, "drop-unopened-values", false, "import without the sealed values the transfer key does not open, left by an export of an earlier version: each is named, and what held it is turned off or ended; never the tenant's own secrets or a storage's credential")
	fl.BoolVar(&f.takeOver, "take-over", false, "take a storage over even when its owner record names another installation than the exporting one, a later generation, or a record the exporting database did not write there, or when it holds none where that database wrote one")
	return cmd
}

// runTenantImport loads the export in file into the installation in dir.
func runTenantImport(ctx context.Context, opts Options, dir, file string, f importFlags) error {
	if err := checkMade(dir, f.masterEnv); err != nil {
		return err
	}
	lock, err := installation.TakeLock(dir)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	keys, err := secret.LoadKeyFile(filepath.Join(dir, KeyFileName))
	if err != nil {
		return err
	}
	key, err := secret.ReadTransferKeyFile(f.transferKey)
	if err != nil {
		return err
	}
	defer clear(key)
	address, _, err := masterAddress(dir, f.masterEnv, opts.Getenv)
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
	if err := m.Migrate(ctx); err != nil {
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
	cfg := backup.ImportConfig{File: file, TransferKey: key, Keys: keys, Installation: id, Master: m, DataDir: dir, Scratch: f.scratch, TakeOver: f.takeOver,
		Areas: tenantAreas(dir), SourceAuditKey: f.sourceAuditKey, UnverifiedSource: f.unverifiedSource, DropUnopened: f.dropUnopened}
	if f.dbEnv != "" {
		cfg.Driver, cfg.Address = master.PostgresDriver, opts.Getenv(f.dbEnv)
		if cfg.Address == "" {
			return fault.New(fault.Invalid, "--db-env names "+f.dbEnv+", which is empty or not set")
		}
	}
	rep, err := backup.ImportTenant(ctx, cfg)
	if err != nil {
		return err
	}
	return printImport(opts.Stdout, dir, rep)
}

// printImport says what the import did.
func printImport(w io.Writer, dir string, rep backup.ImportReport) error {
	var b strings.Builder
	c := output.Clean
	fmt.Fprintf(&b, "Imported tenant %s (id %s) from installation %s, exported at %s.\n", c(rep.Tenant), c(rep.TenantID), c(rep.From),
		rep.Exported.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "  its database as of %s: %d tables, %d rows (schema version %d), SHA-256 %s\n",
		rep.Section.Point.SnapshotTime.UTC().Format(time.RFC3339), rep.Section.Tables, rep.Section.Rows, rep.Section.Point.SchemaVersion, rep.Section.SHA256)
	for _, o := range rep.Result.Owners {
		fmt.Fprintf(&b, "  storage %s taken over at owner generation %d\n", c(o.Storage), o.Generation)
	}
	if !rep.SourceVerified {
		fmt.Fprintf(&b, "  WARNING: the source was not verified (--unverified-source): the file was signed by key %s, which nothing here ties to "+
			"installation %s; anyone holding the transfer key could have made it. The import's audit entry records this.\n",
			rep.Audit.Checked.Fingerprint, c(rep.From))
	}
	fmt.Fprintf(&b, "  audit log: %d sealed entries checked against the exporting installation's last checkpoint (seq %d), signed by key %s",
		rep.Audit.Checked.Entries, rep.Audit.Source.To, rep.Audit.Checked.Fingerprint)
	if rep.Audit.Checked.Unsealed > 0 {
		fmt.Fprintf(&b, ", and %d entries it had not sealed, vouched for by the export's signature alone", rep.Audit.Checked.Unsealed)
	}
	fmt.Fprintf(&b, "; sealed again here to seq %d\n", rep.Audit.Last.To)
	fmt.Fprintf(&b, "  correction records written again under this installation's key: %d\n", rep.Rewritten)
	fmt.Fprintf(&b, "  catalog rebuilt from the storages by job %s; a new event history begins\n", rep.Result.Rebuild.ID)
	if rep.Result.QuarantineMarked > 0 {
		fmt.Fprintf(&b, "  %d quarantined files' bytes stayed in the other installation's incoming area; their records say so\n", rep.Result.QuarantineMarked)
	}
	b.WriteString(rep.Result.LinksText())
	for _, name := range rep.DroppedSettings {
		if _, known := settings.MustBuiltin().Lookup(name); !known {
			fmt.Fprintf(&b, "  setting %s dropped: this version does not know it (a later version's, from installation %s); "+
				"it takes no effect here and would take effect unseen after an upgrade\n", c(name), c(rep.From))
			continue
		}
		fmt.Fprintf(&b, "  setting %s dropped: the tenant's value was installation %s's to give; this installation's admin sets it here "+
			"(nopacs setting set %s VALUE --tenant %s)\n", c(name), c(rep.From), c(name), c(rep.Tenant))
	}
	for _, v := range rep.DroppedValues {
		fmt.Fprintf(&b, "  %s left out, since it does not open: %s. To give it again: %s\n", c(v.Name), v.Done, c(v.Again))
	}
	b.WriteString(backup.CredentialsText(rep.Result.Credentials))
	b.WriteString("Keys and grants stayed with the other installation: grant this installation's keys on the tenant.\n")
	fmt.Fprintf(&b, "\nStart the server with:\n  nopacs-server serve --data-dir %s\n", dir)
	_, err := io.WriteString(w, b.String())
	return err
}
