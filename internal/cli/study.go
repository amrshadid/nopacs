// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newStudy builds the study noun.
func (a *app) newStudy() *cobra.Command {
	return group("study", "Show a study, how it arrived, and open it in an outside viewer",
		`A study is one DICOM study of one patient, as the catalog holds it; "study
show" shows its catalog row with its counts. Its files arrive in one or more
arrivals: the files that came together, ended when the sender went quiet for the
receiver's quiet period. A later file of the same study starts another arrival.
"study link" makes a link that opens the one study, read-only, in a DICOMweb
viewer outside your platform.

Every command takes the tenant first and needs the reader role on the tenant; a
key that sees only masked values may use them, since they show labels and counts
only, and its links show only what it may see itself.`,
		a.newStudyShow(), a.newStudyIngest(), a.newStudyLinks())
}

// studyPath reads a study given as <patient>/<study>.
func studyPath(arg string) (patient, study string, err error) {
	ref, err := splitRef(arg, 2, 2, "a study: use <patient>/<study>")
	if err != nil {
		return "", "", err
	}
	for _, p := range ref {
		if err := label.Check(p); err != nil {
			return "", "", fault.New(fault.Invalid, fmt.Sprintf("%q is not a label: %s", output.Clean(p), err))
		}
	}
	return ref[0], ref[1], nil
}

// newStudyIngest builds "study ingest".
func (a *app) newStudyIngest() *cobra.Command {
	return &cobra.Command{
		Use:   "ingest <tenant> <patient>/<study>",
		Short: "List every arrival of a study, with its step and what it brought",
		Long: `List every arrival of a study, the earliest first: its reception, its step, its
counts, and what it brought, the series it archived into and the files it
quarantined by reason. It is what the study_settled event says, read at any
time: a platform that missed the event, or started after it, reads the same
facts here. "Settled" means quiet, not whole: a sender that pauses past the
receiver's quiet period makes another arrival.

The study is found by its present labels; its arrivals are those of its study.
An arrival that failed before anything was archived has no study to name: find
it with "reception list --step failed".`,
		Example: `  nopacs study ingest lab1 pat-01/stu-01
  nopacs study ingest lab1 pat-01/stu-01 --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			patient, study, err := studyPath(args[1])
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetStudyIngestResponse, error) {
				return c.Receptions.GetStudyIngest(ctx, &v1.GetStudyIngestRequest{Tenant: args[0], PatientLabel: patient, StudyLabel: study})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error { return a.writeIngest(w, res) })
		}),
	}
}

// writeIngest writes a study's arrivals for a person: a table of them, then
// each one's series and quarantined files.
func (a *app) writeIngest(w io.Writer, res *v1.GetStudyIngestResponse) error {
	rows := make([][]string, 0, len(res.GetArrivals()))
	for _, r := range res.GetArrivals() {
		cn := r.GetCounts()
		rows = append(rows, []string{
			strconv.Itoa(int(r.GetArrival())), r.GetReception(), output.ReceptionStep(r.GetStep()),
			strconv.FormatInt(cn.GetFilesReceived(), 10), strconv.FormatInt(cn.GetFilesArchived(), 10),
			strconv.FormatInt(cn.GetFilesDuplicate(), 10), strconv.FormatInt(cn.GetFilesQuarantined(), 10),
			strconv.Itoa(len(r.GetSummary().GetSeries())), a.when(r.GetStartTime()), a.whenOr(r.GetEndTime(), "-"),
		})
	}
	if err := output.Table(w, a.style(), []string{"ARRIVAL", "RECEPTION", "STEP", "RECEIVED", "ARCHIVED", "DUPLICATE", "QUARANTINED", "SERIES", "STARTED", "ENDED"}, rows); err != nil {
		return err
	}
	for _, r := range res.GetArrivals() {
		s := r.GetSummary()
		if len(s.GetSeries()) == 0 && len(s.GetQuarantined()) == 0 && r.GetFailure() == "" {
			continue
		}
		if _, err := fmt.Fprintf(w, "\nArrival %d (%s):\n", r.GetArrival(), r.GetReception()); err != nil {
			return err
		}
		if r.GetFailure() != "" {
			if _, err := fmt.Fprintf(w, "  failed: %s\n", output.Clean(r.GetFailure())); err != nil {
				return err
			}
		}
		for _, sc := range s.GetSeries() {
			if _, err := fmt.Fprintf(w, "  series %s: %s now, %s\n", output.Clean(sc.GetLabel()), nounCount(sc.GetInstancesArchivedNow(), "instance", "instances"), output.Human(sc.GetBytes())); err != nil {
				return err
			}
		}
		if s.GetSeriesTruncated() {
			if _, err := fmt.Fprintln(w, "  (only the first series are listed)"); err != nil {
				return err
			}
		}
		for _, q := range s.GetQuarantined() {
			if _, err := fmt.Fprintf(w, "  quarantined for %s: %s\n", enumWord(q.GetCode().String(), "QUARANTINE_REASON_"), nounCount(q.GetFiles(), "file", "files")); err != nil {
				return err
			}
		}
	}
	if res.GetArrivalsTruncated() {
		if _, err := fmt.Fprintln(w, "\n(only the first arrivals are listed)"); err != nil {
			return err
		}
	}
	state := "every arrival has ended"
	if !res.GetSettled() {
		state = "an arrival is still in progress"
	}
	_, err := fmt.Fprintln(w, "\n"+strings.ToUpper(state[:1])+state[1:]+".")
	return err
}
