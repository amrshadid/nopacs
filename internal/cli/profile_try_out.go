// SPDX-License-Identifier: Apache-2.0

// De-identification at the source: "profile try --local --out DIR" writes
// each file the check after passes, de-identified, on the machine that holds
// it. It fails closed: a file that is held, waits for a lookup code, or
// cannot be worked on is not written.

package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/lookupcsv"
	"github.com/amrshadid/nopacs/internal/cli/newfile"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/cli/pixeltemplate"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/trial"
)

// localFlags are the flags only a --local run takes, beside --template-file.
type localFlags struct {
	out     string
	lookups []string
}

// add registers the flags.
func (f *localFlags) add(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.out, "out", "", "with --local, write each file that passes the check after, de-identified, into DIR as study/series/instance.dcm named by the new UIDs; a file not written exits 5")
	cmd.Flags().StringArrayVar(&f.lookups, "lookup", nil, "with --local, the codes of a lookup table, TABLE=FILE, a CSV of value and code as a lookup import reads; repeat for more tables")
}

// localCodes reads the --lookup files. No message names a value of them,
// which may identify a person.
func localCodes(specs []string) ([]trial.LookupCode, error) {
	var out []trial.LookupCode
	seen := map[string]bool{}
	for _, spec := range specs {
		table, path, ok := strings.Cut(spec, "=")
		if !ok || path == "" {
			return nil, fault.New(fault.Invalid, "--lookup is TABLE=FILE")
		}
		if err := tenant.ValidateName("lookup table", table); err != nil {
			return nil, err
		}
		if seen[table] {
			return nil, fault.New(fault.Invalid, "--lookup gives the table "+table+" twice; put its codes in one file")
		}
		seen[table] = true
		entries, err := lookupcsv.ReadFile(path)
		if err != nil {
			return nil, err
		}
		codes := map[string]string{}
		for i, e := range entries {
			at := fmt.Sprintf("%s: entry %d", output.Clean(path), i+1)
			value := naming.TrimValue("LO", e.GetValue())
			if value == "" || strings.IndexByte(value, 0) >= 0 {
				return nil, fault.New(fault.Invalid, at+": the value is empty or holds a NUL")
			}
			if !tenant.ValidLookupCode(e.GetCode()) {
				return nil, fault.New(fault.Invalid, at+": a code is 1 to 16 of A-Z, 0-9 and _")
			}
			key := []byte(value)
			if e.GetIssuer() != nil || e.GetNamespace() != "" {
				key = naming.PatientIdentity{PatientID: value, Issuer: naming.TrimValue("LO", e.GetIssuer().GetIssuer()), Namespace: e.GetNamespace()}.Key()
			}
			if was, dup := codes[string(key)]; dup && was != e.GetCode() {
				return nil, fault.New(fault.Invalid, at+": the value has another code above")
			}
			codes[string(key)] = e.GetCode()
			out = append(out, trial.LookupCode{Table: table, Key: key, Code: e.GetCode()})
		}
	}
	return out, nil
}

// localInputs reads what a --local run takes beside its files: the lookup
// codes and the pixel templates.
func localInputs(lf *localFlags, templateFile string, t *trial.LocalTrial) error {
	codes, err := localCodes(lf.lookups)
	if err != nil {
		return err
	}
	t.Codes = codes
	if templateFile == "" {
		return nil
	}
	read, err := pixeltemplate.ReadFile(templateFile)
	if err != nil {
		return err
	}
	t.Templates, err = trial.CandidateTemplates(read)
	return err
}

