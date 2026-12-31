// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/hex"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file is the backups the server makes itself, into its backup
// directory or bucket: the list of them, what each came to, and asking for one now.

// backupRunColumns are the columns of the backups.
var backupRunColumns = []column{{"STARTED", 16, 19}, {"STATE", 8, 12}, {"BY", 8, 8}, {"SIZE", 6, 10}, {"NOTE", 8, 0}}

// backupRunsEmpty says what would be listed, for a server with none.
const backupRunsEmpty = "no backup is on record. The server writes one when backup.directory or a backup bucket is set: on a schedule with backup.interval, or when you ask (tab, then back up now)."

// backupRunCommand is the command that asks for the same backup.
const backupRunCommand = "nopacs backup run"

// backupRunRow is one run as a row.
func backupRunRow(c *ctx, r *v1.BackupRun) row {
	size := "-"
	if r.GetState() == v1.BackupRunState_BACKUP_RUN_STATE_WHOLE {
		size = output.Human(r.GetSizeBytes())
	}
	return row{cells: []string{whenText(c, r.GetStartTime()), backupStateWord(r.GetState()), backupAskedBy(r), size,
		output.Dash(backupNote(c, r))}, ref: r}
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

// inBucket says a run's file went to the backup bucket.
func inBucket(r *v1.BackupRun) bool {
	return r.GetTargetType() == v1.BackupTargetType_BACKUP_TARGET_TYPE_BUCKET
}

// backupPlacePair says where a run's file is: a directory of the server's
// disks, or a bucket.
func backupPlacePair(r *v1.BackupRun) pair {
	if inBucket(r) {
		return pair{"Bucket", clean(r.GetDirectory())}
	}
	return pair{"Directory", clean(r.GetDirectory()) + " (on the server)"}
}

// backupRestoreWords say how a run's file is restored.
func backupRestoreWords(r *v1.BackupRun) string {
	const restore = "nopacs-server backup restore, on the server's machine, with the key file"
	if inBucket(r) {
		return "fetch the file with any S3 tool, then " + restore
	}
	return restore
}

// backupNote is why a run is not whole, or what became of a whole one's file.
func backupNote(c *ctx, r *v1.BackupRun) string {
	switch {
	case r.GetReason() != "":
		return clean(r.GetReason())
	case r.GetMissing():
		return "file found gone " + whenText(c, r.GetRemovedTime())
	case r.GetRemovedTime() != nil:
		return "file removed " + whenText(c, r.GetRemovedTime())
	}
	return ""
}

// backupRunsPage asks for a page of the runs, the one begun last first.
func backupRunsPage(c *ctx, owner, gen int, token string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "backup runs", func(ctx context.Context) (*v1.ListBackupRunsResponse, error) {
			return cl.Backups.ListBackupRuns(ctx, &v1.ListBackupRunsRequest{PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListBackupRunsResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetRuns()))
			for _, run := range r.GetRuns() {
				rows = append(rows, backupRunRow(c, run))
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// newBackupRunList makes the list of the backups in the server's backup
// directory or bucket, with the selected one's file under the table and the key that
// asks for one now.
func newBackupRunList(c *ctx) (screen, tea.Cmd) {
	l := newList(c, topicBackup, "The server's own backups", backupRunColumns, backupRunsEmpty)
	l.cmd = "nopacs backup runs"
	l.live = true
	l.paneRows, l.pane = 8, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		r, _ := sel.ref.(*v1.BackupRun)
		rows := []pair{
			{"File", clean(r.GetFile())},
			backupPlacePair(r),
			{"Ended", output.Dash(whenText(c, r.GetEndTime()))},
		}
		if r.GetState() == v1.BackupRunState_BACKUP_RUN_STATE_WHOLE {
			rows = append(rows, pair{"SHA-256", hex.EncodeToString(r.GetSha256())},
				pair{"Restore", backupRestoreWords(r)})
		}
		if note := backupNote(c, r); note != "" {
			rows = append(rows, pair{"Note", note})
		}
		return paneCard(c, l.paneRoom(c), "Backup "+clean(r.GetId()), rows)
	}
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return backupRunsPage(c, l.id, l.gen, token) }
	l.actions = allowed(c, "", []action{{key: "n", help: "back up now", plain: true, do: func(c *ctx, _ screen, _ any) tea.Cmd {
		return push(newBackupRunForm(c), nil)
	}}, {key: "b", help: "backup bucket", plain: true, do: func(c *ctx, _ screen, _ any) tea.Cmd {
		return push(newBackupBucket(c))
	}}})
	nl, cmd := l.start(c)
	return nl, cmd
}

// lblBackupNow is the label of the one choice that confirms a backup.
const lblBackupNow = "Back up"

// newBackupRunForm says what asking for a backup does, and asks for it.
func newBackupRunForm(c *ctx) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Back up on the server",
		intro: []string{
			"The server writes a backup of the installation into its backup directory or bucket now, without waiting for the schedule, reads it back and proves it whole. It needs the setting backup.directory or a backup bucket, and goes on if you leave the program.",
			"It takes no time of the schedule. Once it is whole, the older backups past backup.keep are removed, the schedule's and those asked for counted apart. Keep the installation key file somewhere else than the backups: a backup opens with it alone.",
		},
		fields:  []formField{{label: lblBackupNow, choices: []string{"now"}, hint: "enter makes it; esc asks for nothing"}},
		verb:    "back up",
		refusal: true,
		pop:     1,
		cmd:     backupRunCommand,
		topic:   topicBackup,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) { return runBackup(c, f.id), nil }
	return f
}

// runBackup asks the server for a backup now; the list says how it ends.
func runBackup(c *ctx, owner int) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "backup run", func(ctx context.Context) (*v1.RunBackupResponse, error) {
			return cl.Backups.RunBackup(ctx, &v1.RunBackupRequest{})
		})
		return answer(res, err, func(r *v1.RunBackupResponse) tea.Msg {
			return actionDoneMsg{note: "backup " + clean(r.GetRun().GetId()) + " begun; the list says how it ends"}
		})
	})
}
