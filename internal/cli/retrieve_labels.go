// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/labelscsv"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/upload"
)

// labelFlags are the flags of "node retrieve" that say the labels its studies
// are archived under.
type labelFlags struct {
	file string
	one  upload.Labels
}

// add declares the flags on cmd.
func (l *labelFlags) add(cmd *cobra.Command) {
	f := cmd.Flags()
	f.StringVar(&l.file, "labels", "", "a CSV of the labels each study is archived under, its first line study_instance_uid,patient_label,study_label; at most 200 studies; without --study or --from-query the studies are the file's")
	f.StringVar(&l.one.Patient, "patient-label", "", "archive the one study of --study under this patient label instead of the naming rule's; never a name, an id or a date of the patient")
	f.StringVar(&l.one.Study, "study-label", "", "the one study's label; with --patient-label")
	cmd.MarkFlagsMutuallyExclusive("labels", "patient-label")
	cmd.MarkFlagsMutuallyExclusive("labels", "study-label")
}

// givenLabels are the labels a retrieve gives, and how a message names each.
type givenLabels struct {
	labels []tenant.GivenLabels
	place  func(i int, field string) string
	// lines are the lines of the file they were read from, nil for flags.
	lines []string
}

// read returns the labels the flags give the studies of --study, and refuses
// what the server would, before it is asked anything.
func (l *labelFlags) read(cmd *cobra.Command, studyUIDs []string) (givenLabels, error) {
	if l.file != "" {
		f, err := labelscsv.ReadFile(l.file)
		if err != nil {
			return givenLabels{}, err
		}
		out := givenLabels{labels: f.Labels, place: f.Place}
		for i, g := range f.Labels {
			if len(studyUIDs) > 0 && !slices.Contains(studyUIDs, g.StudyUID) {
				return givenLabels{}, fault.New(fault.Invalid, f.Place(i, tenant.GivenLabelsUID)+": is a study --study does not name")
			}
			out.lines = append(out.lines, strconv.Itoa(f.Line(i)))
		}
		return out, nil
	}
	for _, g := range []struct{ flag, value string }{{"labels", l.file}, {"patient-label", l.one.Patient}, {"study-label", l.one.Study}} {
		if g.value == "" && cmd.Flags().Changed(g.flag) {
			return givenLabels{}, fault.New(fault.Invalid, "--"+g.flag+" is empty; leave it out for the receiver's naming rule to make the label")
		}
	}
	if err := l.one.Validate(); err != nil || !l.one.Any() {
		return givenLabels{}, err
	}
	if len(studyUIDs) != 1 {
		return givenLabels{}, fault.New(fault.Invalid, "--patient-label and --study-label are of one study: name it alone with --study, or give each study its labels in a file with --labels")
	}
	place := func(int, string) string { return "the labels given" }
	return givenLabels{labels: []tenant.GivenLabels{{StudyUID: studyUIDs[0], Patient: l.one.Patient, Study: l.one.Study}}, place: place}, nil
}

// messages are the labels as the request carries them.
func (g givenLabels) messages() []*v1.StudyLabels {
	var out []*v1.StudyLabels
	for _, l := range g.labels {
		out = append(out, &v1.StudyLabels{StudyInstanceUid: l.StudyUID, PatientLabel: l.Patient, StudyLabel: l.Study})
	}
	return out
}

// entryOfLabels is how the server names an entry of a request's labels, with a
// field of it or without.
var entryOfLabels = regexp.MustCompile(`labels\[(\d{1,4})\](?:\.([a-z_]+))?`)

// placed returns err with each entry of the labels the server names said as the
// person wrote it: the line of the file and its column, or the flags.
func (g givenLabels) placed(err error) error {
	var ce *client.CallError
	if len(g.labels) == 0 || !errors.As(err, &ce) {
		return err
	}
	return ce.Reworded(entryOfLabels.ReplaceAllStringFunc(fault.Message(ce), func(s string) string {
		m := entryOfLabels.FindStringSubmatch(s)
		i, err := strconv.Atoi(m[1])
		if err != nil || i >= len(g.labels) {
			return s
		}
		return g.place(i, m[2])
	}))
}

// retrievePlan writes what a retrieve would do, for --dry-run: how many
// studies, and the labels by the line of the file that gives them. No study's
// UID is written beside its labels: a terminal's text is copied and kept, and
// the two together tie the node's study to the archive's.
func (a *app) retrievePlan(node string, studies int, g givenLabels) error {
	return a.write(func(w io.Writer) error {
		what := "the studies the query matches when it runs"
		if studies > 0 {
			what = strconv.Itoa(studies) + " studies"
		}
		if _, err := fmt.Fprintf(w, "dry run: this would pull %s from node %s; nothing was sent, and the node was not asked\n", what, output.Clean(node)); err != nil {
			return err
		}
		if len(g.labels) == 0 {
			_, err := fmt.Fprintln(w, "the receiver's naming rule makes their labels")
			return err
		}
		if _, err := fmt.Fprintf(w, "%d would be archived under the labels given, any other as if none were given:\n", len(g.labels)); err != nil {
			return err
		}
		rows := make([][]string, 0, len(g.labels))
		for i, l := range g.labels {
			study, line := l.Study, "-"
			if study == "" {
				study = "(the one it has, or the naming rule's)"
			}
			if g.lines != nil {
				line = g.lines[i]
			}
			rows = append(rows, []string{line, output.Clean(l.Patient), output.Clean(study)})
		}
		return output.Table(w, a.style(), []string{"LINE", "PATIENT LABEL", "STUDY LABEL"}, rows)
	})
}
