// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/cli/newfile"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/upload"
)

// maxListed is how many files of one kind (skipped, refused) the text of
// the report lists by path before it says how many more: --json and
// --report list them all.
const maxListed = 20

// newUpload builds "upload".
func (a *app) newUpload() *cobra.Command {
	var receiver, reportFile, dicomdirPath string
	var labels upload.Labels
	var dryRun, noWait, quiet, tree bool
	var selection []string
	var parallel int
	cmd := &cobra.Command{
		Use:   "upload <tenant> [PATH...] [--dicomdir PATH] [--tree] [--select ORDINAL|UID...] [--receiver NAME] [--patient-label LABEL [--study-label LABEL]] [--dry-run] [--no-wait] [--report FILE] [--parallel N] [--quiet]",
		Short: "Upload DICOM files from this computer to a tenant, and see what became of each",
		Long: `Upload the DICOM files of the files and folders named (folders are walked
whole) to a tenant, through one of its STOW-RS receivers (PS3.18 10.5), and
report what became of each file: archived, already in the archive (a
duplicate), held in quarantine with the reason and what to do next, or
refused, and where each study was filed.

An archive: a PATH that is a .zip, .tar, .tar.gz or .tgz file is read as a
folder of its entries, shown as archive.zip!path/inside. Nothing is unpacked
to disk and an entry's name is never used as a path. Links, devices, folder
entries and archives inside the archive are left out. An archive is refused
whole, naming the entry, when an entry is encrypted, is longer or shorter
than it states, when two entries of a zip share data, or when it passes
100,000 entries, 16 MiB of entry names (64 MiB of a zip's central directory),
16 GiB in one entry or 100 GiB decompressed in all. A tar is read twice, once to plan and once to
send, and again for a request sent again; its requests go one at a time.

Who may: a key with writer or more on the tenant that a STOW-RS receiver of
the tenant lists, over --server or a context. An admin makes one with
nopacs receiver create TENANT upload --type stow --storage STORAGE --allow-key
KEY-ID --enabled. A key that sees no original values may upload only through
a receiver that de-identifies.

The plan: before anything is sent, each file's header is read on this
computer (never its pixels) and the files are grouped by study. Files that
are not DICOM, empty, cut short, a DICOMDIR, larger than the receiver takes,
or a second copy of another file are left out, each with its reason. The plan
shows each study's date, modality, description, files and size, never a
patient's name or ID, and the receiver with what it does to what it receives.
--dry-run shows the plan as the result and sends nothing.

Labels: the receiver's naming rule makes the patient's and the study's label,
unless --patient-label and --study-label give them. The receiver must accept
given labels (nopacs receiver update TENANT NAME --accept-given-labels). A
study's label names one study, so it is refused for paths that hold more, and
one patient's label is refused for files of several Patient IDs, or that may be
of several since some have none, all before anything is sent. With --patient-label alone the naming rule makes each study's
label. A study already prepared or archived with other labels is refused, and no
file of it is kept: an upload relabels nothing. Never put a name, an id or a date
of the patient in a label: at a receiver that de-identifies, files whose label
repeats a value they hold go to quarantine.

Sending: each study goes in requests of at most 500 files and 256 MiB, two
at once, read from disk as they are sent. A server that asks to wait (429,
503) is waited out; a lost connection sends the request again, which is safe:
the archive counts an instance it already holds as a duplicate. Ctrl-C lets
the request in flight be answered and stops; running the same command again
sends the rest, and what was already sent comes back as duplicates.

A disc: a folder that holds a DICOMDIR (PS3.10 8), or the file named with
--dicomdir, is read as the file-set it indexes. The rest of the folder is
walked as always, at any depth, each file found by the DICM prefix of PS3.10
7.1 and never by its name, so files with no extension are found. --tree
shows what the DICOMDIR holds before any byte is sent (no key or tenant is
used): its patients, studies and series, each with the ordinal to select it
by (P1, P1.ST2, P1.ST2.SE3), its UID, study date and modality, and how many
image records, files found on the disc and bytes it covers. It shows no
patient name, ID or description: the index holds them, and they are the
patient's; a UID, date or modality is shown only when it is what the
attribute holds (a modality only as a defined term of PS3.3 C.7.3.1.1.1, any
other as "other"). --select takes ordinals, Study or Series Instance UIDs,
comma separated or repeated, or @FILE with one per line, and uploads only the
files of those records, of that disc alone (no other path beside it); the
DICOM files the index does not name are then left out, and without --select
they are sent with the rest. The disc --dicomdir names is uploaded with any
other paths named. A folder whose DICOMDIR cannot be read is uploaded as a
plain folder, the reason told, unless --dicomdir, --tree or --select asked
for the disc. Reported either way: a file
the index names that the disc lacks, and a record whose File ID PS3.10 8.5
does not allow (it is never followed; a File ID cannot leave the disc), and a
file reached through a symbolic link (not followed). The DICOMDIR is read
within the bounds the import receiver reads one: 256 MiB and 500,000 records.

Following: the receptions the upload made are followed until each settles
(the receiver's quiet period, then archiving), so the report says what was
archived, ignored as a duplicate or quarantined, and where it was filed
(patient and study labels, after de-identification). --no-wait ends once
everything is sent.

The report goes to standard output; with --json it is one document, and
--report FILE writes that document to a new file readable by you alone. Paths
on this computer appear only there and on your screen; they are never sent.

A file that a discard rule of the receiver holds for is not stored: it is
counted apart, as dropped, listed, and never sent again.

Exit status: 0 when every file sent was archived, was a duplicate or was
dropped by a rule of the receiver; 1 when
anything was refused, quarantined, not confirmed or is still being handled
(the report says what to do); 2 for invalid arguments or nothing to upload;
3 when the key is refused or none is used (the local socket holds none); 4 when the tenant or a receiver for the key is
missing; 5 when the --report file exists.`,
		Example: `  nopacs upload lab1 ./scans
  nopacs upload lab1 ./scans --dry-run
  nopacs upload lab1 study-export.zip
  nopacs upload lab1 ./ct ./mr/one.dcm --receiver web --report upload-report.json
  nopacs upload lab1 ./scans --no-wait --json
  nopacs upload lab1 ./visit-1 --patient-label P-001 --study-label V1
  nopacs upload lab1 /media/disc --tree
  nopacs upload lab1 /media/disc --select P1.ST2 --dry-run
  nopacs upload lab1 --dicomdir /media/disc/DICOMDIR --select @chosen.txt`,
		Args: rangeArgs(1, 10000),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if len(args) == 1 && dicomdirPath == "" {
				return fault.New(fault.Invalid, "name at least one file or folder to upload, or a DICOMDIR with --dicomdir; usage: "+cmd.UseLine())
			}
			if parallel < 1 || parallel > upload.MaxParallel {
				return fault.New(fault.Invalid, fmt.Sprintf("--parallel %d is not from 1 to %d", parallel, upload.MaxParallel))
			}
			for _, l := range []struct{ flag, value string }{{"patient-label", labels.Patient}, {"study-label", labels.Study}} {
				if l.value == "" && cmd.Flags().Changed(l.flag) {
					return fault.New(fault.Invalid, "--"+l.flag+" is empty; leave it out for the receiver's naming rule to make the label")
				}
			}
			if err := labels.Validate(); err != nil {
				return err
			}
			if labels.Any() && tree {
				return fault.New(fault.Invalid, "--tree sends nothing, so it takes no label")
			}
			if reportFile != "" {
				if err := newfile.Absent(reportFile, "upload report"); err != nil {
					return err
				}
			}
			return a.upload(ctx, cmd, uploadArgs{tenant: args[0], paths: args[1:], receiver: receiver, report: reportFile,
				dryRun: dryRun, noWait: noWait, quiet: quiet, parallel: parallel, dicomdir: dicomdirPath, tree: tree, selection: selection, labels: labels})
		}),
	}
	f := cmd.Flags()
	f.StringVar(&receiver, "receiver", "", "the STOW-RS receiver to upload through, when more than one lists your key")
	f.StringVar(&labels.Patient, "patient-label", "", "archive the files under this patient label instead of the naming rule's; never a name, an id or a date of the patient")
	f.StringVar(&labels.Study, "study-label", "", "archive the files, of one study, under this study label; with --patient-label")
	f.BoolVar(&dryRun, "dry-run", false, "scan the files and show the plan: what would be sent and what is left out; nothing is sent")
	f.BoolVar(&noWait, "no-wait", false, "end once every file is sent, without following the receptions to the end")
	f.StringVar(&reportFile, "report", "", "also write the report as a JSON document to this new file, readable by you alone; it never replaces a file")
	f.IntVar(&parallel, "parallel", upload.DefaultParallel, fmt.Sprintf("how many requests are in flight at once, from 1 to %d", upload.MaxParallel))
	f.StringVar(&dicomdirPath, "dicomdir", "", "the DICOMDIR of a disc, or the folder that holds it: read as a file-set, its folder uploaded (a folder that holds one among the PATHs is recognized without this)")
	f.BoolVar(&tree, "tree", false, "show the DICOMDIR's patients, studies and series with the ordinal to select each by, their UIDs, dates, modalities, counts and sizes, and send nothing; no tenant or key is used")
	f.StringSliceVar(&selection, "select", nil, "upload only these records of the disc: ordinals of --tree (P1, P1.ST2, P1.ST2.SE3), Study or Series Instance UIDs, comma separated or repeated, or @FILE with one per line")
	f.BoolVar(&quiet, "quiet", false, "show neither the plan nor the progress on standard error; the report is still written")
	return cmd
}

