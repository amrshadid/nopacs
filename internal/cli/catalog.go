// SPDX-License-Identifier: Apache-2.0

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
	// orders are the orders the noun's list serves: the contract names
	// study-date for studies only and series-description for series only.
	orders map[int32]string
}

// catalogNeed is a filter a catalog list was given and the one order that
// serves it.
type catalogNeed struct {
	flag  string
	order v1.CatalogOrder
}

// catalogOrders is the part of the contract's order names a noun serves.
func catalogOrders(extra ...v1.CatalogOrder) map[int32]string {
	m := map[int32]string{}
	for _, o := range append([]v1.CatalogOrder{v1.CatalogOrder_CATALOG_ORDER_NEWEST, v1.CatalogOrder_CATALOG_ORDER_LABEL}, extra...) {
		if name, ok := v1.CatalogOrder_name[int32(o)]; ok && o != 0 {
			m[int32(o)] = name
		}
	}
	return m
}

// orderName is the name a person types for an order.
func orderName(o v1.CatalogOrder) string {
	return enumNames(map[int32]string{int32(o): v1.CatalogOrder_name[int32(o)]}, catalogOrderPrefix)[0]
}

// add registers the shared flags. The span is --since and --until, as every
// other list that bounds a time names it; --from and --to are their earlier
// names.
func (f *catalogFlags) add(a *app, cmd *cobra.Command, what string, extra ...v1.CatalogOrder) {
	f.orders = catalogOrders(extra...)
	cmd.Flags().StringVar(&f.order, "order", "", "how to order the "+what+": "+strings.Join(enumNames(f.orders, catalogOrderPrefix), ", ")+" (default: the order the filters given need, else newest)")
	cmd.Flags().StringVar(&f.prefix, "label-prefix", "", "only the "+what+" whose label starts with this, ignoring case (order label)")
	cmd.Flags().StringVar(&f.from, "since", "", "only the "+what+" first archived at or after this time: a date, a time with its offset, or an age (a number and s, m, h, d or w) such as 7d (order newest)")
	cmd.Flags().StringVar(&f.to, "until", "", "only the "+what+" first archived before this time, written like --since (order newest)")
	enumCompletion(cmd, "order", f.orders, catalogOrderPrefix)
	f.l.add(cmd)
	a.renameFlags(cmd, "from", "since", "to", "until")
}

// chooseOrder is the order a list asks for: the one --order names, else the
// one the filters given need, so a person never has to know which index serves
// a filter. A filter no order but one serves is refused with the flag to add
// when --order says another, and two filters that need different orders are
// refused naming both: the server serves no such combination.
func chooseOrder(explicit v1.CatalogOrder, needs []catalogNeed) (v1.CatalogOrder, error) {
	var first *catalogNeed
	for i, n := range needs {
		switch {
		case explicit != 0 && n.order != explicit:
			return 0, fault.New(fault.Invalid, fmt.Sprintf("%s is served in the %s order only: give --order %s, not --order %s", n.flag, orderName(n.order), orderName(n.order), orderName(explicit)))
		case first == nil:
			first = &needs[i]
		case first.order != n.order:
			return 0, fault.New(fault.Invalid, fmt.Sprintf("%s (the %s order) and %s (the %s order) cannot be given together: use one of them", first.flag, orderName(first.order), n.flag, orderName(n.order)))
		}
	}
	if explicit != 0 || first == nil {
		return explicit, nil
	}
	return first.order, nil
}

