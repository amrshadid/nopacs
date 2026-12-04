// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// createSendBatch runs "job create" for many targets: those of a file or
// those a search matches, sent to the server as one batch send, which
// makes one job per target.
func (a *app) createSendBatch(ctx context.Context, cmd *cobra.Command, args []string, sender, idempotencyKey, file, search, level string, wait bool) error {
	switch {
	case len(args) != 1:
		return fault.New(fault.Invalid, "name the targets with one reference, with --file LIST or with --from-search CONDITION, one of the three")
	case (file == "") == (search == ""):
		return fault.New(fault.Invalid, "name the targets with --file LIST or with --from-search CONDITION, one of the two")
	case level != "" && search == "":
		return fault.New(fault.Invalid, "--level goes with --from-search")
	case wait:
		return fault.New(fault.Invalid, "--wait follows one job; a batch makes one per target: follow each with job watch")
	}
	b := &v1.SendBatchJob{Sender: sender, Query: search, Level: level}
	if file != "" {
		refs, err := a.readTargetsFile(file)
		if err != nil {
			return err
		}
		for _, r := range refs {
			t := &v1.SendTarget{PatientLabel: r[0]}
			if len(r) > 1 {
				t.StudyLabel = r[1]
			}
			if len(r) > 2 {
				t.SeriesLabel = r[2]
			}
			b.Targets = append(b.Targets, t)
		}
	}
	c, closeClient, err := a.open(cmd)
	if err != nil {
		return err
	}
	defer closeClient()
	res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.CreateJobResponse, error) {
		return c.Jobs.CreateJob(ctx, &v1.CreateJobRequest{Tenant: args[0], Kind: &v1.CreateJobRequest_SendBatch{SendBatch: b}, IdempotencyKey: idempotencyKey})
	})
	if err != nil {
		return err
	}
	return messageOut(a, res, func(w io.Writer) error {
		jobs := res.GetJobs()
		if _, err := fmt.Fprintf(w, "%d send jobs to %s, one per target\n\n", len(jobs), output.Clean(sender)); err != nil {
			return err
		}
		rows := make([][]string, 0, len(jobs))
		for _, j := range jobs {
			rows = append(rows, []string{output.Clean(j.GetId()), output.JobState(j.GetState()), output.JobTarget(j.GetSend())})
		}
		if err := output.Table(w, a.style(), []string{"ID", "STATE", "SENDS"}, rows); err != nil {
			return err
		}
		if len(jobs) > 0 {
			base, _ := strings.CutSuffix(jobs[0].GetId(), "-1")
			_, err = fmt.Fprintf(w, "\nthe batch's jobs are %s-1 to %s-%d; follow one with: nopacs job watch %s <id>\n",
				output.Clean(base), output.Clean(base), len(jobs), output.Clean(args[0]))
		}
		return err
	})
}
