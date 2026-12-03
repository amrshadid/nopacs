package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// catalogOrderPrefix is what every name of a catalog order starts with.
const catalogOrderPrefix = "CATALOG_ORDER_"

// catalogFlags are the flags the three catalog lists share: how the rows are
// ordered and the span of time they were first archived in.
type catalogFlags struct {
	order    string
	from, to string
	prefix   string
	l        listFlags
}

// add registers the shared flags. The span is --since and --until, as every
// other list that bounds a time names it; --from and --to are their earlier
// names.
func (f *catalogFlags) add(a *app, cmd *cobra.Command, what string) {
	cmd.Flags().StringVar(&f.order, "order", "", "how to order the "+what+": "+strings.Join(enumNames(v1.CatalogOrder_name, catalogOrderPrefix), ", ")+" (default newest)")
	cmd.Flags().StringVar(&f.prefix, "label-prefix", "", "only the "+what+" whose label starts with this, ignoring case (order label)")
	cmd.Flags().StringVar(&f.from, "since", "", "only the "+what+" first archived at or after this time: a date, a time with its offset, or an age such as 7d (order newest)")
	cmd.Flags().StringVar(&f.to, "until", "", "only the "+what+" first archived before this time, written like --since (order newest)")
	enumCompletion(cmd, "order", v1.CatalogOrder_name, catalogOrderPrefix)
	f.l.add(cmd)
	a.renameFlags(cmd, "from", "since", "to", "until")
}

// read turns the shared flags into the contract's order and time bounds.
func (f *catalogFlags) read(a *app) (order v1.CatalogOrder, from, to *timestamppb.Timestamp, err error) {
	if err = f.l.check(); err != nil {
		return 0, nil, nil, err
	}
	if f.order != "" {
		if order, err = parseEnum[v1.CatalogOrder]("order", f.order, v1.CatalogOrder_name, catalogOrderPrefix); err != nil {
			return 0, nil, nil, err
		}
	}
	now := a.env.Now()
	if f.from != "" {
		t, err := parseTime("since", f.from, now, a.env.Location)
		if err != nil {
			return 0, nil, nil, err
		}
		from = timestamppb.New(t)
	}
	if f.to != "" {
		t, err := parseTime("until", f.to, now, a.env.Location)
		if err != nil {
			return 0, nil, nil, err
		}
		to = timestamppb.New(t)
	}
	if from != nil && to != nil && !to.AsTime().After(from.AsTime()) {
		return 0, nil, nil, fault.New(fault.Invalid, "--until must be after --since")
	}
	return order, from, to, nil
}

// rangeArgs requires between lo and hi positional arguments.
func rangeArgs(lo, hi int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) < lo || len(args) > hi {
			return fault.New(fault.Invalid, fmt.Sprintf("wrong number of arguments (want %d to %d, got %d); usage: %s", lo, hi, len(args), cmd.UseLine()))
		}
		return nil
	}
}

// newCatalog builds the catalog noun.
func (a *app) newCatalog() *cobra.Command {
	return group("catalog", "List a tenant's patients, studies and series",
		`List what a tenant's archive holds, as the catalog keeps it: its patients,
the studies of a patient and the series of a study, a page at a time. A table
is the default; --json writes one document with "more" (whether the server has
further rows) and, when the server knows it without counting, "totalCount".
Counts and sizes are the catalog's running totals. Every command takes the
tenant first and needs the reader role on it.`,
		a.newCatalogPatients(), a.newCatalogStudies(), a.newCatalogSeries(),
		hiddenAs(a.newCatalogPatients(), "subjects"), hiddenAs(a.newCatalogStudies(), "sessions"), hiddenAs(a.newCatalogSeries(), "scans"))
}

// totalNote says on standard error, for a table, how many rows match when the
// server knew it, with the noun in the singular for one.
func (a *app) totalNote(total *int64, one, many string) {
	if total == nil || a.opts.json {
		return
	}
	noun := many
	if *total == 1 {
		noun = one
	}
	_, _ = fmt.Fprintf(a.env.Stderr, "nopacs: %d %s in all\n", *total, noun)
}

// catalogOut writes a fetched list as JSON with its total, or as a table.
// field is the JSON field of the items and the plural of their noun; one is
// its singular.
func catalogOut[T proto.Message](a *app, field, one string, items []T, more bool, total *int64, table func() error) error {
	if a.opts.json {
		return a.write(func(w io.Writer) error { return output.JSONListTotal(w, field, items, more, total) })
	}
	if err := table(); err != nil {
		return err
	}
	if more {
		a.moreNote(len(items))
	}
	a.totalNote(total, one, field)
	return nil
}

