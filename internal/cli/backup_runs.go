// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// backupPlaceExplained is what the commands of the server's own backups say
// their place holds and how it is turned on, so each command's help stands alone.
const backupPlaceExplained = `The server writes these backups itself, into the directory the setting
backup.directory names on its own disks, or into the bucket "nopacs backup
bucket set" names: on a schedule when backup.interval is set, and at once when
"nopacs backup run" asks. Each file is read back and proven whole. The newest backup.keep whole ones of the schedule are kept, and
as many again of those asked for. They are not the files "nopacs backup
create" writes where you run it.`

// backupStates are the values of --state, and the states they choose.
var backupStates = map[string]v1.BackupRunState{
	"running":     v1.BackupRunState_BACKUP_RUN_STATE_RUNNING,
	"whole":       v1.BackupRunState_BACKUP_RUN_STATE_WHOLE,
	"failed":      v1.BackupRunState_BACKUP_RUN_STATE_FAILED,
	"interrupted": v1.BackupRunState_BACKUP_RUN_STATE_INTERRUPTED,
}

// newBackupRuns builds "backup runs".
func (a *app) newBackupRuns() *cobra.Command {
	var state string
	var l listFlags
	cmd := &cobra.Command{
		Use:   "runs [--state STATE]",
		Short: "List the backups the server made into its backup directory or bucket",
		Long: `List the backups the server made, or tried to make, into its backup
directory or bucket, the one begun last first: when each began, how it stands, whether
the schedule or a person asked for it, its size, its file's name and, for one
that is not whole, why. A file removed to keep backup.keep, or found gone, is
said so.

` + backupPlaceExplained + `

Check one with "nopacs-server backup verify" on the server's machine, and
restore it with "nopacs-server backup restore"; one in a bucket is fetched to a
file first, with any S3 tool. Needs the admin role on the
installation.`,
		Example: `  nopacs backup runs
  nopacs backup runs --state failed
  nopacs backup runs --all --json`,
		Args: noArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			req := &v1.ListBackupRunsRequest{}
			if state != "" {
				var ok bool
				if req.State, ok = backupStates[state]; !ok {
					return fault.New(fault.Invalid, fmt.Sprintf("--state %q is not running, whole, failed or interrupted", output.Clean(state)))
				}
			}
			if err := l.check(); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			runs, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.BackupRun, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListBackupRunsResponse, error) {
					return c.Backups.ListBackupRuns(ctx, &v1.ListBackupRunsRequest{State: req.State, PageSize: size, PageToken: token})
				})
				return res.GetRuns(), res.GetNextPageToken(), err
			})
			if err != nil {
				return err
			}
			empty := `no backup is on record; "nopacs backup run" makes one now`
			if state != "" {
				empty = "no " + state + " backup is on record"
			}
			return listOutAs(a, "runs", empty, runs, more, func() error {
				rows := make([][]string, 0, len(runs))
				for _, r := range runs {
					size := "-"
					if r.GetState() == v1.BackupRunState_BACKUP_RUN_STATE_WHOLE {
						size = output.Human(r.GetSizeBytes())
					}
					rows = append(rows, []string{a.when(r.GetStartTime()), backupStateWord(r.GetState()), backupAskedBy(r), size,
						output.Clean(r.GetFile()), output.Dash(a.backupNote(r))})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"STARTED", "STATE", "BY", "SIZE", "FILE", "NOTE"}, rows)
				})
			})
		}),
	}
	cmd.Flags().StringVar(&state, "state", "", "only backups in this state: running, whole, failed or interrupted")
	_ = cmd.RegisterFlagCompletionFunc("state", cobra.FixedCompletions([]string{"running", "whole", "failed", "interrupted"}, cobra.ShellCompDirectiveNoFileComp))
	l.add(cmd)
	return cmd
}

