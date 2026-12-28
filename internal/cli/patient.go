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
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newPatient builds the patient noun.
func (a *app) newPatient() *cobra.Command {
	return group("patient", "Show a patient of the archive",
		`A patient is one person or animal of a tenant, named by its label after
de-identification. "catalog patients" lists them; "patient show" shows one with
its counts. Every command takes the tenant first and needs the reader role on
the tenant.`,
		a.newPatientShow())
}

// newPatientShow builds "patient show".
func (a *app) newPatientShow() *cobra.Command {
	var ids []string
	cmd := &cobra.Command{
		Use:   "show <tenant> <patient|id> | show <tenant> --ids ID,...",
		Short: "Show one patient with its studies, instances and size",
		Long: `Show the catalog's row of one patient: how many studies and instances it has,
their size, when it was first archived and last changed. "catalog studies
<tenant> <patient>" lists its studies. --ids shows up to 100 patients by their
stable ids in one call; an id that names no patient any more is left out.`,
		Example: `  nopacs patient show lab1 pat-3f9a
  nopacs patient show lab1 --ids pat_7k2qx4m9a3hd5w6e,pat_b3nq8s2xk5tj7vza
  nopacs patient show lab1 pat_7k2qx4m9a3hd5w6e
  nopacs patient show lab1 pat-3f9a --json`,
		Args: showArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed(idsFlag) {
				return a.showPatients(ctx, cmd, args[0], ids)
			}
			req := &v1.GetPatientRequest{Tenant: args[0], PatientLabel: args[1]}
			if id := refID(args[1], "patient"); id != "" {
				req.PatientLabel, req.Id = "", id
			} else if err := label.Check(args[1]); err != nil {
				return fault.New(fault.Invalid, fmt.Sprintf("%q is not a label: %s", output.Clean(args[1]), err))
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetPatientResponse, error) {
				return c.Catalog.GetPatient(ctx, req)
			})
			if err != nil {
				return err
			}
			s := res.GetPatient()
			var held string
			var studies []*v1.Study
			var more bool
			if !a.opts.json {
				held = coveringHold(ctx, c, cmd, args[0], s.GetLabel(), "")
				studies, more, _ = studiesOf(ctx, c, cmd, args[0], s.GetLabel())
			}
			return messageOut(a, res, func(w io.Writer) error {
				pairs := []output.Pair{{Label: "Patient", Value: s.GetLabel()}}
				pairs = append(pairs, a.verboseOnly("ID", s.GetId())...)
				pairs = append(pairs,
					output.Pair{Label: "Studies", Value: output.Count(s.GetStudyCount(), s.GetCountsWithheld())},
					output.Pair{Label: "Instances", Value: output.Count(s.GetInstanceCount(), s.GetCountsWithheld())},
					output.Pair{Label: "Size", Value: sizeOr(s.GetSizeBytes(), s.GetCountsWithheld())},
					output.Pair{Label: "Archived", Value: a.when(s.GetArchiveTime())},
					output.Pair{Label: "Updated", Value: a.when(s.GetUpdateTime())})
				if held != "" {
					pairs = append(pairs, output.Pair{Label: "Held", Value: held})
				}
				if err := output.Details(w, a.style(), pairs); err != nil {
					return err
				}
				return a.studiesTable(w, args[0], s.GetLabel(), studies, more)
			})
		}),
	}
	cmd.Flags().StringSliceVar(&ids, idsFlag, nil, "show the patients of these stable ids (pat_...), comma-separated, at most 100")
	return cmd
}

// newStudyShow builds "study show".
func (a *app) newStudyShow() *cobra.Command {
	var ids []string
	cmd := &cobra.Command{
		Use:   "show <tenant> <patient>/<study>|<id> | show <tenant> --ids ID,...",
		Short: "Show one study with its UID, series, instances and size",
		Long: `Show the catalog's row of one study: its Study Instance UID and date, the
modalities of its series, how many series and instances it has, their size, its
storage and the receiver its first file came through. A key that sees only
masked values is shown the labels and counts, the study's values withheld.
"catalog series <tenant> <patient>/<study>" lists its series; "study ingest"
shows how it arrived. --ids shows up to 100 studies by their stable ids in one
call; an id that names no study any more is left out.`,
		Example: `  nopacs study show lab1 pat-3f9a/stu-81c2
  nopacs study show lab1 --ids stu_7k2qx4m9a3hd5w6e,stu_b3nq8s2xk5tj7vza
  nopacs study show lab1 pat-3f9a/stu-81c2 --json`,
		Args: showArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed(idsFlag) {
				return a.showStudies(ctx, cmd, args[0], ids)
			}
			req := &v1.GetStudyRequest{Tenant: args[0], Id: refID(args[1], "study")}
			if req.Id == "" {
				var err error
				if req.PatientLabel, req.StudyLabel, err = studyPath(args[1]); err != nil {
					return err
				}
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetStudyResponse, error) {
				return c.Catalog.GetStudy(ctx, req)
			})
			if err != nil {
				return err
			}
			s := res.GetStudy()
			withheld := s.GetValuesWithheld()
			var held string
			var series []*v1.Series
			var more bool
			if !a.opts.json {
				held = coveringHold(ctx, c, cmd, args[0], s.GetPatientLabel(), s.GetLabel())
				series, more, _ = seriesOf(ctx, c, cmd, args[0], s.GetPatientLabel(), s.GetLabel())
			}
			return messageOut(a, res, func(w io.Writer) error {
				pairs := []output.Pair{{Label: "Patient", Value: s.GetPatientLabel()}, {Label: "Study", Value: s.GetLabel()}}
				pairs = append(pairs, a.verboseOnly("ID", s.GetId())...)
				pairs = append(pairs, a.verboseOnly("Patient id (archive)", s.GetPatientId())...)
				pairs = append(pairs, []output.Pair{
					{Label: "Study UID", Value: output.Value(withheld, s.GetStudyInstanceUid())},
					{Label: "Study date", Value: output.Value(withheld, s.GetStudyDate())},
					{Label: "Modalities", Value: output.Value(withheld, strings.Join(s.GetModalities(), ", "))},
					{Label: "Series", Value: output.Count(s.GetSeriesCount(), s.GetCountsWithheld())},
					{Label: "Instances", Value: output.Count(s.GetInstanceCount(), s.GetCountsWithheld())},
					{Label: "Size", Value: sizeOr(s.GetSizeBytes(), s.GetCountsWithheld())},
					{Label: "Storage", Value: output.Dash(s.GetStorage())},
					{Label: "Receiver", Value: output.Dash(s.GetReceiver())},
					{Label: "Archived", Value: a.when(s.GetArchiveTime())},
					{Label: "Updated", Value: a.when(s.GetUpdateTime())},
				}...)
				if d := s.GetStudyDescription(); d != "" {
					pairs = append(pairs, output.Pair{Label: "Description", Value: output.Clean(d)})
				}
				if held != "" {
					pairs = append(pairs, output.Pair{Label: "Held", Value: held})
				}
				if err := output.Details(w, a.style(), pairs); err != nil {
					return err
				}
				return a.seriesTable(w, args[0], s.GetPatientLabel(), s.GetLabel(), series, more)
			})
		}),
	}
	cmd.Flags().StringSliceVar(&ids, idsFlag, nil, "show the studies of these stable ids (stu_...), comma-separated, at most 100")
	return cmd
}