// uploadArgs are what "upload" was asked.
type uploadArgs struct {
	tenant, receiver, report string
	paths                    []string
	dryRun, noWait, quiet    bool
	parallel                 int
	// dicomdir, tree and selection are the disc's flags.
	dicomdir  string
	tree      bool
	selection []string
	// labels are those the files are given, none for the naming rule's.
	labels upload.Labels
}

// upload runs the steps of an upload (package upload) and writes the plan,
// the progress and the report.
func (a *app) upload(ctx context.Context, cmd *cobra.Command, u uploadArgs) error {
	discs, sel, err := a.openDiscs(ctx, u)
	if err != nil {
		return err
	}
	defer closeDiscs(discs)
	if u.tree {
		return a.discTree(discs)
	}
	c, closeClient, err := a.open(cmd)
	if err != nil {
		return err
	}
	defer closeClient()
	who, err := upload.Who(ctx, c)
	if err != nil {
		return err
	}
	receivers, err := upload.Receivers(ctx, c, u.tenant, who.KeyID)
	if err != nil {
		return err
	}
	rc, chooseErr := upload.Choose(receivers, u.receiver, u.tenant, who)
	if chooseErr != nil && !u.dryRun {
		return chooseErr
	}
	show := !u.quiet && !a.opts.json
	prog := &uploadProgress{w: a.env.Stderr, on: show && output.IsTerminal(a.env.Stderr)}
	plan, err := upload.ScanDiscs(ctx, u.paths, discs, sel, upload.ScanOptions{OnFile: prog.scanned})
	prog.end()
	if err != nil {
		return err
	}
	if chooseErr == nil {
		plan.Fit(rc.FileBound())
	}
	labelsErr := chooseErr
	if chooseErr == nil {
		labelsErr = u.labels.Check(plan, rc, who, u.tenant)
	}
	if u.dryRun {
		rep := upload.Build(u.tenant, rc, plan, nil, nil)
		if err := a.uploadOut(rep, u.report, func(w io.Writer) error { return a.uploadPlan(w, rep, u.labels, true) }); err != nil {
			return err
		}
		return labelsErr
	}
	if plan.Files() == 0 {
		if show {
			_ = a.uploadPlan(a.env.Stderr, upload.Build(u.tenant, rc, plan, nil, nil), upload.Labels{}, false)
		}
		return fault.New(fault.Invalid, "no DICOM file to upload in the paths named")
	}
	if labelsErr != nil {
		return labelsErr
	}
	if show {
		if err := a.uploadPlan(a.env.Stderr, upload.Build(u.tenant, rc, plan, nil, nil), u.labels, false); err != nil {
			return err
		}
	}
	store, err := upload.NewSTOW(c, u.tenant, u.labels)
	if err != nil {
		return err
	}
	rep, runErr := upload.Run(ctx, c, store, plan, upload.RunOptions{
		Tenant: u.tenant, Receiver: rc, Caller: who, NoWait: u.noWait,
		Send:   upload.SendOptions{Parallel: u.parallel, OnProgress: prog.sending},
		Follow: upload.FollowOptions{OnUpdate: prog.following},
		OnSent: func(r *upload.Report) {
			prog.end()
			if show && !u.noWait && r.Totals.Stored > 0 && !r.Stopped {
				_, _ = fmt.Fprintf(a.env.Stderr, "sent: %d stored, %d refused%s; following the receptions until they settle (the receiver's quiet period is %s)\n",
					r.Totals.Stored, r.Totals.Refused, droppedNote(r.Totals.Dropped), rc.QuietPeriod)
			}
		},
	})
	prog.end()
	if rep == nil {
		return runErr
	}
	if err := a.uploadOut(rep, u.report, func(w io.Writer) error { return a.reportText(w, rep) }); err != nil {
		return err
	}
	if runErr != nil {
		return runErr
	}
	if !rep.Whole() {
		return &exitCodedError{code: 1, err: fault.New(fault.Precondition, "upload: "+uploadShort(rep)+"; the report says what to do")}
	}
	return nil
}