// newBackupRun builds "backup run".
func (a *app) newBackupRun() *cobra.Command {
	var wait bool
	cmd := &cobra.Command{
		Use:   "run [--wait]",
		Short: "Make a backup into the server's backup directory or bucket now",
		Long: `Ask the server to make a backup into its backup directory or bucket now,
without waiting for the schedule. It answers as soon as the backup is on record as
running; the server goes on with it whatever becomes of this command. With
--wait this command follows it to its end and exits 0 when the file was read
back and proven whole, 1 when it failed or was interrupted. Interrupting the
wait stops only the waiting, never the backup.

` + backupPlaceExplained + `

It needs backup.directory ("nopacs setting set backup.directory DIR") or a
backup bucket, not backup.interval: it works while nothing is scheduled. It takes no time of the
schedule, and never the place of a scheduled backup: once it is whole, the
older ones past backup.keep are removed of each kind apart. One backup or
export runs at a time on a server. Needs the admin role on the installation.`,
		Example: `  nopacs backup run
  nopacs backup run --wait
  nopacs backup run --json`,
		Args: noArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.RunBackupResponse, error) {
				return c.Backups.RunBackup(ctx, &v1.RunBackupRequest{})
			})
			if err != nil {
				return err
			}
			run := res.GetRun()
			if !wait {
				return messageOut(a, res, func(w io.Writer) error {
					if err := output.Details(w, a.style(), a.backupRunPairs(run)); err != nil {
						return err
					}
					_, err := fmt.Fprintln(w, `the server goes on with it; "nopacs backup runs" says how it ends`)
					return err
				})
			}
			if run, err = a.waitBackup(ctx, c, cmd, run.GetId()); err != nil {
				return err
			}
			if err := messageOut(a, &v1.RunBackupResponse{Run: run}, func(w io.Writer) error {
				return output.Details(w, a.style(), a.backupRunPairs(run))
			}); err != nil {
				return err
			}
			if run.GetState() != v1.BackupRunState_BACKUP_RUN_STATE_WHOLE {
				return fault.New(fault.Internal, "the backup "+backupStateWord(run.GetState())+": "+output.Dash(output.Clean(run.GetReason())))
			}
			return nil
		}),
	}
	cmd.Flags().BoolVar(&wait, "wait", false, "wait until the backup ends; exit 1 unless it is whole")
	return cmd
}

// waitBackup asks for the runs until the one named id no longer runs, or ctx
// ends. A run begun now is at the head of the list: only one backup runs at a
// time on a server.
func (a *app) waitBackup(ctx context.Context, c *client.Client, cmd *cobra.Command, id string) (*v1.BackupRun, error) {
	for {
		res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListBackupRunsResponse, error) {
			return c.Backups.ListBackupRuns(ctx, &v1.ListBackupRunsRequest{})
		})
		if ctx.Err() != nil {
			return nil, fault.Wrap(fault.Unavailable, ctx.Err(), "stopped waiting; the backup goes on in the server")
		}
		if err != nil {
			return nil, err
		}
		found := false
		for _, r := range res.GetRuns() {
			if r.GetId() != id {
				continue
			}
			if found = true; r.GetState() != v1.BackupRunState_BACKUP_RUN_STATE_RUNNING {
				return r, nil
			}
		}
		if !found {
			return nil, fault.New(fault.Internal, "the server no longer lists backup "+output.Clean(id))
		}
		a.pause(ctx)
	}
}

// backupRunPairs lists one backup run as labeled values.
func (a *app) backupRunPairs(r *v1.BackupRun) []output.Pair {
	pairs := []output.Pair{
		{Label: "Backup", Value: r.GetId()},
		{Label: "State", Value: backupStateWord(r.GetState())},
		{Label: "Asked by", Value: backupAskedBy(r)},
		{Label: "Started", Value: a.when(r.GetStartTime())},
		{Label: "Ended", Value: a.whenOr(r.GetEndTime(), "-")},
		{Label: "File", Value: output.Clean(r.GetFile())},
		backupPlacePair(r),
	}
	if r.GetState() == v1.BackupRunState_BACKUP_RUN_STATE_WHOLE {
		pairs = append(pairs, output.Pair{Label: "Size", Value: output.Human(r.GetSizeBytes())},
			output.Pair{Label: "SHA-256", Value: hex.EncodeToString(r.GetSha256())})
	}
	if note := a.backupNote(r); note != "" {
		pairs = append(pairs, output.Pair{Label: "Note", Value: note})
	}
	return pairs
}

// backupPlacePair says where a run's file is: a directory of the server's
// disks, or a bucket.
func backupPlacePair(r *v1.BackupRun) output.Pair {
	if r.GetTargetType() == v1.BackupTargetType_BACKUP_TARGET_TYPE_BUCKET {
		return output.Pair{Label: "Bucket", Value: output.Clean(r.GetDirectory())}
	}
	return output.Pair{Label: "Directory", Value: output.Clean(r.GetDirectory()) + " (on the server)"}
}

// backupNote is why a run is not whole, or what became of a whole one's file.
func (a *app) backupNote(r *v1.BackupRun) string {
	switch {
	case r.GetReason() != "":
		return output.Clean(r.GetReason())
	case r.GetMissing():
		return "file found gone " + a.when(r.GetRemovedTime())
	case r.GetRemovedTime() != nil:
		return "file removed " + a.when(r.GetRemovedTime())
	}
	return ""
}

// backupStateWord is a run's state as a word.
func backupStateWord(s v1.BackupRunState) string {
	return strings.ToLower(strings.TrimPrefix(s.String(), "BACKUP_RUN_STATE_"))
}

// backupAskedBy says whether the schedule or a person asked for a run.
func backupAskedBy(r *v1.BackupRun) string {
	if r.GetSlotTime() != nil {
		return "schedule"
	}
	return "request"
}
