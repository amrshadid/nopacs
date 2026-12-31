// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/backupfile"
	"github.com/amrshadid/nopacs/internal/cli/newfile"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newBackup builds "backup": create over the API; verify and restore are
// commands of nopacs-server, which run on the machine that holds the data
// directory, and here only say so.
func (a *app) newBackup() *cobra.Command {
	return group("backup", "Back up the installation while the server runs",
		`Back up what the archive cannot make again from its storages, while the
server runs: the master database and each tenant's, without the catalog,
encrypted on the server with the installation key file.

A backup is either written where you are (create), or written by the server
into its backup directory or its backup bucket, on a schedule (the setting
backup.interval) or when asked (run); runs lists those. The setting
backup.directory names the directory, bucket sets the bucket. Checking a backup and
restoring one are commands of nopacs-server (backup verify, backup restore),
run on the machine that holds the data directory and the key file.`,
		a.newBackupCreate(), a.newBackupRun(), a.newBackupRuns(), a.newBackupBucket(), moved("verify", "nopacs-server backup verify"), moved("restore", "nopacs-server backup restore"))
}

// newBackupCreate builds "backup create".
func (a *app) newBackupCreate() *cobra.Command {
	var out string
	cmd := &cobra.Command{
		Use:   "create --out FILE",
		Short: "Write an encrypted backup of the running installation to a file",
		Long: `Ask the server for a backup of the whole installation and write it to --out:
the master database and every tenant's, each read as of one moment while the
server goes on receiving and serving, without the catalog, which a restore
rebuilds from the storages. The server encrypts it with the installation key
file before it leaves; this command never sees a key, and the file opens only
with that key file.

The file is written beside --out and given its name only once the server's
summary has come and the SHA-256 of what was written is the summary's, so a
backup cut short leaves nothing; a file already at --out is never replaced.
A tenant whose database does not answer fails the backup: it is of the whole
installation or nothing. One backup or export runs at a time on a server.

Check it with nopacs-server backup verify FILE on a machine that holds the key
file, and restore it with nopacs-server backup restore.

Needs the admin role on the installation.`,
		Example: `  nopacs backup create --out /backups/nopacs-2026-11-24.backup
  nopacs backup create --out nopacs.backup --json`,
		Args: noArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			if out == "" {
				return fault.New(fault.Invalid, "--out is required: the file to write the backup to")
			}
			if err := newfile.Absent(out, "backup"); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			sum, err := backupfile.ToFile(ctx, c, out)
			if err != nil {
				return err
			}
			if a.opts.json {
				return a.write(func(w io.Writer) error { return output.JSONMessage(w, sum) })
			}
			return a.write(func(w io.Writer) error { return a.backupDetails(w, out, sum) })
		}),
	}
	cmd.Flags().StringVar(&out, "out", "", "the file to write the backup to, never replacing one")
	_ = cmd.MarkFlagFilename("out")
	return cmd
}

// backupDetails writes what a backup holds as labeled lines.
func (a *app) backupDetails(w io.Writer, out string, sum *v1.BackupSummary) error {
	pairs := []output.Pair{
		{Label: "Backup", Value: fmt.Sprintf("%s: %s, SHA-256 %s", out, output.Human(sum.GetSizeBytes()), hex.EncodeToString(sum.GetSha256()))},
		{Label: "Installation", Value: sum.GetInstallationId()},
		{Label: "Made", Value: a.when(sum.GetTime())},
		{Label: "Key version", Value: fmt.Sprint(sum.GetKeyVersion())},
	}
	for _, s := range sum.GetSections() {
		name := "Master"
		if s.GetTenant() != "" {
			name = "Tenant " + s.GetTenant()
		}
		pairs = append(pairs, output.Pair{Label: name, Value: fmt.Sprintf("as of %s: %s, %s", a.when(s.GetSnapshotTime()), nounCount(int64(s.GetTables()), "table", "tables"), nounCount(s.GetRows(), "row", "rows"))})
	}
	pairs = append(pairs, output.Pair{Label: "Opens with", Value: "the installation key file alone; check it with nopacs-server backup verify " + out})
	return output.Details(w, a.style(), pairs)
}