// uploadOut writes the report: its JSON document with --json, else the
// text; then the document to the --report file when one is named. Standard
// output comes first, so a report file that cannot be written (one made at
// that name during the upload, a folder that is not there) never hides what
// became of the files.
func (a *app) uploadOut(rep *upload.Report, file string, text func(w io.Writer) error) error {
	if err := a.write(func(w io.Writer) error {
		if a.opts.json {
			return output.JSONValue(w, rep)
		}
		return text(w)
	}); err != nil {
		return err
	}
	if file == "" {
		return nil
	}
	if err := newfile.Write(file, "upload report", func(w io.Writer) error { return output.JSONValue(w, rep) }); err != nil {
		return fault.Wrap(fault.KindOf(err), err, fault.Message(err)+"; the report is on standard output above")
	}
	return nil
}

// uploadShort says in one line what is left for a person.
func uploadShort(r *upload.Report) string {
	t := r.Totals
	var parts []string
	add := func(n int64, one, many string) {
		if n > 0 {
			parts = append(parts, nounCount(n, one, many))
		}
	}
	add(t.Quarantined, "file quarantined", "files quarantined")
	add(int64(t.Refused), "file refused", "files refused")
	add(int64(t.Unconfirmed), "file not confirmed", "files not confirmed")
	add(int64(t.NotSent), "file not sent", "files not sent")
	add(int64(t.Failed), "reception failed", "receptions failed")
	add(int64(t.Pending), "reception still being handled", "receptions still being handled")
	if r.Stopped {
		parts = append(parts, "stopped before the end")
	}
	if len(parts) == 0 {
		return "not everything is known to be archived"
	}
	return strings.Join(parts, ", ")
}