// newCatalogPatients builds "catalog patients".
func (a *app) newCatalogPatients() *cobra.Command {
	var f catalogFlags
	cmd := &cobra.Command{
		Use:   "patients <tenant> [--label-prefix P] [--since T --until T] [--order O] [--limit N | --all]",
		Short: "List a tenant's patients, newest first or by label",
		Long: `List a tenant's patients with their study and instance counts and their
size. A page of 100 is shown by default; --limit N shows N and --all follows
every page. A label prefix needs the label order and a time span the newest
order, which is the default.`,
		Example: `  nopacs catalog patients lab1
  nopacs catalog patients lab1 --order label --label-prefix pat-a --all --json`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			order, from, to, err := f.read(a)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			var total *int64
			items, more, err := fetchPages(ctx, f.l, func(ctx context.Context, size int32, token string) ([]*v1.Patient, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListPatientsResponse, error) {
					return c.Catalog.ListPatients(ctx, &v1.ListPatientsRequest{Tenant: args[0], LabelPrefix: f.prefix, StartTime: from, EndTime: to, Order: order, PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				if res.TotalCount != nil {
					total = res.TotalCount
				}
				return res.GetPatients(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return catalogOut(a, "patients", "patient", items, more, total, func() error {
				rows := make([][]string, 0, len(items))
				for _, s := range items {
					rows = append(rows, []string{s.GetLabel(), count(s.GetStudyCount()), count(s.GetInstanceCount()), output.Human(s.GetSizeBytes()), a.when(s.GetArchiveTime())})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"PATIENT", "STUDIES", "INSTANCES", "SIZE", "FIRST ARCHIVED"}, rows)
				})
			})
		}),
	}
	f.add(a, cmd, "patients")
	return cmd
}

// count writes a count in decimal.
func count(n int64) string { return strconv.FormatInt(n, 10) }

// newCatalogStudies builds "catalog studies".
func (a *app) newCatalogStudies() *cobra.Command {
	var f catalogFlags
	var dateFrom, dateTo, modality, receiver string
	cmd := &cobra.Command{
		Use:   "studies <tenant> [<patient>|<id>] [--study-date-from D --study-date-to D] [--modality M] [--receiver R] [--order O] [--limit N | --all]",
		Short: "List a tenant's studies, or one patient's",
		Long: `List the studies of a tenant, or of one patient when it is named, with the
study date, the modalities, the series and instance counts and the size. A study
date range (YYYYMMDD, both ends inclusive) comes with --order study-date; a
modality or a receiver comes with the newest order, and the server refuses a
combination it does not serve.`,
		Example: `  nopacs catalog studies lab1 pat-3f9a
  nopacs catalog studies lab1 --modality MR --since 7d
  nopacs catalog studies lab1 --order study-date --study-date-from 20240101 --study-date-to 20241231`,
		Args: rangeArgs(1, 2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			order, from, to, err := f.read(a)
			if err != nil {
				return err
			}
			patient, patientID := "", ""
			if len(args) == 2 {
				patient = args[1]
			}
			// A patient named by its id (the shape "show" prints) is sent as
			// one, never as a label.
			if patientID = refID(patient, "patient"); patientID != "" {
				patient = ""
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			var total *int64
			items, more, err := fetchPages(ctx, f.l, func(ctx context.Context, size int32, token string) ([]*v1.Study, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListStudiesResponse, error) {
					return c.Catalog.ListStudies(ctx, &v1.ListStudiesRequest{
						Tenant: args[0], PatientLabel: patient, PatientId: patientID, LabelPrefix: f.prefix, StudyDateStart: dateFrom, StudyDateEnd: dateTo,
						Modality: modality, Receiver: receiver, StartTime: from, EndTime: to, Order: order, PageSize: size, PageToken: token,
					})
				})
				if err != nil {
					return nil, "", err
				}
				if res.TotalCount != nil {
					total = res.TotalCount
				}
				return res.GetStudies(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return catalogOut(a, "studies", "study", items, more, total, func() error {
				rows := make([][]string, 0, len(items))
				for _, s := range items {
					rows = append(rows, []string{
						s.GetPatientLabel(), s.GetLabel(), output.Value(s.GetValuesWithheld(), s.GetStudyDate()), output.Value(s.GetValuesWithheld(), strings.Join(s.GetModalities(), ",")),
						count(s.GetSeriesCount()), count(s.GetInstanceCount()), output.Human(s.GetSizeBytes()), output.Dash(s.GetReceiver()), a.when(s.GetArchiveTime()),
					})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"PATIENT", "STUDY", "STUDY DATE", "MODALITIES", "SERIES", "INSTANCES", "SIZE", "RECEIVER", "ARCHIVED"}, rows)
				})
			})
		}),
	}
	f.add(a, cmd, "studies")
	cmd.Flags().StringVar(&dateFrom, "study-date-from", "", "only studies whose study date is on or after this date, YYYYMMDD (order study-date)")
	cmd.Flags().StringVar(&dateTo, "study-date-to", "", "only studies whose study date is on or before this date, YYYYMMDD (order study-date)")
	cmd.Flags().StringVar(&modality, "modality", "", "only studies with a series of this modality, such as MR (order newest)")
	cmd.Flags().StringVar(&receiver, "receiver", "", "only studies first archived through the receiver of this name (order newest)")
	return cmd
}

