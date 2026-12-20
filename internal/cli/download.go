// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/cli/download"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newDownload builds "dataset download".
func (a *app) newDownload() *cobra.Command {
	var to, rate, layout, progress, mediaSyntax string
	var quiet, planOnly bool
	var parallel, mediaMax int
	var set downloadSet
	cmd := &cobra.Command{
		Use:   "download <tenant> [<patient>[/<study>[/<series>[/<instance>]]]...] --out <dir> [--exclude REF]... [--refs-file F | series filters | --search COND [--level L] [--refresh]] [--plan] [--parallel N] [--limit-rate R] [--selection F] [--layout bagit|media|bagit,media] [--media-syntax explicit]",
		Short: "Download chosen patients, studies, series or instances, checked as they arrive",
		Long: `Download the DICOM files of a chosen set, each as it was archived, byte for byte.

The set is any mix of: references after the tenant (a patient, one study of
it, one series, or one instance of a series by its id), a file of references
(--refs-file, one per line, - for standard input), the series a filter selects
(--modality, --description-prefix, --receiver, --since,
--until: the filters of catalog series, over the whole tenant), the rows a
search finds (--search), or, to resume, the set a --selection file from an
earlier run holds. A file that two references name is fetched once.

A search (--search CONDITION, written as in the search command; --level series,
study, patient or instance says what it lists, series by default, and
--level instance downloads exactly the instances found, one file each; references,
--refs-file and the series filters do not go with it) is frozen before the first
byte: the command lists every file of every row it finds and records them, with
the length and SHA-256 the archive announced, in the selection file, which a
search always has (<out>.selection.json unless --selection names another). A
series archived or a file added after that is not in the set. Run the command
again with --selection FILE alone, or with the same --search, to continue that
set: a file deleted since is named on standard error as removed, the rest is
fetched, and the command exits 4 (not found) at the end; a file edited since is
fetched as it is now and named as changed. The same file with another --search
is refused, naming the file. --refresh searches again into the same directory
and freezes a new set: files still in it are kept, new ones are fetched, and
files in the directory that are no longer in the set are named and never
deleted. A search finding more than 1,000,000 files is refused before any byte;
narrow the condition or search at the patient level.

Exclusions take a part out of a wider set: --exclude REF (repeated), or a line
of the file written !REF. "These three patients but not that study" is three
references and one exclusion. An exclusion that takes nothing out is named on
standard error, since it is most often a mistyped label.

The plan: before the first byte, the command lists what the set holds without
reading a file (patients, studies, series, files and bytes, what was excluded
and what is already whole in the directory) and shows it on standard error.
--plan shows it as the result and stops there: nothing is fetched, written or
recorded.

Layout: every file is written to
<dir>/<patient>/<study>/<series>/<instance id>.dcm, under the labels the
archive holds, so two series never share a directory. Directories are made
private to you (0700) and files too (0600), since they hold what the senders
sent. With --layout bagit the directory is a BagIt bag (RFC 8493): the files
under data/, bagit.txt, bag-info.txt, manifest-sha256.txt (the SHA-256 the
server announced and this command checked) and tagmanifest-sha256.txt, written
when every file of the set is whole. Any BagIt tool can validate it.

With --layout media the directory is a DICOM file-set (PS3.10), the layout of a
disc or a drive the IHE Portable Data for Imaging profile expects: the files
are under DICOM/P0000001/S0000001/R0000001/I0000001 (a patient, study, series
and instance numbered in the order the archive lists them, each name 8 upper
case characters and no extension), and a DICOMDIR at the root indexes them,
made from each file's header (pixel data is not read) and written, with the
File-set ID taken from the directory's name, only when every file of the set is
whole and checked. The bytes are the archived bytes. A set that is all in
Explicit VR Little Endian meets the transfer syntax rule of PS3.11's STD-GEN-CD
profile, and the command says so; any other set claims no profile, and the
command names the syntaxes it holds. --media-syntax explicit asks the server,
for each instance stored in another syntax, for a copy in Explicit VR Little
Endian made without loss (the transfer-syntax of WADO-RS, so the key needs the
reader role on the tenant's DICOMweb too); an instance the server cannot
convert stays as stored and is named. A de-identifying tenant archives under
UIDs its DICOMweb does not answer, so none is converted there. A rerun
continues the same set, each file under the name it had, and rebuilds the
DICOMDIR at its end; one stopped half way never leaves an old DICOMDIR. A set
of more than --media-max-instances (default 100,000) instances is refused before
the first byte, since the DICOMDIR is built whole in memory. With --layout
bagit,media the file-set is inside the bag's data/.

Checking: the server announces each file with its length and SHA-256 before its
bytes, and the file is checked against them as it arrives. A file is written as
<name>.part and renamed only when it is whole and correct. A file that does not
match is removed, named on standard error, and the command exits 10 (data
loss) after the rest are done. So is a file the archive itself refuses as
missing or damaged on its storage: its partial copy is removed, it is named,
and every other file of the set is still fetched and checked. A lost
connection, a refused key or a stop (Ctrl-C) still ends the run at once.

Parallel: --parallel streams (default 4, at most 16) run at once, each a run of
consecutive files of one series. The server refuses a caller past its own bound
(the setting read.per-caller) instead of queueing it; this command then waits,
with growing pauses, holds fewer streams, and tries one more after a quiet
stretch, so it settles at what the server allows instead of failing.
--limit-rate bounds the bytes per second of all streams together, such as
10MiB.

Resuming: run the same command again after an interruption. Files already
complete (same length and SHA-256) are skipped without being fetched again; a
.part is continued with an HTTP range request guarded by the file's checksum
as its validator, so it can never join the bytes of two versions. With
--selection FILE, the files that are whole are recorded in FILE (replaced
atomically as the download goes), and a rerun skips each of them without
reading it again when it is still as recorded; a file that differs is read and
checked as before, so the record only saves time.

Progress is one overall line (files, bytes, rate, time left) on standard error
on a terminal; --quiet turns it off. --progress json writes one JSON document
per line to standard error instead, for a program that drives the command (see
the command line page of the documentation for its fields). The result is on
standard output. Needs the reader role on the tenant.`,
		Example: `  nopacs dataset download lab1 pat-3f9a --out ./out
  nopacs dataset download lab1 pat-3f9a pat-77b1 --exclude pat-3f9a/stu-81c2 --out ./out --plan
  nopacs dataset download lab1 pat-3f9a/stu-81c2/ser-07d4/1.2.840.113619.2.55.3.7 --out ./out --quiet
  nopacs dataset download lab1 --refs-file series.txt --out ./out --parallel 8 --selection ./out.selection.json
  nopacs dataset download lab1 --modality MR --since 30d --out ./mr --limit-rate 50MiB
  nopacs dataset download lab1 --search 'Modality == "PT" and StudyDate >= 2024-01-01' --out ./pt
  nopacs dataset download lab1 --search 'ImageType == "LOCALIZER"' --level instance --out ./localizers
  nopacs dataset download lab1 pat-3f9a --out ./bag --layout bagit --progress json
  nopacs dataset download lab1 pat-3f9a/stu-81c2 --out ./DISC --layout media --media-syntax explicit`,
		Args: rangeArgs(1, 100000),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(to) == "" {
				return fault.New(fault.Invalid, "--out must name the directory to download into")
			}
			if parallel < 1 || parallel > download.MaxParallel {
				return fault.New(fault.Invalid, fmt.Sprintf("--parallel %d is not from 1 to %d", parallel, download.MaxParallel))
			}
			var limit int64
			if rate != "" {
				var err error
				if limit, err = parseSize("limit-rate", strings.TrimSuffix(rate, "/s")); err != nil {
					return err
				}
				if limit < 1 {
					return fault.New(fault.Invalid, "--limit-rate must be at least 1 byte per second")
				}
			}
			lay, err := downloadLayout(layout)
			if err != nil {
				return err
			}
			if mediaSyntax != "stored" && mediaSyntax != "explicit" {
				return fault.New(fault.Invalid, fmt.Sprintf("--media-syntax %q is not one of: stored, explicit", output.Clean(mediaSyntax)))
			}
			if mediaMax < 1 {
				return fault.New(fault.Invalid, "--media-max-instances must be at least 1")
			}
			if _, media, _ := downloadLayoutKinds(lay); !media && (mediaSyntax != "stored" || cmd.Flags().Changed("media-max-instances")) {
				return fault.New(fault.Invalid, "--media-syntax and --media-max-instances are for a file-set: add --layout media")
			}
			rep, err := a.downloadReporter(progress, quiet)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			if set.search != "" && set.selection == "" {
				// A frozen set lives in the selection file, so a search always has one.
				set.selection = filepath.Clean(to) + ".selection.json"
			}
			ch, err := a.downloadRefs(ctx, cmd, c, args[0], args[1:], &set)
			if err != nil {
				return err
			}
			opts := download.Options{
				Client: c, Tenant: args[0], Refs: ch.refs, Exclude: ch.excludes, Dir: to, PlanOnly: planOnly,
				Search: ch.search, Frozen: ch.frozen, Refresh: set.refresh,
				OnNote:   func(m string) { _, _ = fmt.Fprintf(a.env.Stderr, "nopacs: %s\n", m) },
				Parallel: parallel, LimitRate: limit, SelectionPath: set.selection, Layout: lay,
				FileSetID: download.FileSetID(filepath.Base(filepath.Clean(to))), MediaExplicit: mediaSyntax == "explicit", MaxMedia: mediaMax,
				OnProgress: rep.show, OnFailure: rep.failure, OnThrottle: rep.throttled, OnPlan: rep.plan,
			}
			if planOnly {
				// The plan is the result: it goes to standard output, and only
				// the exclusions that took nothing out to standard error.
				opts.OnProgress, opts.OnPlan = nil, func(p download.Plan) {
					for _, ref := range p.Unmatched {
						unmatchedLine(a.env.Stderr, ref)
					}
				}
			}
			res, err := download.Run(ctx, opts)
			rep.end()
			if err != nil {
				return err
			}
			if planOnly {
				return a.writePlan(args[0], to, res.Plan)
			}
			return a.downloadResult(args[0], to, set.selection, lay, res)
		}),
	}
	cmd.Flags().StringVar(&to, "out", "", "the directory to download into (made when missing)")
	cmd.Flags().BoolVar(&quiet, "quiet", false, "show no progress on standard error (the same as --progress none)")
	cmd.Flags().BoolVar(&planOnly, "plan", false, "show what the set holds (patients, studies, series, files, bytes, what is excluded and already whole) and stop: nothing is fetched or written")
	cmd.Flags().IntVar(&parallel, "parallel", download.DefaultParallel, fmt.Sprintf("how many streams to hold open at once, from 1 to %d; lowered by itself when the server refuses one", download.MaxParallel))
	cmd.Flags().StringVar(&rate, "limit-rate", "", "the most bytes per second all streams receive together, such as 10MiB (default: no bound)")
	cmd.Flags().StringVar(&layout, "layout", "plain", "plain: <patient>/<study>/<series>/<id>.dcm under --out; bagit: a BagIt bag (RFC 8493) in --out; media: a DICOM file-set with a DICOMDIR (PS3.10); bagit,media: the file-set inside the bag")
	cmd.Flags().StringVar(&mediaSyntax, "media-syntax", "stored", "with --layout media: stored (the archived bytes) or explicit (a lossless copy in Explicit VR Little Endian of each instance stored in another syntax, which the server makes)")
	cmd.Flags().IntVar(&mediaMax, "media-max-instances", download.DefaultMaxMedia, "with --layout media: the most instances a file-set may hold; a larger set is refused before any byte")
	cmd.Flags().StringVar(&progress, "progress", "auto", "auto (a line on a terminal), text, json (one JSON document per line on standard error) or none")
	_ = cmd.RegisterFlagCompletionFunc("layout", cobra.FixedCompletions([]string{"plain", "bagit", "media", "bagit,media"}, cobra.ShellCompDirectiveNoFileComp))
	_ = cmd.RegisterFlagCompletionFunc("media-syntax", cobra.FixedCompletions([]string{"stored", "explicit"}, cobra.ShellCompDirectiveNoFileComp))
	_ = cmd.RegisterFlagCompletionFunc("progress", cobra.FixedCompletions([]string{"auto", "text", "json", "none"}, cobra.ShellCompDirectiveNoFileComp))
	set.add(cmd)
	_ = cmd.MarkFlagRequired("out")
	a.renameFlags(cmd, "to", "out", "archived-since", "since", "archived-until", "until")
	return cmd
}

