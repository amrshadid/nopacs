// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/backupfile"
	"github.com/amrshadid/nopacs/internal/cli/newfile"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the backup of the installation to a local file. The file is
// written by backupfile, as the command line writes it: to a temporary beside
// the name, readable by its owner alone, given the name only when the server's
// summary has come and describes the bytes written, and never over a file that
// is there, so a backup cut short leaves nothing and a wrong name cannot
// destroy an earlier backup.

// lblBackupFile is the label of the backup form's one field.
const lblBackupFile = "File"

// backupCommand is the command that writes the same backup.
const backupCommand = "nopacs backup create --out FILE"

// backupDoneMsg is the answer of a backup written whole.
type backupDoneMsg struct {
	file string
	sum  *v1.BackupSummary
}

// newBackupForm asks where to write the backup of the installation. A file
// that exists is never replaced, and the form says so before anything is
// asked of the server.
func newBackupForm(c *ctx) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Back up the installation",
		intro: []string{
			"The master database and every tenant's are written, each read as of one moment while the server goes on working, without the catalog, which a restore rebuilds from the storages. The server encrypts the backup with the installation key file before it leaves; it opens with that key file alone.",
			"The file is new and readable by you alone. A file already there is never replaced. Check the backup with nopacs-server backup verify, and restore it with nopacs-server backup restore, on the machine that holds the key file.",
		},
		fields:  []formField{{label: lblBackupFile, hint: "a new file to write, such as nopacs.backup; a file already there is never replaced"}},
		verb:    "back up",
		refusal: true,
		cmd:     backupCommand,
		topic:   topicBackup,
	}
	f.cmdOf = func(f formScreen) string {
		if out := f.valueOf(lblBackupFile); out != "" {
			return "nopacs backup create --out " + shellArg(out)
		}
		return backupCommand
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		out := f.valueOf(lblBackupFile)
		if out == "" {
			return nil, fault.New(fault.Invalid, "name the file to write the backup to")
		}
		// Said on the form at once; the writer checks again when it gives the
		// file its name.
		if err := newfile.Absent(out, "backup"); err != nil {
			if fault.KindOf(err) == fault.Precondition {
				return nil, fault.New(fault.Precondition, fault.Message(err)+": for example "+output.Clean(freeBackupName(out)))
			}
			return nil, err
		}
		return backUp(c, f.id, out), nil
	}
	f.result = func(c *ctx, _ formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(backupDoneMsg)
		if !ok {
			return nil, nil, false
		}
		d := detailScreen{base: base{c.newID()}, heading: "Backed up the installation", ref: m, panels: backupPanels,
			cmd: backupCommand, topic: topicBackup}
		return d, nil, true
	}
	return f
}

// freeBackupName is a name like out that no file has: the same name with -2,
// -3 and so on before its extension, the first one free, so a refusal offers a
// name to take and the file that is there is never replaced.
func freeBackupName(out string) string {
	ext := filepath.Ext(out)
	stem := strings.TrimSuffix(out, ext)
	for n := 2; n < 1000; n++ {
		name := stem + "-" + strconv.Itoa(n) + ext
		if _, err := os.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			return name
		}
	}
	return stem + "-new" + ext
}

// backUp writes the backup through backupfile, the writer the command line's
// --out uses. No deadline is applied: a large installation takes as long as it
// takes, and esc cancels.
func backUp(c *ctx, owner int, out string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		sum, err := backupfile.ToFile(ctx, cl, out)
		if err != nil {
			return failMsg{err}
		}
		return backupDoneMsg{file: out, sum: sum}
	})
}

// backupPanels say what was written, where and how big, and what it holds.
func backupPanels(c *ctx, ref any) []panelSpec {
	m, _ := ref.(backupDoneMsg)
	sum := m.sum
	panels := []panelSpec{
		rowsPanel(c, "File", []pair{
			{"Path", m.file},
			{"Size", output.Human(sum.GetSizeBytes())},
			{"SHA-256", hex.EncodeToString(sum.GetSha256())},
			{"Mode", "readable by you alone; no file was replaced"},
		}),
	}
	held := []pair{
		{"Installation", sum.GetInstallationId()},
		{"Made", whenText(c, sum.GetTime())},
		{"Key version", num(int64(sum.GetKeyVersion()))},
	}
	for _, s := range sum.GetSections() {
		name := "Master"
		if s.GetTenant() != "" {
			name = "Tenant " + s.GetTenant()
		}
		held = append(held, pair{name, "as of " + whenText(c, s.GetSnapshotTime()) + ": " + num(int64(s.GetTables())) + " tables, " + num(s.GetRows()) + " rows"})
	}
	panels = append(panels, rowsPanel(c, "What it holds", held))
	return append(panels, rowsPanel(c, "Next", []pair{
		{"Opens with", "the installation key file alone"},
		{"Check it with", "nopacs-server backup verify on the machine that holds the key file"},
	}))
}
