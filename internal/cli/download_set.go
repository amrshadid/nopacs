// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/download"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// downloadSet is the flags that choose what "dataset download" fetches besides the
// references named after the tenant: a file of references, the filters of
// "catalog series", and a search. The first two end as a list of references
// (download.ReadRefs's form); a search ends as a frozen set of files, recorded
// in the selection file.
type downloadSet struct {
	refsFile                     string
	exclude                      []string
	modality, description        string
	receiver                     string
	archivedSince, archivedUntil string
	selection                    string
	search, level                string
	refresh                      bool
}

// downloadChoice is what the flags and the selection file chose: the
// references and the exclusions, and, for a search, its record and the frozen
// files to resume (nil when this run freezes the set).
type downloadChoice struct {
	refs, excludes [][]string
	search         *download.SearchRecord
	frozen         []download.FrozenFile
}

// add registers the flags.
func (s *downloadSet) add(cmd *cobra.Command) {
	f := cmd.Flags()
	f.StringVar(&s.refsFile, "refs-file", "", "a file of references to download, one <patient>[/<study>[/<series>[/<instance>]]] per line, a line !REF taking that part out, blank lines and lines starting with # ignored; - reads standard input")
	f.StringArrayVar(&s.exclude, "exclude", nil, "take this <patient>[/<study>[/<series>[/<instance>]]] out of the set the references make (repeat for more)")
	f.StringVar(&s.modality, "modality", "", "download every series of this modality in the tenant, such as MR (the filter of catalog series; names no reference)")
	f.StringVar(&s.description, "description-prefix", "", "download every series whose series description starts with this, ignoring case (the filter of catalog series; names no reference)")
	f.StringVar(&s.receiver, "receiver", "", "download every series first archived through the receiver of this name (the filter of catalog series; names no reference)")
	f.StringVar(&s.archivedSince, "since", "", "download only series first archived at or after this time: a date such as 2026-12-01, a time with its offset, or an age (a number and s, m, h, d or w) such as 7d (with a series filter; the same as catalog series)")
	f.StringVar(&s.archivedUntil, "until", "", "download only series first archived before this time, written like --since (with a series filter)")
	f.StringVar(&s.selection, "selection", "", "the file that records which files are whole and checked, written as the download goes; the same command with the same file skips them without reading them again; with --search it also holds the frozen set, and defaults to <out>.selection.json")
	f.StringVar(&s.search, "search", "", "download every series (or instance, study or patient, see --level) a search condition finds, written as in the search command; the set is frozen in the selection file before the first byte, so a rerun with --selection alone fetches that set and no other")
	f.StringVar(&s.level, "level", "", "the level --search lists: series (the default), study, patient or instance; each row is downloaded whole, an instance row being one file")
	f.BoolVar(&s.refresh, "refresh", false, "with --search, search again and freeze a new set into the same directory: files still in it stay, new ones are fetched, and files no longer in it are named and kept on disk")
}

// filtered says whether a series filter was given.
func (s *downloadSet) filtered() bool {
	return s.modality != "" || s.description != "" || s.receiver != "" || s.archivedSince != "" || s.archivedUntil != ""
}

