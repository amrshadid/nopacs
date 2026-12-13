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
// returns the paths to scan (the paths named, with the disc --dicomdir names),
// the discs and the selection, nil when none was asked.
func (a *app) openDiscs(ctx context.Context, u uploadArgs) ([]string, []*upload.Disc, *upload.Selection, error) {
	paths := append([]string(nil), u.paths...)
	var discs []*upload.Disc
	seen := map[string]bool{}
	open := func(root, index string) error {
		d, err := upload.OpenDisc(ctx, root, index)
		if err != nil {
			return err
		}
		if !seen[d.Root] {
			seen[d.Root] = true
			discs = append(discs, d)
		}
		return nil
	}
	if u.dicomdir != "" {
		info, err := os.Stat(u.dicomdir)
		if err != nil {
			return nil, nil, nil, fault.Wrap(fault.Invalid, err, "cannot read --dicomdir "+output.Clean(u.dicomdir)+": "+output.Clean(fault.Message(err)))
		}
		root, index := u.dicomdir, ""
		if !info.IsDir() {
			root, index = filepath.Dir(u.dicomdir), filepath.Base(u.dicomdir)
		}
		if err := open(root, index); err != nil {
			return nil, nil, nil, err
		}
		if len(paths) == 0 {
			paths = append(paths, root)
		}
	}
	for _, root := range upload.FindDiscs(paths) {
		if err := open(root, ""); err != nil {
			return nil, nil, nil, err
		}
	}
	if (u.tree || len(u.selection) > 0) && len(discs) == 0 {
		return nil, nil, nil, fault.New(fault.Invalid, "no DICOMDIR: name a folder that holds one, or the file with --dicomdir")
	}
	if (u.tree || len(u.selection) > 0) && len(discs) > 1 {
		return nil, nil, nil, fault.New(fault.Invalid, "the paths hold more than one DICOMDIR: --tree and --select take one disc")
	}
	if len(u.selection) == 0 {
		return paths, discs, nil, nil
	}
	tokens, err := selectionTokens(u.selection)
	if err != nil {
		return nil, nil, nil, err
	}
	sel, err := discs[0].Select(tokens)
	if err != nil {
		return nil, nil, nil, err
	}
	return []string{discs[0].Root}, discs, sel, nil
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