// newCatalogSeries builds "catalog series".
func (a *app) newCatalogSeries() *cobra.Command {
	var f catalogFlags
	var modality, description, receiver string
	cmd := &cobra.Command{
		Use:   "series <tenant> [<patient> [<study>] | <id>] [--modality M] [--description-prefix P] [--receiver R] [--order O] [--limit N | --all]",
		Short: "List a tenant's series, a patient's, or a study's",
		Long: `List series with their modality, series number and description, instance count
and size. Name a patient to list its series, by label unless --order says
otherwise, and a study of it to list that study's, newest first. A
description prefix comes with --order series-description; a modality or a
receiver with the newest order, and the server refuses a combination it does
not serve.`,
		Example: `  nopacs catalog series lab1 pat-3f9a stu-81c2
  nopacs catalog series lab1 pat-3f9a
  nopacs catalog series lab1 --modality CT --json`,
		Args: rangeArgs(1, 3),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			order, from, to, err := f.read(a)
			if err != nil {
				return err
			}
			patient, study := "", ""
			if len(args) > 1 {
				patient = args[1]
			}
			if len(args) > 2 {
				study = args[2]
			}
			// One argument that is a patient's or a study's id names that
			// row instead of labels.
			patientID, studyID := "", ""
			if len(args) == 2 {
				switch level, _ := tenant.CatalogIDLevel(patient); level {
				case "patient":
					patientID, patient = patient, ""
				case "study":
					studyID, patient = patient, ""
				}
			}
			if f.order == "" {
				orderPatient, orderStudy := patient, study
				if patientID != "" || studyID != "" {
					orderPatient = "id"
				}
				if studyID != "" {
					orderStudy = "id"
				}
				order = seriesOrder(orderPatient, orderStudy, modality, receiver, from != nil || to != nil)
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			var total *int64
			items, more, err := fetchPages(ctx, f.l, func(ctx context.Context, size int32, token string) ([]*v1.Series, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListSeriesResponse, error) {
					return c.Catalog.ListSeries(ctx, &v1.ListSeriesRequest{
						Tenant: args[0], PatientLabel: patient, StudyLabel: study, PatientId: patientID, StudyId: studyID, LabelPrefix: f.prefix, Modality: modality,
						SeriesDescriptionPrefix: description, Receiver: receiver, StartTime: from, EndTime: to, Order: order, PageSize: size, PageToken: token,
					})
				})
				if err != nil {
					return nil, "", err
				}
				if res.TotalCount != nil {
					total = res.TotalCount
				}
				return res.GetSeries(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return catalogOut(a, "series", "series", items, more, total, func() error {
				rows := make([][]string, 0, len(items))
				for _, s := range items {
					rows = append(rows, []string{
						s.GetPatientLabel(), s.GetStudyLabel(), s.GetLabel(), output.Value(s.GetValuesWithheld(), s.GetModality()), seriesNumber(s),
						output.Value(s.GetValuesWithheld(), s.GetSeriesDescription()), count(s.GetInstanceCount()), output.Human(s.GetSizeBytes()), a.when(s.GetArchiveTime()),
					})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"PATIENT", "STUDY", "SERIES", "MODALITY", "NUMBER", "DESCRIPTION", "INSTANCES", "SIZE", "ARCHIVED"}, rows)
				})
			})
		}),
	}
	f.add(a, cmd, "series")
	cmd.Flags().StringVar(&modality, "modality", "", "only series of this modality, such as MR (order newest)")
	cmd.Flags().StringVar(&description, "description-prefix", "", "only series whose series description starts with this, ignoring case (order series-description)")
	cmd.Flags().StringVar(&receiver, "receiver", "", "only series first archived through the receiver of this name (order newest)")
	return cmd
}

// seriesOrder is the order "catalog series" asks for when --order is not
// given. The series of one patient are served by label only (the patient
// keeps no index of its series by time), so a patient named alone, with no
// filter the newest order needs, is listed by label; everything else is
// listed newest first, and a combination no index serves is refused by the
// server with the combinations it serves.
func seriesOrder(patient, study, modality, receiver string, span bool) v1.CatalogOrder {
	if patient != "" && study == "" && modality == "" && receiver == "" && !span {
		return v1.CatalogOrder_CATALOG_ORDER_LABEL
	}
	return v1.CatalogOrder_CATALOG_ORDER_UNSPECIFIED
}

// seriesNumber is a series' Series Number, or a dash when it has none.
func seriesNumber(s *v1.Series) string {
	if s.GetValuesWithheld() {
		return output.WithheldText
	}
	if s.SeriesNumber == nil {
		return "-"
	}
	return strconv.Itoa(int(s.GetSeriesNumber()))
}