// downloadRefs resolves what a download fetches: the references named after
// the tenant, those in the file, the series a filter selects, a search's frozen
// set, or, when none of these is given, the set a selection file already
// holds; the exclusions of --exclude and of the file's !REF lines, or the
// selection file's when the set is resumed from it.
func (a *app) downloadRefs(ctx context.Context, cmd *cobra.Command, c *client.Client, tenant string, named []string, s *downloadSet) (downloadChoice, error) {
	var refs, excludes [][]string
	for _, arg := range named {
		ref, err := download.ParseRef(arg)
		if err != nil {
			return downloadChoice{}, err
		}
		refs = append(refs, ref)
	}
	for _, arg := range s.exclude {
		ref, err := download.ParseRef(arg)
		if err != nil {
			return downloadChoice{}, fault.Wrap(fault.Invalid, err, "--exclude: "+fault.Message(err))
		}
		excludes = append(excludes, ref)
	}
	if s.refsFile != "" {
		r, ex, err := a.readRefsFile(s.refsFile)
		if err != nil {
			return downloadChoice{}, err
		}
		refs, excludes = append(refs, r...), append(excludes, ex...)
	}
	switch {
	case s.search != "" || s.refresh || s.level != "":
		return a.downloadSearch(ctx, cmd, c, tenant, refs, excludes, s)
	case s.filtered():
		if len(refs) > 0 {
			return downloadChoice{}, fault.New(fault.Invalid, "a series filter selects series of the whole tenant: name no references with it (exclusions are taken)")
		}
		refs, err := a.filteredSeries(ctx, cmd, c, tenant, s)
		return downloadChoice{refs: refs, excludes: excludes}, err
	case len(refs) > 0:
		return downloadChoice{refs: refs, excludes: excludes}, nil
	case s.selection != "" && len(excludes) == 0:
		saved, found, err := download.SelectionRefs(s.selection)
		if err != nil {
			return downloadChoice{}, fault.Wrap(fault.Invalid, err, err.Error())
		}
		if found {
			if saved.Tenant != tenant {
				return downloadChoice{}, selectionTenant(s.selection, saved.Tenant, tenant)
			}
			if saved.Search != nil {
				a.resumingLine(saved.Search)
			}
			return downloadChoice{refs: saved.Refs, excludes: saved.Excludes, search: saved.Search, frozen: saved.Frozen}, nil
		}
	}
	return downloadChoice{}, fault.New(fault.Invalid, "name what to download: a <patient>[/<study>[/<series>[/<instance>]]], --refs-file, a series filter such as --modality, --search, or a --selection file from an earlier run; an exclusion alone names nothing")
}

// selectionTenant is the refusal of a selection file made for another tenant.
func selectionTenant(path, made, tenant string) error {
	return fault.New(fault.Invalid, fmt.Sprintf("the selection file %s was made for tenant %q, not %q", output.Clean(path), output.Clean(made), output.Clean(tenant)))
}

// downloadSearch resolves a download chosen by --search: a rerun of the same
// search on its selection file resumes the set frozen in it, another search is
// refused, and otherwise the search runs (--refresh runs it again whatever the
// file holds) and the rows it finds are what this run freezes.
func (a *app) downloadSearch(ctx context.Context, cmd *cobra.Command, c *client.Client, tenant string, refs, excludes [][]string, s *downloadSet) (downloadChoice, error) {
	switch {
	case s.search == "" && s.refresh:
		return downloadChoice{}, fault.New(fault.Invalid, "--refresh searches again: it needs --search")
	case s.search == "":
		return downloadChoice{}, fault.New(fault.Invalid, "--level chooses what --search lists: give --search too")
	case len(refs) > 0:
		return downloadChoice{}, fault.New(fault.Invalid, "--search chooses the whole set: name no references or --refs-file with it (exclusions are taken)")
	case s.filtered():
		return downloadChoice{}, fault.New(fault.Invalid, "--search and the series filters are two ways of choosing the set: give one")
	}
	level := renamedLevel(s.level)
	if level == "" {
		level = "series"
	}
	lv, ok := searchLevels[level]
	if !ok {
		return downloadChoice{}, fault.New(fault.Invalid, fmt.Sprintf("--level is instance, series, study or patient, not %q", output.Clean(s.level)))
	}
	cond := strings.TrimSpace(s.search)
	if s.selection != "" {
		saved, found, err := download.SelectionRefs(s.selection)
		if err != nil {
			return downloadChoice{}, fault.Wrap(fault.Invalid, err, err.Error())
		}
		if found && saved.Tenant != tenant {
			return downloadChoice{}, selectionTenant(s.selection, saved.Tenant, tenant)
		}
		if found && saved.Search != nil && !s.refresh {
			if saved.Search.Level != level || saved.Search.Condition != cond {
				return downloadChoice{}, fault.New(fault.Invalid, fmt.Sprintf("the selection file %s holds another search (%s: %s); give another --out or --selection, or --refresh to search again into this directory", output.Clean(s.selection), output.Clean(saved.Search.Level), output.Clean(saved.Search.Condition)))
			}
			if len(excludes) == 0 {
				excludes = saved.Excludes
			}
			a.resumingLine(saved.Search)
			return downloadChoice{excludes: excludes, search: saved.Search, frozen: saved.Frozen}, nil
		}
	}
	rows, err := a.searchRows(ctx, cmd, c, tenant, lv, cond, 0)
	if err != nil {
		return downloadChoice{}, err
	}
	if len(rows) == 0 {
		return downloadChoice{}, fault.New(fault.NotFound, fmt.Sprintf("the search finds no %s", level))
	}
	return downloadChoice{refs: rows, excludes: excludes, search: &download.SearchRecord{Level: level, Condition: cond, At: a.env.Now()}}, nil
}

