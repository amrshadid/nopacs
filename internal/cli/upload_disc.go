// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/upload"
)

// maxSelectionFile bounds a selection file: one token a line, a UID at most
// 64 characters, so 10,000 tokens fit with room to spare.
const maxSelectionFile = 1 << 20

// openDiscs finds the discs among the paths (a folder with a DICOMDIR at its
// top, or the one --dicomdir names), reads each, and reads the selection. It
// returns the discs, each held open until closeDiscs, and the selection, nil
// when none was asked; the scan walks every disc, so the one --dicomdir names
// is sent whether or not a path names its folder too. A folder among the
// paths whose DICOMDIR cannot be read is uploaded as a plain folder, with the
// reason told on standard error, unless a disc was asked for (--dicomdir,
// --tree or --select): then the reason ends the command.
func (a *app) openDiscs(ctx context.Context, u uploadArgs) (discs []*upload.Disc, sel *upload.Selection, err error) {
	defer func() {
		if err != nil {
			closeDiscs(discs)
			discs = nil
		}
	}()
	asked := u.dicomdir != "" || u.tree || len(u.selection) > 0
	add := func(d *upload.Disc) {
		for _, o := range discs {
			if o.Same(d) {
				_ = d.Close()
				return
			}
		}
		discs = append(discs, d)
	}
	if u.dicomdir != "" {
		info, err := os.Stat(u.dicomdir)
		if err != nil {
			return discs, nil, fault.Wrap(fault.Invalid, err, "cannot read --dicomdir "+output.Clean(u.dicomdir)+": "+output.Clean(fault.Message(err)))
		}
		root, index := u.dicomdir, ""
		if !info.IsDir() {
			root, index = filepath.Dir(u.dicomdir), filepath.Base(u.dicomdir)
		}
		d, err := upload.OpenDisc(ctx, root, index)
		if err != nil {
			return discs, nil, err
		}
		add(d)
	}
	for _, root := range upload.FindDiscs(u.paths) {
		d, err := upload.OpenDisc(ctx, root, "")
		if err != nil {
			if asked {
				return discs, nil, err
			}
			if !u.quiet {
				_, _ = fmt.Fprintf(a.env.Stderr, "nopacs: %s: its DICOMDIR is not read (%s); the folder is uploaded as a folder, every DICOM file in it found by its DICM prefix\n",
					output.Clean(root), output.Clean(fault.Message(err)))
			}
			continue
		}
		add(d)
	}
	if asked && len(discs) == 0 {
		// A path that is not there is named as such, not as a folder
		// without a DICOMDIR.
		for _, p := range u.paths {
			if _, err := os.Stat(p); err != nil {
				return discs, nil, fault.Wrap(fault.Invalid, err, "cannot read "+output.Clean(p)+": "+output.Clean(fault.Message(err)))
			}
		}
		return discs, nil, fault.New(fault.Invalid, "no DICOMDIR: name a folder that holds one, or the file with --dicomdir")
	}
	if (u.tree || len(u.selection) > 0) && len(discs) > 1 {
		return discs, nil, fault.New(fault.Invalid, "the paths hold more than one DICOMDIR: --tree and --select take one disc")
	}
	if len(u.selection) == 0 {
		return discs, nil, nil
	}
	if err := upload.CheckSelectionPaths(u.paths, discs[0]); err != nil {
		return discs, nil, err
	}
	tokens, err := selectionTokens(u.selection)
	if err != nil {
		return discs, nil, err
	}
	sel, err = discs[0].Select(tokens)
	if err != nil {
		return discs, nil, err
	}
	return discs, sel, nil
}

// closeDiscs releases the discs' folders.
func closeDiscs(discs []*upload.Disc) {
	for _, d := range discs {
		_ = d.Close()
	}
}

// selectionTokens reads the --select values: a token as it is, or @FILE for
// the tokens of a file, one a line (blank lines and lines that start with #
// left out).
func selectionTokens(values []string) ([]string, error) {
	var out []string
	for _, v := range values {
		file, ok := strings.CutPrefix(v, "@")
		if !ok {
			out = append(out, v)
			continue
		}
		f, err := os.Open(file) // #nosec G304 -- a file the person named on their own command line.
		if err != nil {
			return nil, fault.Wrap(fault.Invalid, err, "cannot read the selection file "+output.Clean(file)+": "+output.Clean(fault.Message(err)))
		}
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() || st.Size() > maxSelectionFile {
			_ = f.Close()
			return nil, fault.New(fault.Invalid, "the selection file "+output.Clean(file)+" is not a regular file of at most 1 MiB")
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if line := strings.TrimSpace(sc.Text()); line != "" && !strings.HasPrefix(line, "#") {
				out = append(out, line)
			}
		}
		err = sc.Err()
		_ = f.Close()
		if err != nil {
			return nil, fault.Wrap(fault.Invalid, err, "cannot read the selection file "+output.Clean(file))
		}
	}
	return out, nil
}

// discTree writes the tree of the one disc: its JSON with --json, else a
// table of patients, studies and series with the handle that selects each.
func (a *app) discTree(discs []*upload.Disc) error {
	d := discs[0]
	return a.write(func(w io.Writer) error {
		if a.opts.json {
			return output.JSONValue(w, d.Tree)
		}
		return a.treeText(w, d)
	})
}