// read turns the shared flags into the contract's order and time bounds. The
// needs are the filters the command itself holds, besides the label prefix and
// the span of time.
func (f *catalogFlags) read(a *app, needs ...catalogNeed) (order v1.CatalogOrder, from, to *timestamppb.Timestamp, err error) {
	if err = f.l.check(); err != nil {
		return 0, nil, nil, err
	}
	if f.order != "" {
		if order, err = parseEnum[v1.CatalogOrder]("order", f.order, f.orders, catalogOrderPrefix); err != nil {
			return 0, nil, nil, err
		}
	}
	if f.prefix != "" {
		needs = append(needs, catalogNeed{"--label-prefix", v1.CatalogOrder_CATALOG_ORDER_LABEL})
	}
	if f.from != "" {
		needs = append(needs, catalogNeed{"--since", v1.CatalogOrder_CATALOG_ORDER_NEWEST})
	}
	if f.to != "" {
		needs = append(needs, catalogNeed{"--until", v1.CatalogOrder_CATALOG_ORDER_NEWEST})
	}
	if order, err = chooseOrder(order, needs); err != nil {
		return 0, nil, nil, err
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
	if len(items) == 0 {
		if err := a.write(func(w io.Writer) error {
			_, err := fmt.Fprintln(w, emptyLine(field))
			return err
		}); err != nil {
			return err
		}
	} else if err := table(); err != nil {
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
every page. A label prefix is served in the label order and a time span in the
newest order; the command chooses the order the filters need, and --order
names one when no filter does.`,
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
					w := s.GetCountsWithheld()
					rows = append(rows, []string{s.GetLabel(), output.Count(s.GetStudyCount(), w), output.Count(s.GetInstanceCount(), w), sizeOr(s.GetSizeBytes(), w), a.when(s.GetArchiveTime())})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"PATIENT", "STUDIES", "INSTANCES", "SIZE", "FIRST ARCHIVED"}, rows)
				})
			})
		}),
	}
	f.add(a, cmd, "patients", 0)
	return cmd
}

// needIf adds a filter and its order to needs when the filter was given.
func needIf(needs []catalogNeed, given bool, flag string, order v1.CatalogOrder) []catalogNeed {
	if given {
		needs = append(needs, catalogNeed{flag, order})
	}
	return needs
}

// count writes a count in decimal.
func count(n int64) string { return strconv.FormatInt(n, 10) }

// sizeOr writes a size in bytes as a person reads it, or the word withheld
// when the server withheld the row's counts (counts_withheld): it clears
// them to 0, which read as a number would say the row is empty.
func sizeOr(n int64, withheld bool) string {
	if withheld {
		return output.Withheld
	}
	return output.Human(n)
}

// countIf words a number that 0 says is not there: empty for 0.
func countIf(n int64) string {
	if n == 0 {
		return ""
	}
	return count(n)
}

// newCatalogStudies builds "catalog studies".
func (a *app) newCatalogStudies() *cobra.Command {
	var f catalogFlags
	var dateFrom, dateTo, modality, receiver, changedSince string
	cmd := &cobra.Command{
		Use:   "studies <tenant> [<patient>|<id>] [--study-date-from D --study-date-to D] [--modality M] [--receiver R] [--changed-since T] [--order O] [--limit N | --all]",
		Short: "List a tenant's studies, or one patient's",
		Long: `List the studies of a tenant, or of one patient when it is named, with the
study date, the modalities, the series and instance counts and the size. A study
date range (2024-01-31 or DICOM's 20240131, both ends inclusive) is served in the study-date order; a
modality or a receiver in the newest order. The command chooses the order the
filters need, refuses filters that need different orders, and the server
refuses a combination it does not serve.

--since finds studies by when they were first archived, so it misses a study
that gained a series later; --changed-since finds studies by when they last
gained a series or an instance (not a relabel or a deletion), most recently
changed first, and comes with no other filter. The time is the archive
step's, taken before its files are written: when you poll, ask again from
your last time minus a margin longer than the longest archive step, and drop
studies already seen; 'nopacs tenant watch --type study-settled' is the
exact feed.

--order visit lists one patient's studies by study date, the earliest first
(an undated study before them, two of one date in the order they arrived).
VISIT is a study's place in that order, counted when it is read, and VISIT NO
is the number its label's {@visit} was given when it first arrived: a study
dated earlier that arrives later is visit 1 with the next number, and nothing
is renamed.`,
		Example: `  nopacs catalog studies lab1 pat-3f9a
  nopacs catalog studies lab1 sub-042 --order visit
  nopacs catalog studies lab1 --changed-since 1d
  nopacs catalog studies lab1 --modality MR --since 7d
  nopacs catalog studies lab1 --study-date-from 2024-01-01 --study-date-to 2024-12-31`,
		Args: rangeArgs(1, 2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			newest, byDate := v1.CatalogOrder_CATALOG_ORDER_NEWEST, v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE
			var needs []catalogNeed
			needs = needIf(needs, dateFrom != "", "--study-date-from", byDate)
			needs = needIf(needs, dateTo != "", "--study-date-to", byDate)
			needs = needIf(needs, modality != "", "--modality", newest)
			needs = needIf(needs, receiver != "", "--receiver", newest)
			needs = needIf(needs, changedSince != "", "--changed-since", newest)
			order, from, to, err := f.read(a, needs...)
			if err != nil {
				return err
			}
			if order == v1.CatalogOrder_CATALOG_ORDER_VISIT && len(args) < 2 {
				return fault.New(fault.Invalid, "--order visit lists one patient's studies in the order they were made: name the patient")
			}
			var changed *timestamppb.Timestamp
			if changedSince != "" {
				if len(args) == 2 || modality != "" || receiver != "" || from != nil || to != nil {
					return fault.New(fault.Invalid, "--changed-since comes with no patient, --modality, --receiver, --since or --until: it lists the studies changed since a time, most recently changed first")
				}
				t, err := parseTime("changed-since", changedSince, a.env.Now(), a.env.Location)
				if err != nil {
					return err
				}
				changed = timestamppb.New(t)
			}
			if dateFrom, err = parseStudyDate("study-date-from", dateFrom); err != nil {
				return err
			}
			if dateTo, err = parseStudyDate("study-date-to", dateTo); err != nil {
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
						Modality: modality, Receiver: receiver, StartTime: from, EndTime: to, ChangedSince: changed, Order: order, PageSize: size, PageToken: token,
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
				// A study's place among its patient's studies and the visit
				// number its label was given, shown when the server answers
				// them.
				visits := false
				for _, s := range items {
					visits = visits || s.GetVisitIndex() > 0
				}
				rows := make([][]string, 0, len(items))
				for _, s := range items {
					row := []string{s.GetPatientLabel(), s.GetLabel()}
					if visits {
						row = append(row, count(s.GetVisitIndex()), count(s.GetVisitNumber()))
					}
					rows = append(rows, append(row,
						output.Value(s.GetValuesWithheld(), s.GetStudyDate()), output.Value(s.GetValuesWithheld(), strings.Join(s.GetModalities(), ",")),
						output.Count(s.GetSeriesCount(), s.GetCountsWithheld()), output.Count(s.GetInstanceCount(), s.GetCountsWithheld()), sizeOr(s.GetSizeBytes(), s.GetCountsWithheld()),
						output.Dash(s.GetReceiver()), a.when(s.GetArchiveTime()),
					))
				}
				head := []string{"PATIENT", "STUDY"}
				if visits {
					head = append(head, "VISIT", "VISIT NO")
				}
				head = append(head, "STUDY DATE", "MODALITIES", "SERIES", "INSTANCES", "SIZE", "RECEIVER", "ARCHIVED")
				return a.write(func(w io.Writer) error { return output.Table(w, a.style(), head, rows) })
			})
		}),
	}
	f.add(a, cmd, "studies", v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE, v1.CatalogOrder_CATALOG_ORDER_VISIT)
	cmd.Flags().StringVar(&dateFrom, "study-date-from", "", "only studies whose study date is on or after this date: 2024-01-31 or DICOM's 20240131 (order study-date)")
	cmd.Flags().StringVar(&dateTo, "study-date-to", "", "only studies whose study date is on or before this date, written like --study-date-from (order study-date)")
	cmd.Flags().StringVar(&modality, "modality", "", "only studies with a series of this modality, such as MR (order newest)")
	cmd.Flags().StringVar(&receiver, "receiver", "", "only studies first archived through the receiver of this name (order newest)")
	cmd.Flags().StringVar(&changedSince, "changed-since", "", "only studies that gained a series or instance at or after this time, written like --since; unlike --since, which is when a study was first archived, this finds a study that gained a series later")
	return cmd
}

// newCatalogSeries builds "catalog series".
func (a *app) newCatalogSeries() *cobra.Command {
	var f catalogFlags
	var modality, description, receiver string
	var unrecorded bool
	cmd := &cobra.Command{
		Use:   "series <tenant> [<patient>[/<study>] | <id>] [--modality M] [--description-prefix P] [--receiver R] [--no-defacing-record] [--order O] [--limit N | --all]",
		Short: "List a tenant's series, a patient's, or a study's",
		Long: `List series with their modality, series number and description, instance count
and size. Name a patient to list its series, by label unless --order says
otherwise, and a study of it to list that study's, newest first. A
description prefix is served in the series-description order; a modality or a
receiver in the newest order. The command chooses the order the filters need,
and the server refuses a combination it does not serve.

--no-defacing-record lists the CT and MR series no record says were judged for
removing the face: those archived where defacing was off, and those an earlier
version left alone without saying so. Look at them after turning defacing on.
A series of other objects under these modalities, such as secondary captures, is
never judged and stays in the list.
The server looks through the archive a part at a time, so a large one takes a
while.`,
		Example: `  nopacs catalog series lab1 pat-3f9a/stu-81c2
  nopacs catalog series lab1 pat-3f9a
  nopacs catalog series lab1 --modality CT --json
  nopacs catalog series lab1 --no-defacing-record --all`,
		Args: rangeArgs(1, 3),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			newest, byDescription := v1.CatalogOrder_CATALOG_ORDER_NEWEST, v1.CatalogOrder_CATALOG_ORDER_SERIES_DESCRIPTION
			var needs []catalogNeed
			needs = needIf(needs, description != "", "--description-prefix", byDescription)
			needs = needIf(needs, modality != "", "--modality", newest)
			needs = needIf(needs, receiver != "", "--receiver", newest)
			needs = needIf(needs, unrecorded, "--no-defacing-record", newest)
			order, from, to, err := f.read(a, needs...)
			if err != nil {
				return err
			}
			patient, study := "", ""
			if len(args) > 1 {
				patient = args[1]
				// A study is named as every other command names one, by the
				// path <patient>/<study>; the two separate arguments of
				// earlier versions are still read.
				if p, s, ok := strings.Cut(patient, "/"); ok {
					patient, study = p, s
					if study == "" || patient == "" || strings.Contains(study, "/") || len(args) > 2 {
						return fault.New(fault.Invalid, fmt.Sprintf("%q is not <patient> or <patient>/<study>", output.Clean(args[1])))
					}
				}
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
			if order == 0 {
				orderPatient, orderStudy := patient, study
				if patientID != "" || studyID != "" {
					orderPatient = "id"
				}
				if studyID != "" {
					orderStudy = "id"
				}
				order = seriesOrder(orderPatient, orderStudy, modality, receiver, from != nil || to != nil || unrecorded)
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
						WithoutDefacingRecord: unrecorded,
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
				// The run number a series' label was given ({@run}), shown
				// when one of them has one.
				// Whether each series' face was removed, shown when one of
				// them holds a record of defacing.
				runs, defacing := false, false
				for _, s := range items {
					runs = runs || s.GetRunNumber() > 0
					defacing = defacing || s.GetDefacing() != nil
				}
				rows := make([][]string, 0, len(items))
				for _, s := range items {
					row := []string{s.GetPatientLabel(), s.GetStudyLabel(), s.GetLabel()}
					if runs {
						row = append(row, output.Dash(countIf(s.GetRunNumber())))
					}
					row = append(row, output.Value(s.GetValuesWithheld(), s.GetModality()), seriesNumber(s),
						output.Value(s.GetValuesWithheld(), s.GetSeriesDescription()), output.Count(s.GetInstanceCount(), s.GetCountsWithheld()), sizeOr(s.GetSizeBytes(), s.GetCountsWithheld()),
						a.when(s.GetArchiveTime()))
					if defacing {
						row = append(row, defacedCell(s.GetDefacing()))
					}
					rows = append(rows, row)
				}
				head := []string{"PATIENT", "STUDY", "SERIES"}
				if runs {
					head = append(head, "RUN")
				}
				head = append(head, "MODALITY", "NUMBER", "DESCRIPTION", "INSTANCES", "SIZE", "ARCHIVED")
				if defacing {
					head = append(head, "DEFACED")
				}
				return a.write(func(w io.Writer) error { return output.Table(w, a.style(), head, rows) })
			})
		}),
	}
	f.add(a, cmd, "series", v1.CatalogOrder_CATALOG_ORDER_SERIES_DESCRIPTION)
	cmd.Flags().StringVar(&modality, "modality", "", "only series of this modality, such as MR (order newest)")
	cmd.Flags().StringVar(&description, "description-prefix", "", "only series whose series description starts with this, ignoring case (order series-description)")
	cmd.Flags().StringVar(&receiver, "receiver", "", "only series first archived through the receiver of this name (order newest)")
	cmd.Flags().BoolVar(&unrecorded, "no-defacing-record", false, "only CT and MR series no record says were judged for removing the face (order newest)")
	return cmd
}

// seriesOrder is the order "catalog series" asks for when --order is not
// given. The series of one patient are served by label only (the patient
// keeps no index of its series by time), so a patient named alone, with no
// filter the newest order needs, is listed by label; everything else is
// listed newest first, and a combination no index serves is refused by the
// server with the combinations it serves.
func seriesOrder(patient, study, modality, receiver string, newestOnly bool) v1.CatalogOrder {
	if patient != "" && study == "" && modality == "" && receiver == "" && !newestOnly {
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
