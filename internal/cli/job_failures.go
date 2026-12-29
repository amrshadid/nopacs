// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// newJobFailures builds "job failures".
func (a *app) newJobFailures() *cobra.Command {
	var warnings bool
	var l listFlags
	cmd := &cobra.Command{
		Use:   "failures <tenant> <id> [--warnings]",
		Short: "List the instances a job did not send, with the peer's reason",
		Long: `List the instances a job did not send: those the peer refused or that were
refused before they reached it (a class or transfer syntax the peer does not
take, an instance whose stored bytes were not what was archived), each with the
peer's status and a reason. --warnings adds the instances the peer kept with a
warning, since it changed what it keeps. How many are kept is the setting
job.failures-kept; past it each is still counted in "job show", and not listed.
An instance is named by its catalog id (its SOP Instance UID) and its series'
labels; no other value from its file is shown.

The peer's status is a DICOM status in hexadecimal (a DIMSE peer's C-STORE
status, PS3.7 Annex C, or a stow peer's Failure or Warning Reason), or, for a
stow request the peer refused whole, its HTTP status in decimal after "HTTP",
such as "HTTP 415".`,
		Example: `  nopacs job failures lab1 job_8Qm2
  nopacs job failures lab1 job_8Qm2 --warnings --all --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			failures, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.JobFailure, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListJobFailuresResponse, error) {
					return c.Jobs.ListJobFailures(ctx, &v1.ListJobFailuresRequest{Tenant: args[0], Id: args[1], IncludeWarnings: warnings, PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetFailures(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOut(a, "failures", failures, more, func() error {
				rows := make([][]string, 0, len(failures))
				for _, f := range failures {
					status := peerStatus(f)
					rows = append(rows, []string{
						f.GetPatientLabel() + "/" + f.GetStudyLabel() + "/" + f.GetSeriesLabel(), f.GetInstanceId(),
						output.JobFailureCode(f.GetCode()), status, output.Dash(f.GetDetail()), a.when(f.GetTime()),
					})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"SERIES", "INSTANCE", "WHY", "PEER STATUS", "DETAIL", "TIME"}, rows)
				})
			})
		}),
	}
	cmd.Flags().BoolVar(&warnings, "warnings", false, "also list the instances the peer kept with a warning")
	l.add(cmd)
	return cmd
}

// peerStatus writes a failure's peer status as a person reads it: an HTTP
// status in decimal after "HTTP" (RFC 9110 15), a DICOM status in
// hexadecimal (PS3.7 Annex C), "-" for none.
func peerStatus(f *v1.JobFailure) string {
	switch {
	case f.GetPeerStatus() == 0:
		return "-"
	case f.GetPeerStatusHttp():
		return "HTTP " + strconv.Itoa(int(f.GetPeerStatus()))
	}
	return fmt.Sprintf("%04X", f.GetPeerStatus())
}
