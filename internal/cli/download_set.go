// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/download"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// downloadSet is the flags that choose what "dataset download" fetches besides the
// references named after the tenant: a file of references, and the filters of
// "catalog series". Every way of choosing ends as the same list of references
// (download.ReadRefs's form), so a search that comes later adds a way of
// making that list and changes nothing downstream.
type downloadSet struct {
	refsFile                     string
	exclude                      []string
	modality, description        string
	receiver                     string
	archivedSince, archivedUntil string
	selection                    string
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
	f.StringVar(&s.selection, "selection", "", "the file that records which files are whole and checked, written as the download goes; the same command with the same file skips them without reading them again")
}

// filtered says whether a series filter was given.
func (s *downloadSet) filtered() bool {
	return s.modality != "" || s.description != "" || s.receiver != "" || s.archivedSince != "" || s.archivedUntil != ""
}

// downloadRefs resolves the references and the exclusions of a download:
// the references named after the tenant, those in the file, or the series a
// filter selects, or, when none of these is given, those a selection file
// already holds; the exclusions of --exclude and of the file's !REF lines,
// or the selection file's when the set is resumed from it.
func (a *app) downloadRefs(ctx context.Context, cmd *cobra.Command, c *client.Client, tenant string, named []string, s *downloadSet) (refs, excludes [][]string, err error) {
	for _, arg := range named {
		ref, err := download.ParseRef(arg)
		if err != nil {
			return nil, nil, err
		}
		refs = append(refs, ref)
	}
	for _, arg := range s.exclude {
		ref, err := download.ParseRef(arg)
		if err != nil {
			return nil, nil, fault.Wrap(fault.Invalid, err, "--exclude: "+fault.Message(err))
		}
		excludes = append(excludes, ref)
	}
	if s.refsFile != "" {
		r, ex, err := a.readRefsFile(s.refsFile)
		if err != nil {
			return nil, nil, err
		}
		refs, excludes = append(refs, r...), append(excludes, ex...)
	}
	if s.filtered() {
		if len(refs) > 0 {
			return nil, nil, fault.New(fault.Invalid, "a series filter selects series of the whole tenant: name no references with it (exclusions are taken)")
		}
		refs, err := a.filteredSeries(ctx, cmd, c, tenant, s)
		return refs, excludes, err
	}
	if len(refs) > 0 {
		return refs, excludes, nil
	}
	if s.selection != "" && len(excludes) == 0 {
		saved, found, err := download.SelectionRefs(s.selection)
		if err != nil {
			return nil, nil, fault.Wrap(fault.Invalid, err, err.Error())
		}
		if found {
			if saved.Tenant != tenant {
				return nil, nil, fault.New(fault.Invalid, fmt.Sprintf("the selection file %s was made for tenant %q, not %q", output.Clean(s.selection), output.Clean(saved.Tenant), output.Clean(tenant)))
			}
			return saved.Refs, saved.Excludes, nil
		}
	}
	return nil, nil, fault.New(fault.Invalid, "name what to download: a <patient>[/<study>[/<series>[/<instance>]]], --refs-file, a series filter such as --modality, or a --selection file from an earlier run; an exclusion alone names nothing")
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