// receiverLine is the receiver as the plan and the report name it.
func receiverLine(rc upload.Receiver) string {
	if rc.Name == "" {
		return "no receiver"
	}
	return fmt.Sprintf("receiver %s (STOW-RS, %s, archives to %s)", output.Clean(rc.Name), rc.Deidentification(), output.Clean(rc.Storage))
}

// uploadPlan writes the plan, and the labels the files are given.
func (a *app) uploadPlan(w io.Writer, r *upload.Report, l upload.Labels, dry bool) error {
	if err := a.planText(w, r, dry); err != nil || !l.Any() {
		return err
	}
	study := "the study " + l.Study
	if l.Study == "" {
		study = "study labels the naming rule makes"
	}
	_, err := fmt.Fprintf(w, "\nThe files are archived under the patient %s, %s.\n", l.Patient, study)
	return err
}

// planText writes the plan: the studies to send and the files left out.
// dry says it is the result of --dry-run.
func (a *app) planText(w io.Writer, r *upload.Report, dry bool) error {
	head := "Plan"
	if dry {
		head = "Plan (dry run: nothing is sent)"
	}
	_, err := fmt.Fprintf(w, "%s: %s in %s (%s) to tenant %s through %s\n", head,
		nounCount(int64(r.Totals.Files), "file", "files"), nounCount(int64(len(r.Studies)), "study", "studies"),
		output.Human(r.Totals.Bytes), output.Clean(r.Tenant), receiverLine(r.Receiver))
	if err != nil {
		return err
	}
	if r.Receiver.Name != "" {
		if _, err := fmt.Fprintf(w, "The receiver is %s; it takes files of up to %s and requests of up to %s.\n",
			r.Receiver.State(), output.Human(r.Receiver.MaxFileBytes), output.Human(r.Receiver.MaxRequestBytes)); err != nil {
			return err
		}
	}
	if len(r.Studies) > 0 {
		rows := make([][]string, 0, len(r.Studies))
		for _, s := range r.Studies {
			rows = append(rows, []string{upload.StudyDate(output.Clean(s.Date)), output.Dash(strings.Join(s.Modalities, ",")), output.Dash(output.Clean(s.Description)),
				fmt.Sprint(s.Series), fmt.Sprint(s.Files), output.Human(s.Bytes)})
		}
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
		if err := output.Table(w, a.style(), []string{"STUDY DATE", "MODALITY", "DESCRIPTION", "SERIES", "FILES", "SIZE"}, rows); err != nil {
			return err
		}
	}
	if err := discText(w, r.Disc); err != nil {
		return err
	}
	return skippedText(w, r.Skipped)
}