// resumingLine says, on standard error, that a frozen set is resumed.
func (a *app) resumingLine(r *download.SearchRecord) {
	_, _ = fmt.Fprintf(a.env.Stderr, "nopacs: resuming the set frozen at %s by the search %s\n", r.At.UTC().Format(time.RFC3339), output.Clean(r.Condition))
}

// searchRows lists every row a search finds at a level, a thousand a page, as
// references, or, when most is above zero, no more than most rows, so a
// caller with a bound of its own stops paging once the bound is passed.
// Ordering does not matter: files go in the stream's order.
func (a *app) searchRows(ctx context.Context, cmd *cobra.Command, c *client.Client, tenant string, lv v1.SearchLevel, cond string, most int) ([][]string, error) {
	pages := listFlags{all: true}
	if most > 0 {
		pages = listFlags{limit: most}
	}
	items, _, err := fetchPages(ctx, pages, func(ctx context.Context, size int32, token string) ([]proto.Message, string, error) {
		res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.SearchResponse, error) {
			return c.Search.Search(ctx, &v1.SearchRequest{Tenant: tenant, Level: lv, Query: cond, PageSize: size, PageToken: token})
		})
		if err != nil {
			return nil, "", err
		}
		var rows []proto.Message
		for _, p := range res.GetPatients() {
			rows = append(rows, p)
		}
		for _, st := range res.GetStudies() {
			rows = append(rows, st)
		}
		for _, se := range res.GetSeries() {
			rows = append(rows, se)
		}
		for _, in := range res.GetInstances() {
			rows = append(rows, in)
		}
		return rows, res.GetNextPageToken(), nil
	})
	if err != nil {
		return nil, err
	}
	refs := make([][]string, 0, len(items))
	for _, it := range items {
		var ref []string
		switch r := it.(type) {
		case *v1.Series:
			ref = []string{r.GetPatientLabel(), r.GetStudyLabel(), r.GetLabel()}
		case *v1.Study:
			ref = []string{r.GetPatientLabel(), r.GetLabel()}
		case *v1.Patient:
			ref = []string{r.GetLabel()}
		case *v1.SearchInstance:
			ref = []string{r.GetPatientLabel(), r.GetStudyLabel(), r.GetSeriesLabel(), r.GetSopInstanceUid()}
		}
		if _, err := download.ParseRef(strings.Join(ref, "/")); err != nil {
			return nil, fault.New(fault.Internal, "the server listed a row under a name that is not a label: "+output.Clean(strings.Join(ref, "/")))
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// readRefsFile reads a list of references and exclusions from a file, or
// from standard input for "-".
func (a *app) readRefsFile(path string) (refs, excludes [][]string, err error) {
	r := a.env.Stdin
	if path == "-" && r == nil {
		return nil, nil, fault.New(fault.Invalid, "--refs-file - reads standard input, and there is none")
	}
	if path != "-" {
		f, err := os.Open(path) // #nosec G304 -- the file the person named with --refs-file
		if err != nil {
			return nil, nil, fault.Wrap(fault.Invalid, err, "cannot read "+output.Clean(path)+": "+err.Error())
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	refs, excludes, err = download.ReadRefs(r)
	if err != nil {
		return nil, nil, err
	}
	if len(refs)+len(excludes) == 0 {
		return nil, nil, fault.New(fault.Invalid, output.Clean(path)+" names no reference")
	}
	return refs, excludes, nil
}

// filteredSeries lists every series the filters of "catalog series" select, page
// after page, as references of three labels.
func (a *app) filteredSeries(ctx context.Context, cmd *cobra.Command, c *client.Client, tenant string, s *downloadSet) ([][]string, error) {
	var from, to *timestamppb.Timestamp
	now := a.env.Now()
	if s.archivedSince != "" {
		t, err := parseTime("since", s.archivedSince, now, a.env.Location)
		if err != nil {
			return nil, err
		}
		from = timestamppb.New(t)
	}
	if s.archivedUntil != "" {
		t, err := parseTime("until", s.archivedUntil, now, a.env.Location)
		if err != nil {
			return nil, err
		}
		to = timestamppb.New(t)
	}
	if from != nil && to != nil && !to.AsTime().After(from.AsTime()) {
		return nil, fault.New(fault.Invalid, "--until must be after --since")
	}
	order := seriesOrder("", "", s.modality, s.receiver, from != nil || to != nil)
	if s.description != "" {
		order = v1.CatalogOrder_CATALOG_ORDER_SERIES_DESCRIPTION
	}
	seriesList, _, err := fetchPages(ctx, listFlags{all: true}, func(ctx context.Context, size int32, token string) ([]*v1.Series, string, error) {
		res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListSeriesResponse, error) {
			return c.Catalog.ListSeries(ctx, &v1.ListSeriesRequest{
				Tenant: tenant, Modality: s.modality, SeriesDescriptionPrefix: s.description, Receiver: s.receiver,
				StartTime: from, EndTime: to, Order: order, PageSize: size, PageToken: token,
			})
		})
		if err != nil {
			return nil, "", err
		}
		return res.GetSeries(), res.GetNextPageToken(), nil
	})
	if err != nil {
		return nil, err
	}
	if len(seriesList) == 0 {
		return nil, fault.New(fault.NotFound, "no series of the tenant matches the filters")
	}
	refs := make([][]string, 0, len(seriesList))
	for _, sc := range seriesList {
		ref := []string{sc.GetPatientLabel(), sc.GetStudyLabel(), sc.GetLabel()}
		if _, err := download.ParseRef(strings.Join(ref, "/")); err != nil {
			return nil, fault.New(fault.Internal, "the server listed a series under a name that is not a label: "+output.Clean(strings.Join(ref, "/")))
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// readTargetsFile reads the list of a batch, in the form of --refs-file, for
// a command whose targets are whole patients, studies or series: an instance
// or an exclusion would be dropped silently by it, so either is refused.
func (a *app) readTargetsFile(path string) ([][]string, error) {
	refs, excludes, err := a.readRefsFile(path)
	if err != nil {
		return nil, err
	}
	if len(excludes) > 0 {
		return nil, fault.New(fault.Invalid, output.Clean(path)+" takes a part out (!"+output.Clean(strings.Join(excludes[0], "/"))+"); a batch names only what it acts on")
	}
	for _, r := range refs {
		if len(r) > 3 {
			return nil, fault.New(fault.Invalid, output.Clean(path)+" names an instance ("+output.Clean(strings.Join(r, "/"))+"); a batch names patients, studies or series")
		}
	}
	return refs, nil
}
