// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// "patient show" and "study show" with --ids read many rows by stable id in
// one call, for a list of ids a platform or a script kept.

// idsFlag is the flag naming the stable ids to show.
const idsFlag = "ids"

// showArgs returns the arguments of a show command: the tenant and one
// reference, or the tenant alone when --ids names the rows.
func showArgs(cmd *cobra.Command, args []string) error {
	if cmd.Flags().Changed(idsFlag) {
		return exactArgs(1)(cmd, args)
	}
	return exactArgs(2)(cmd, args)
}

// showPatients shows the patients of the ids given.
func (a *app) showPatients(ctx context.Context, cmd *cobra.Command, tenant string, ids []string) error {
	c, closeClient, err := a.open(cmd)
	if err != nil {
		return err
	}
	defer closeClient()
	res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.BatchGetPatientsResponse, error) {
		return c.Catalog.BatchGetPatients(ctx, &v1.BatchGetPatientsRequest{Tenant: tenant, Ids: ids})
	})
	if err != nil {
		return err
	}
	return messageOut(a, res, func(w io.Writer) error {
		rows := make([][]string, 0, len(res.GetPatients()))
		for _, s := range res.GetPatients() {
			withheld := s.GetCountsWithheld()
			rows = append(rows, []string{s.GetId(), s.GetLabel(), output.Count(s.GetStudyCount(), withheld),
				output.Count(s.GetInstanceCount(), withheld), sizeOr(s.GetSizeBytes(), withheld), a.when(s.GetArchiveTime())})
		}
		return output.Table(w, a.style(), []string{"ID", "PATIENT", "STUDIES", "INSTANCES", "SIZE", "FIRST ARCHIVED"}, rows)
	})
}

// showStudies shows the studies of the ids given.
func (a *app) showStudies(ctx context.Context, cmd *cobra.Command, tenant string, ids []string) error {
	c, closeClient, err := a.open(cmd)
	if err != nil {
		return err
	}
	defer closeClient()
	res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.BatchGetStudiesResponse, error) {
		return c.Catalog.BatchGetStudies(ctx, &v1.BatchGetStudiesRequest{Tenant: tenant, Ids: ids})
	})
	if err != nil {
		return err
	}
	return messageOut(a, res, func(w io.Writer) error {
		rows := make([][]string, 0, len(res.GetStudies()))
		for _, s := range res.GetStudies() {
			withheld := s.GetValuesWithheld()
			rows = append(rows, []string{s.GetId(), s.GetPatientLabel(), s.GetLabel(), output.Value(withheld, s.GetStudyDate()),
				output.Value(withheld, s.GetStudyDescription()), output.Count(s.GetSeriesCount(), s.GetCountsWithheld())})
		}
		return output.Table(w, a.style(), []string{"ID", "PATIENT", "STUDY", "DATE", "DESCRIPTION", "SERIES"}, rows)
	})
}