// skippedText writes the files left out, counted by reason, then each
// path with its reason, at most maxListed.
func skippedText(w io.Writer, skipped []upload.Skip) error {
	if len(skipped) == 0 {
		return nil
	}
	counts := map[upload.SkipReason]int{}
	var reasons []upload.SkipReason
	for _, k := range skipped {
		if counts[k.Reason] == 0 {
			reasons = append(reasons, k.Reason)
		}
		counts[k.Reason]++
	}
	slices.Sort(reasons)
	var parts []string
	for _, r := range reasons {
		parts = append(parts, fmt.Sprintf("%d %s", counts[r], r.Words()))
	}
	if _, err := fmt.Fprintf(w, "\nLeft out (not sent): %s\n", strings.Join(parts, "; ")); err != nil {
		return err
	}
	for i, k := range skipped {
		if i == maxListed {
			_, err := fmt.Fprintf(w, "  and %d more (--json lists them all)\n", len(skipped)-maxListed)
			return err
		}
		line := fmt.Sprintf("  %s: %s", output.Clean(k.Path), k.Reason.Words())
		if k.Other != "" {
			line += " (" + output.Clean(k.Other) + ")"
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

// reportText writes the report: what was sent and answered, the
// receptions, the files refused and held with their next steps, the files
// left out, and the result in one line with what to do.
func (a *app) reportText(w io.Writer, r *upload.Report) error {
	t := r.Totals
	if _, err := fmt.Fprintf(w, "Uploaded to tenant %s through %s: %s of %s sent in %s, %d left out\n\n",
		output.Clean(r.Tenant), receiverLine(r.Receiver), nounCount(int64(t.Stored), "file stored", "files stored"),
		nounCount(int64(t.Files), "file", "files"), nounCount(int64(len(r.Studies)), "study", "studies"), t.Skipped); err != nil {
		return err
	}
	rows := make([][]string, 0, len(r.Studies))
	for _, s := range r.Studies {
		rows = append(rows, []string{upload.StudyDate(output.Clean(s.Date)), output.Dash(strings.Join(s.Modalities, ",")), output.Dash(output.Clean(s.Description)),
			fmt.Sprint(s.Files), fmt.Sprint(s.Stored), fmt.Sprint(s.Refused), fmt.Sprint(s.Dropped), fmt.Sprint(s.Unconfirmed + s.NotSent), output.Dash(strings.Join(s.Receptions, ","))})
	}
	if err := output.Table(w, a.style(), []string{"STUDY DATE", "MODALITY", "DESCRIPTION", "FILES", "STORED", "REFUSED", "DROPPED", "NOT CONFIRMED", "RECEPTION"}, rows); err != nil {
		return err
	}
	if len(r.Receptions) > 0 {
		rows := make([][]string, 0, len(r.Receptions))
		for _, rec := range r.Receptions {
			filed := "-"
			if rec.PatientLabel != "" {
				filed = output.Clean(rec.PatientLabel + "/" + rec.StudyLabel)
			}
			rows = append(rows, []string{output.Clean(rec.ID), rec.Step, fmt.Sprint(rec.Received), fmt.Sprint(rec.Archived),
				fmt.Sprint(rec.Duplicate), fmt.Sprint(rec.Quarantined), filed})
		}
		if _, err := fmt.Fprintln(w, "\nWhat the archive did"); err != nil {
			return err
		}
		if err := output.Table(w, a.style(), []string{"RECEPTION", "STEP", "RECEIVED", "ARCHIVED", "DUPLICATE", "QUARANTINED", "FILED AS"}, rows); err != nil {
			return err
		}
	}
	if err := issuesText(w, r); err != nil {
		return err
	}
	if err := heldText(w, r); err != nil {
		return err
	}
	if err := discText(w, r.Disc); err != nil {
		return err
	}
	if err := skippedText(w, r.Skipped); err != nil {
		return err
	}
	return resultText(w, r)
}

// issuesText writes each file the answers did not take, with why.
func issuesText(w io.Writer, r *upload.Report) error {
	var lines []string
	for _, s := range r.Studies {
		for _, is := range s.Issues {
			lines = append(lines, fmt.Sprintf("  %s: %s: %s", output.Clean(is.Path), strings.ReplaceAll(string(is.Outcome), "_", " "), output.Clean(is.Detail)))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(w, "\nNot taken by the server"); err != nil {
		return err
	}
	for i, l := range lines {
		if i == maxListed {
			_, err := fmt.Fprintf(w, "  and %d more (--json lists them all)\n", len(lines)-maxListed)
			return err
		}
		if _, err := fmt.Fprintln(w, l); err != nil {
			return err
		}
	}
	return nil
}

// heldText writes each file held in quarantine, with the command that
// shows it and the next step.
func heldText(w io.Writer, r *upload.Report) error {
	first := true
	for _, rec := range r.Receptions {
		for _, h := range rec.Held {
			if first {
				if _, err := fmt.Fprintln(w, "\nHeld in quarantine"); err != nil {
					return err
				}
				first = false
			}
			if h.ID == "" {
				// A count by reason, for a key that reads no record.
				if _, err := fmt.Fprintf(w, "  %d %s: %s\n    next: %s\n", h.Files, map[bool]string{true: "file", false: "files"}[h.Files == 1], h.Words, output.Clean(h.Next)); err != nil {
					return err
				}
				continue
			}
			line := fmt.Sprintf("  %s: %s", output.Clean(h.ID), h.Words)
			if h.Path != "" {
				line += " (" + output.Clean(h.Path) + ")"
			}
			if _, err := fmt.Fprintf(w, "%s\n    show: %s\n    next: %s\n", line, h.Show, output.Clean(h.Next)); err != nil {
				return err
			}
		}
	}
	return nil
}

// droppedNote is ", N dropped by a rule" when files were, else nothing, so an
// upload to a receiver without discard rules reads as before.
func droppedNote(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(", %d dropped by a rule of the receiver", n)
}

// resultText writes the result in one line and what to do next.
func resultText(w io.Writer, r *upload.Report) error {
	t := r.Totals
	var b strings.Builder
	fmt.Fprintf(&b, "\nResult: %d stored", t.Stored)
	if r.Followed {
		fmt.Fprintf(&b, ", %d archived, %d duplicate, %d quarantined", t.Archived, t.Duplicate, t.Quarantined)
	}
	fmt.Fprintf(&b, ", %d refused%s, %d not confirmed, %d left out.\n", t.Refused, droppedNote(t.Dropped), t.Unconfirmed+t.NotSent, t.Skipped)
	tenant, receiver := output.Clean(r.Tenant), output.Clean(r.Receiver.Name)
	switch {
	case r.Whole() && t.Stored == 0 && t.Dropped > 0:
		b.WriteString("Every file sent was dropped by a rule of the receiver, so nothing was stored.\n")
	case r.Whole() && r.Followed && t.Dropped > 0:
		b.WriteString("Every other file sent was archived or was already in the archive.\n")
	case r.Whole() && r.Followed:
		b.WriteString("Every file sent was archived or was already in the archive.\n")
	case r.Whole():
		fmt.Fprintf(&b, "%s; the receptions were not followed. See them with: nopacs reception list %s --receiver %s\n",
			map[bool]string{true: "Every other file was taken", false: "Every file was taken"}[t.Dropped > 0], tenant, receiver)
	}
	if t.Dropped > 0 {
		fmt.Fprintf(&b, "The receiver's active rules say which files are dropped, and why: nopacs route get %s %s\n", tenant, receiver)
	}
	if t.Unconfirmed+t.NotSent > 0 || r.Stopped {
		fmt.Fprintf(&b, "Next: run the same command again to send what was not confirmed; files the archive already holds come back as duplicates.\n")
	}
	if r.TimedOut || t.Pending > 0 {
		for _, rec := range r.Receptions {
			if !rec.Ended {
				fmt.Fprintf(&b, "Still being handled: nopacs reception show %s %s\n", tenant, output.Clean(rec.ID))
			}
		}
		if len(r.Receptions) == 0 {
			fmt.Fprintf(&b, "No reception was seen yet: nopacs reception list %s --receiver %s\n", tenant, receiver)
		}
	}
	for _, rec := range r.Receptions {
		if rec.Failure != "" {
			fmt.Fprintf(&b, "Reception %s failed (%s): nopacs reception show %s %s, then nopacs reception retry %s %s\n",
				output.Clean(rec.ID), output.Clean(rec.Failure), tenant, output.Clean(rec.ID), tenant, output.Clean(rec.ID))
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// uploadProgress draws the scan, the send and the follow on one line of a
// terminal, at most four times a second; off, it draws nothing.
type uploadProgress struct {
	mu   sync.Mutex
	w    io.Writer
	on   bool
	line progressLine
	last time.Time
}

// draw replaces the line with text, unless one was drawn a moment ago.
func (p *uploadProgress) draw(text string, now bool) {
	if !p.on {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !now && time.Since(p.last) < 250*time.Millisecond {
		return
	}
	p.last = time.Now()
	p.line.w = p.w
	p.line.draw(text)
}

// scanned draws the scan's count.
func (p *uploadProgress) scanned(n int) { p.draw(fmt.Sprintf("scanning: %d files read", n), false) }

// sending draws the send's progress.
func (p *uploadProgress) sending(pr upload.Progress) {
	text := fmt.Sprintf("sending: %d/%d files, %s of %s", pr.FilesDone, pr.FilesTotal, output.Human(pr.BytesDone), output.Human(pr.BytesTotal))
	if pr.Rate > 0 {
		text += ", " + output.Human(int64(pr.Rate)) + "/s"
	}
	if pr.Waiting != "" {
		text += "; " + pr.Waiting
	}
	p.draw(text, pr.Waiting != "")
}

// following draws how many receptions have ended.
func (p *uploadProgress) following(rs []upload.Reception) {
	ended := 0
	for _, r := range rs {
		if r.Ended {
			ended++
		}
	}
	p.draw(fmt.Sprintf("following: %d of %d receptions settled", ended, len(rs)), true)
}

// end finishes the line.
func (p *uploadProgress) end() {
	if !p.on {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.line.w = p.w
	p.line.end()
}