// downloadLayout turns the --layout value into the package's.
func downloadLayout(s string) (string, error) {
	if s == "plain" {
		return "", nil
	}
	l, err := download.NormalLayout(s)
	if err != nil {
		return "", fault.New(fault.Invalid, fmt.Sprintf("--layout %q is not one of: plain, bagit, media, bagit,media", output.Clean(s)))
	}
	return l, nil
}

// downloadLayoutKinds says whether a layout of the package's is a bag and
// whether it is a file-set.
func downloadLayoutKinds(l string) (bag, media bool, err error) {
	return strings.Contains(l, download.LayoutBagIt), strings.Contains(l, download.LayoutMedia), nil
}

// downloadReporter picks how progress is shown from --progress and --quiet.
func (a *app) downloadReporter(mode string, quiet bool) (downloadReporter, error) {
	switch mode {
	case "auto", "text", "json", "none":
	default:
		return nil, fault.New(fault.Invalid, fmt.Sprintf("--progress %q is not one of: auto, text, json, none", output.Clean(mode)))
	}
	switch {
	case quiet || mode == "none":
		return silentReporter{w: a.env.Stderr}, nil
	case mode == "json":
		return &jsonLines{w: a.env.Stderr}, nil
	case mode == "text" || output.IsTerminal(a.env.Stderr):
		return &progressLine{w: a.env.Stderr}, nil
	}
	return silentReporter{w: a.env.Stderr}, nil
}

