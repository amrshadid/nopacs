// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// maxExpandedRefs bounds how many references a selection with parts left out
// is written as: past it the person marks the parts instead, since a job or a
// hold per reference is more than a screen can show and confirm.
const maxExpandedRefs = 500

// expandSelection writes a selection that leaves parts out as the references
// that remain: an included reference with an exclusion under it is replaced by
// its children (the studies of a patient, the series of a study, the
// instances of a series), each kept whole or expanded again, without the
// excluded ones. A send, a transfer, a hold and a batch delete name their
// targets and have no way to say "except", so what they take is this list.
// The counts of each reference come from the rows read; an included
// reference no exclusion touches is kept as it was.
func expandSelection(ctx context.Context, cl *client.Client, tenant string, entries []selEntry) ([]selEntry, error) {
	var excludes []string
	for _, e := range entries {
		if e.excluded {
			excludes = append(excludes, e.ref)
		}
	}
	out := []selEntry{}
	var walk func(e selEntry) error
	walk = func(e selEntry) error {
		if !slices.ContainsFunc(excludes, func(x string) bool { return x != e.ref && within(x, e.ref) }) {
			out = append(out, e)
			if len(out) > maxExpandedRefs {
				return fault.New(fault.Invalid, "the selection with its parts left out names more than "+itoa(maxExpandedRefs)+" references: mark fewer rows, or leave out a whole branch")
			}
			return nil
		}
		kids, err := childEntries(ctx, cl, tenant, e.ref)
		if err != nil {
			return err
		}
		for _, k := range kids {
			if slices.Contains(excludes, k.ref) {
				continue
			}
			if err := walk(k); err != nil {
				return err
			}
		}
		return nil
	}
	for _, e := range entries {
		if e.excluded {
			continue
		}
		if err := walk(e); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// childEntries reads the rows one level under a reference as selection
// entries: the studies of a patient, the series of a study, the instances of a
// series. An instance has none.
func childEntries(ctx context.Context, cl *client.Client, tenant, ref string) ([]selEntry, error) {
	parts := strings.Split(ref, "/")
	var out []selEntry
	token := ""
	for {
		var next string
		switch len(parts) {
		case 1:
			res, err := client.Call(ctx, cl, "catalog studies", func(ctx context.Context) (*v1.ListStudiesResponse, error) {
				return cl.Catalog.ListStudies(ctx, &v1.ListStudiesRequest{Tenant: tenant, PatientLabel: parts[0], PageSize: pageSize, PageToken: token})
			})
			if err != nil {
				return nil, err
			}
			for _, s := range res.GetStudies() {
				info := infoOf(s)
				out = append(out, selEntry{ref: ref + "/" + s.GetLabel(), instances: info.instances, bytes: info.bytes, known: info.known})
			}
			next = res.GetNextPageToken()
		case 2:
			res, err := client.Call(ctx, cl, "catalog series", func(ctx context.Context) (*v1.ListSeriesResponse, error) {
				return cl.Catalog.ListSeries(ctx, &v1.ListSeriesRequest{Tenant: tenant, PatientLabel: parts[0], StudyLabel: parts[1], PageSize: pageSize, PageToken: token})
			})
			if err != nil {
				return nil, err
			}
			for _, s := range res.GetSeries() {
				info := infoOf(s)
				out = append(out, selEntry{ref: ref + "/" + s.GetLabel(), instances: info.instances, bytes: info.bytes, known: info.known})
			}
			next = res.GetNextPageToken()
		case 3:
			res, err := client.Call(ctx, cl, "series show", func(ctx context.Context) (*v1.GetSeriesMetadataResponse, error) {
				return cl.Metadata.GetSeriesMetadata(ctx, &v1.GetSeriesMetadataRequest{Tenant: tenant, PatientLabel: parts[0], StudyLabel: parts[1], SeriesLabel: parts[2], PageSize: pageSize, PageToken: token})
			})
			if err != nil {
				return nil, err
			}
			for _, in := range res.GetInstances() {
				info := infoOf(in)
				out = append(out, selEntry{ref: ref + "/" + in.GetInstanceId(), instances: info.instances, bytes: info.bytes, known: info.known})
			}
			next = res.GetNextPageToken()
		default:
			return nil, nil
		}
		if len(out) > maxExpandedRefs {
			return nil, fault.New(fault.Invalid, clean(ref)+" has more than "+itoa(maxExpandedRefs)+" parts: leave out a whole branch, or mark the parts to take")
		}
		if token = next; token == "" {
			return out, nil
		}
	}
}

// settleMarks makes the selection the references an expansion read, when the
// flow asked for one: a flow that cannot say "except" takes explicit
// references, and the selection screen then shows exactly those.
func settleMarks(c *ctx, tenant string, set choiceSet) {
	if set.expanded != nil && c.marked.tenant == tenant {
		c.marked.entries = set.expanded
	}
}

// settledFlow opens the screen build makes. When the selection leaves parts
// out it first writes it as the references that remain (expandSelection), with
// a loading screen while the catalog is read, so a form that takes the marked
// rows takes exactly those, never the whole of a branch a part was left out of.
func settledFlow(c *ctx, tenant, heading, command string, build func(c *ctx) screen) tea.Cmd {
	if c.marked.tenant != tenant || len(c.marked.excludedRefs(tenant)) == 0 {
		return push(build(c), nil)
	}
	return withChoices(c, tenant, heading, command, choiceWant{resolveMarks: true}, func(c *ctx, _ choiceSet) screen { return build(c) })
}