// writtenFile is one input file's outcome in a run with --out.
type writtenFile struct {
	File    string `json:"file"`
	Written bool   `json:"written"`
	Output  string `json:"output,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// writtenRun is the answer of a run with --out.
type writtenRun struct {
	Checksum string        `json:"checksum"`
	Out      string        `json:"out"`
	Written  int           `json:"written"`
	Refused  int           `json:"notWritten"`
	Skipped  int           `json:"notDicomSkipped"`
	Other    int           `json:"notRegularSkipped"`
	Files    []writtenFile `json:"files"`
}

// deidentifyLocal runs the engine and the check after over the files and
// writes those that pass into the directory --out names. It returns a
// Precondition error when any file was not written.
func (a *app) deidentifyLocal(ctx context.Context, f *trialProfileFlags, lf *localFlags, templateFile string, paths []string) error {
	// Cleaned once, by its text, so the check below, the directory made and
	// every file written name one place: "link/../out" cleaned is "out",
	// while the system would follow the link first and make the
	// directory beside the link's target, inside an input.
	out := filepath.Clean(lf.out)
	run := writtenRun{Out: out}
	if err := apart(out, paths); err != nil {
		return err
	}
	// Made before anything is read, so a directory that cannot be made
	// fails the run at once. Owner only: the files are de-identified, but
	// not yet judged by the archive.
	if err := os.MkdirAll(out, 0o700); err != nil {
		return fault.Wrap(fault.Invalid, err, "cannot make --out "+out)
	}
	readsLabels := false
	res, err := a.tryLocal(ctx, f, lf, templateFile, paths, func(k trial.Kept) {
		w := writtenFile{File: k.Name}
		readsLabels = readsLabels || k.ReadsLabels
		switch {
		case k.Err != nil:
			w.Reason = fault.Message(k.Err)
		case !k.Writable:
			w.Reason = notWrittenReason(k)
		default:
			path, err := writeDeidentified(out, k)
			if err != nil {
				w.Reason = fault.Message(err)
			} else {
				w.Written, w.Output = true, path
			}
		}
		if w.Written {
			run.Written++
		} else {
			run.Refused++
		}
		run.Files = append(run.Files, w)
	}, func(regular bool) {
		if regular {
			run.Skipped++
		} else {
			run.Other++
		}
	})
	if err != nil {
		// A run cut short has written what it wrote: say which, or the
		// person cannot tell what is in the directory.
		if len(run.Files) > 0 {
			_ = a.write(func(w io.Writer) error {
				if a.opts.json {
					return output.JSONValue(w, run)
				}
				return a.writtenText(w, run, nil, readsLabels)
			})
		}
		return err
	}
	run.Checksum = res.GetChecksum()
	err = a.write(func(w io.Writer) error {
		if a.opts.json {
			return output.JSONValue(w, run)
		}
		return a.writtenText(w, run, res, readsLabels)
	})
	if err != nil {
		return err
	}
	if run.Refused > 0 {
		return fault.New(fault.Precondition, fmt.Sprintf("%d of %d files were not written", run.Refused, len(run.Files)))
	}
	return nil
}

// apart refuses a --out directory that is, or lies under, an input, and an
// input that lies under it: the next run would read what this one wrote and
// write it again under new UIDs, as further instances of the same images.
func apart(out string, inputs []string) error {
	dir, err := resolved(out)
	if err != nil {
		return fault.Wrap(fault.Invalid, err, "cannot read --out "+out)
	}
	for _, p := range inputs {
		in, err := resolved(p)
		if err != nil {
			return fault.Wrap(fault.Invalid, err, "cannot read "+p)
		}
		if within(dir, in) {
			return fault.New(fault.Invalid, "--out "+out+" is, or lies inside, the input "+p+": give a directory apart from what is read")
		}
		if within(in, dir) {
			return fault.New(fault.Invalid, "the input "+p+" lies under --out "+out+": what a run wrote is not read again")
		}
	}
	return nil
}

// resolved returns path absolute and clean, the links of the part of it that
// exists followed.
func resolved(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	rest := ""
	for at := abs; ; at = filepath.Dir(at) {
		real, err := filepath.EvalSymlinks(at)
		if err == nil {
			return filepath.Join(real, rest), nil
		}
		if filepath.Dir(at) == at {
			return abs, nil
		}
		rest = filepath.Join(filepath.Base(at), rest)
	}
}

// within reports whether path is dir or lies under it. The directories are
// compared as files, so a file system that ignores case does not hide it.
func within(path, dir string) bool {
	want, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for at := path; ; at = filepath.Dir(at) {
		if got, err := os.Stat(at); err == nil && os.SameFile(got, want) {
			return true
		}
		if filepath.Dir(at) == at {
			return false
		}
	}
}

// notWrittenReason words why a file the run worked on is not written, with
// no value of the file.
func notWrittenReason(k trial.Kept) string {
	r := k.Result
	if len(k.Tables) > 0 && r.GetVerdict() != v1.TrialVerdict_TRIAL_VERDICT_HELD {
		tables := slices.Sorted(slices.Values(k.Tables))
		return "no code in the lookup table " + strings.Join(tables, ", ") + " for a value of the file; give it with --lookup"
	}
	if r.GetVerdict() == v1.TrialVerdict_TRIAL_VERDICT_HELD {
		return holdText(r)
	}
	return "the check after did not pass it"
}

// writeDeidentified writes one passed file under dir, named by the UIDs the
// written file carries: never by the input's name or path, which may name a
// person. A receiver places a file by keyed remappings of these UIDs, and a
// file that kept one is held before it gets here. An existing file is never
// replaced.
func writeDeidentified(dir string, k trial.Kept) (string, error) {
	var names [3]string
	for i, tag := range []string{"0020000D", "0020000E", "00080018"} {
		v, ok := trial.ValueAt(k.Trial.After, tag)
		if !ok || uid.Check(v) != nil {
			return "", fault.New(fault.Precondition, "the de-identified file has no valid study, series and SOP instance UID to name it by")
		}
		names[i] = v
	}
	sub := filepath.Join(dir, names[0], names[1])
	if err := os.MkdirAll(sub, 0o700); err != nil {
		return "", fault.Wrap(fault.Internal, err, "writing the de-identified file: "+err.Error())
	}
	path := filepath.Join(sub, names[2]+".dcm")
	err := newfile.Write(path, "de-identified file", func(w io.Writer) error {
		if _, err := w.Write(k.Trial.Written); err != nil {
			return fault.Wrap(fault.Internal, err, "writing the de-identified file: "+err.Error())
		}
		return nil
	})
	return path, err
}

// writtenText writes a run with --out for a person.
func (a *app) writtenText(w io.Writer, run writtenRun, res *v1.TryProfileResponse, readsLabels bool) error {
	head := []output.Pair{{Label: "Out", Value: output.Clean(run.Out)}}
	// A run cut short has no answer to say which profile it ran.
	if res != nil {
		profile := "unsaved document"
		if v := res.GetVersion(); v != nil {
			profile = v.GetName() + "@" + strconv.Itoa(int(v.GetVersion()))
		}
		head = append([]output.Pair{{Label: "Profile", Value: output.Clean(profile)}, {Label: "Checksum", Value: run.Checksum}}, head...)
		if r := res.GetReceptionRefusal(); r != "" {
			head = append(head, output.Pair{Label: "A receiver refuses it", Value: output.Clean(r)})
		}
	}
	if err := output.Details(w, a.style(), head); err != nil {
		return err
	}
	rows := make([][]string, 0, len(run.Files))
	for _, f := range run.Files {
		result, what := "written", f.Output
		if !f.Written {
			result, what = "NOT written", f.Reason
		}
		rows = append(rows, []string{output.Clean(f.File), result, output.Clean(what)})
	}
	if err := output.Table(w, a.style(), []string{"FILE", "RESULT", "OUTPUT OR REASON"}, rows); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "\n%d file(s): %d written, %d not written\n", len(run.Files), run.Written, run.Refused)
	if run.Skipped > 0 {
		_, _ = fmt.Fprintf(w, "%d other file(s) under the directories do not begin as DICOM files and were not used\n", run.Skipped)
	}
	if run.Other > 0 {
		_, _ = fmt.Fprintf(w, "%d link(s) or other entries that are not regular files under the directories were not followed or read\n", run.Other)
	}
	if readsLabels {
		_, _ = fmt.Fprintln(w, "The profile writes the archive's labels or visit number, which only a server has: a file a rule writes one into is not written.")
	}
	_, _ = fmt.Fprintln(w, "UIDs, hashes, shifted dates and codes were made under keys of this run alone: they differ from a server's and from another run's. Lookup codes are those of --lookup.")
	return nil
}