// downloadJSON is the document of "download --json".
type downloadJSON struct {
	Tenant    string   `json:"tenant"`
	Directory string   `json:"directory"`
	Files     int64    `json:"files"`
	Bytes     int64    `json:"bytes"`
	Skipped   int64    `json:"skipped"`
	Resumed   int64    `json:"resumed"`
	Total     int64    `json:"total"`
	Failed    []string `json:"failed"`
	// Selection is the selection file written, when one was named.
	Selection string `json:"selection,omitempty"`
	// Layout is "bagit", "media" or "bagit,media" when a bag or a file-set
	// was written.
	Layout string `json:"layout,omitempty"`
	// Media says what a file-set is: how many instances its DICOMDIR indexes,
	// the transfer syntaxes they are in, the PS3.11 profile the set meets,
	// and the instances left in their stored syntax.
	Media *mediaJSON `json:"media,omitempty"`
	// Removed names the files of a frozen set the archive no longer holds.
	Removed []string `json:"removed,omitempty"`
	// Changed counts the files of a frozen set fetched with another SHA-256
	// than the frozen one.
	Changed int64 `json:"changed,omitempty"`
	// NoLongerInSet names the files a --refresh left out of the new set; they
	// stay on disk.
	NoLongerInSet []string `json:"noLongerInSet,omitempty"`
	// Seconds is how long the download took.
	Seconds float64 `json:"seconds"`
	// Plan is what the set held when it was listed.
	Plan planJSON `json:"plan"`
}