// treeText writes the tree as a table, then what the disc lacks and what the
// index does not name, and how to select.
func (a *app) treeText(w io.Writer, d *upload.Disc) error {
	t := d.Tree
	studies, series := 0, 0
	for _, p := range t.Patients {
		studies += len(p.Studies)
		for _, s := range p.Studies {
			series += len(s.Series)
		}
	}
	if _, err := fmt.Fprintf(w, "DICOMDIR: %s, %s, %s, %s (%s found, %s)\n\n", nounCount(int64(len(t.Patients)), "patient", "patients"),
		nounCount(int64(studies), "study", "studies"), nounCount(int64(series), "series", "series"),
		nounCount(int64(t.Images), "image record", "image records"), nounCount(int64(t.Files), "file", "files"), output.Human(t.Bytes)); err != nil {
		return err
	}
	var rows [][]string
	for _, p := range t.Patients {
		rows = append(rows, []string{p.Ordinal, "-", "-", "-", fmt.Sprint(p.Images), fmt.Sprint(p.Files), output.Human(p.Bytes)})
		for _, s := range p.Studies {
			rows = append(rows, []string{s.Ordinal, output.Dash(output.Clean(s.UID)), upload.StudyDate(output.Clean(s.Date)), output.Dash(strings.Join(s.Modalities, ",")),
				fmt.Sprint(s.Images), fmt.Sprint(s.Files), output.Human(s.Bytes)})
			for _, e := range s.Series {
				rows = append(rows, []string{e.Ordinal, output.Dash(output.Clean(e.UID)), "-", output.Dash(e.Modality), fmt.Sprint(e.Images), fmt.Sprint(e.Files), output.Human(e.Bytes)})
			}
		}
	}
	if err := output.Table(w, a.style(), []string{"SELECT AS", "UID", "STUDY DATE", "MODALITY", "RECORDS", "FILES", "SIZE"}, rows); err != nil {
		return err
	}
	var notes []string
	if t.MissingCount > 0 {
		notes = append(notes, fmt.Sprintf("%s the index names, not on the disc: %s", nounCount(int64(t.MissingCount), "file", "files"), listed(t.Missing, t.MissingCount)))
	}
	if t.BadFileIDs > 0 {
		notes = append(notes, fmt.Sprintf("%s whose File ID PS3.10 8.5 does not allow, never followed (records %s)", nounCount(int64(t.BadFileIDs), "record", "records"), listedInts(t.BadRecords, t.BadFileIDs)))
	}
	if t.Links > 0 {
		notes = append(notes, fmt.Sprintf("%s reached through a symbolic link or not a regular file, not followed", nounCount(int64(t.Links), "file", "files")))
	}
	if t.TooDeep > 0 {
		notes = append(notes, fmt.Sprintf("%s nested deeper than patient, study and series go, placed under a patient of their own", nounCount(int64(t.TooDeep), "record", "records")))
	}
	if t.NotInUse > 0 {
		notes = append(notes, fmt.Sprintf("%s marked not in use (deleted), left out", nounCount(int64(t.NotInUse), "record", "records")))
	}
	if t.NotNamed > 0 {
		notes = append(notes, fmt.Sprintf("%s the index does not name: sent without --select, left out with it", nounCount(int64(t.NotNamed), "DICOM file", "DICOM files")))
	}
	if len(notes) > 0 {
		if _, err := fmt.Fprintln(w, "\nTo know:"); err != nil {
			return err
		}
		for _, n := range notes {
			if _, err := fmt.Fprintln(w, "  "+n); err != nil {
				return err
			}
		}
	}
	_, err := fmt.Fprintf(w, "\nUpload part of it: nopacs upload TENANT %s --select P1.ST1 (ordinals or UIDs, comma separated, or @FILE); add --dry-run to see the plan first.\n",
		output.Clean(d.Root))
	return err
}

// listed writes up to a few names, then how many more.
func listed(names []string, total int) string {
	const show = 5
	if len(names) > show {
		names = names[:show]
	}
	s := strings.Join(names, ", ")
	if total > len(names) {
		s += fmt.Sprintf(" and %d more", total-len(names))
	}
	return s
}

// listedInts is listed for record ordinals.
func listedInts(ids []int, total int) string {
	names := make([]string, len(ids))
	for i, n := range ids {
		names[i] = fmt.Sprint(n)
	}
	return listed(names, total)
}

// discText writes what a plan says of the discs among its paths, after the
// studies and before the files left out.
func discText(w io.Writer, d *upload.DiscSummary) error {
	if d == nil {
		return nil
	}
	if d.Selected {
		_, err := fmt.Fprintf(w, "\nDICOMDIR: %s selected, %s on the disc; the rest of the disc is left out (%s the index does not name).\n",
			nounCount(int64(d.Records), "record", "records"), nounCount(int64(d.Found), "file", "files"), nounCount(int64(d.NotNamed), "DICOM file", "DICOM files"))
		return err
	}
	if _, err := fmt.Fprintf(w, "\nDICOMDIR: %s, %s on the disc.\n", nounCount(int64(d.Records), "record", "records"), nounCount(int64(d.Found), "file", "files")); err != nil {
		return err
	}
	if d.NotNamed == 0 {
		return nil
	}
	if _, err := fmt.Fprintf(w, "%s the DICOMDIR does not name, sent as well (--select sends only what it names):\n", nounCount(int64(d.NotNamed), "DICOM file", "DICOM files")); err != nil {
		return err
	}
	for i, n := range d.NotNamedFiles {
		if i == maxListed {
			_, err := fmt.Fprintf(w, "  and %d more (--json lists the first %d)\n", d.NotNamed-maxListed, upload.MaxListedProblems)
			return err
		}
		if _, err := fmt.Fprintf(w, "  %s\n", output.Clean(n)); err != nil {
			return err
		}
	}
	return nil
}