// mediaJSON is the "media" object of "download --json".
type mediaJSON struct {
	Instances int `json:"instances"`
	// Syntaxes counts the instances by transfer syntax UID.
	Syntaxes map[string]int `json:"transferSyntaxes"`
	// Profile is the PS3.11 profile the set meets, or empty when it claims
	// none.
	Profile string `json:"profile,omitempty"`
	// Converted counts the instances replaced by a lossless copy in Explicit
	// VR Little Endian; Kept names those that stayed as stored.
	Converted int      `json:"converted,omitempty"`
	Kept      []string `json:"kept,omitempty"`
	// DICOMDIRBytes is the size of the index.
	DICOMDIRBytes int64 `json:"dicomdirBytes"`
}

// mediaDoc returns the "media" object of a file-set's result, nil for none.
func mediaDoc(m *download.MediaReport) *mediaJSON {
	if m == nil {
		return nil
	}
	return &mediaJSON{Instances: m.Instances, Syntaxes: m.Syntaxes, Profile: m.Profile, Converted: m.Converted, Kept: m.Kept, DICOMDIRBytes: m.DICOMDIRBytes}
}

// mediaSentence says what a file-set is, for a person: the profile it meets,
// or the syntaxes that keep it from meeting one.
func mediaSentence(m *download.MediaReport) string {
	if m.Profile != "" {
		return fmt.Sprintf("DICOM file-set written (%s indexed; every instance in Explicit VR Little Endian: meets the transfer syntax rule of PS3.11 %s)", nounCount(int64(m.Instances), "instance", "instances"), m.Profile)
	}
	var syn []string
	for u, n := range m.Syntaxes {
		syn = append(syn, fmt.Sprintf("%s: %d", u, n))
	}
	sort.Strings(syn)
	return fmt.Sprintf("DICOM file-set written (%s indexed; it claims no PS3.11 profile, since its instances are in more than Explicit VR Little Endian: %s)", nounCount(int64(m.Instances), "instance", "instances"), strings.Join(syn, ", "))
}

// downloadResult writes what the download did, and fails it when a file did
// not match what the server announced.
func (a *app) downloadResult(tenant, dir, selection, layout string, r *download.Result) error {
	failed := r.Failures
	if failed == nil {
		failed = []string{}
	}
	if err := a.write(func(w io.Writer) error {
		if a.opts.json {
			return output.JSONValue(w, downloadJSON{Tenant: tenant, Directory: dir, Files: r.Files, Bytes: r.Bytes, Skipped: r.Skipped, Resumed: r.Resumed, Total: r.Total, Failed: failed, Selection: selection, Layout: layout, Media: mediaDoc(r.Media), Removed: r.Removed, Changed: r.Changed, NoLongerInSet: r.NoLongerInSet, Seconds: roundSeconds(r.Elapsed), Plan: planDoc(r.Plan)})
		}
		_, err := fmt.Fprintf(w, "downloaded %s (%s) to %s: %d resumed, %d already complete, %d failed", nounCount(r.Files, "file", "files"), output.Human(r.Bytes), output.Clean(dir), r.Resumed, r.Skipped, len(failed))
		if r.Bag != "" {
			_, err = fmt.Fprint(w, "; BagIt bag written")
		}
		if r.Media != nil {
			_, err = fmt.Fprint(w, "; "+mediaSentence(r.Media))
		}
		if err == nil {
			_, err = fmt.Fprintln(w)
		}
		return err
	}); err != nil {
		return err
	}
	if !a.opts.json && len(r.NoLongerInSet) > 0 {
		_, _ = fmt.Fprintf(a.env.Stderr, "nopacs: %s no longer in the set and kept in %s: %s\n", nounCount(int64(len(r.NoLongerInSet)), "file is", "files are"), output.Clean(dir), output.Clean(strings.Join(r.NoLongerInSet, ", ")))
	}
	if len(r.Failures) > 0 {
		what := fmt.Sprintf("%d files did not match what the archive announced, or the archive reported them damaged, and were removed", len(r.Failures))
		if len(r.Failures) == 1 {
			what = "1 file did not match what the archive announced, or the archive reported it damaged, and was removed"
		}
		return fault.New(fault.DataLoss, what+"; every other file of the set was fetched and checked: "+output.Clean(strings.Join(r.Failures, "; ")))
	}
	if len(r.Removed) > 0 {
		return fault.New(fault.NotFound, fmt.Sprintf("%s removed from the archive since the set was frozen; every other file of the set was fetched and checked: %s", nounCount(int64(len(r.Removed)), "file was", "files were"), output.Clean(strings.Join(r.Removed, ", "))))
	}
	return nil
}

// roundSeconds is a duration in seconds to the millisecond.
func roundSeconds(d time.Duration) float64 {
	return float64(d.Round(time.Millisecond)) / float64(time.Second)
}
