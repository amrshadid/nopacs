// SPDX-License-Identifier: Apache-2.0

package packaging

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/amrshadid/go-dicom/fileset"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/exportrows"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/mediaset"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/receive/storedheader"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// MaxComputedMembers is the most instances a package may hold when it carries
// a DICOMDIR or a table of instances: both are made whole in memory, about
// 300 bytes an instance, and kept in the tenant's database.
const MaxComputedMembers = 100_000

// metadataFields are the search fields a package's table of instances
// carries after the columns of the instance level of an export: the technical
// attributes a path template may name and nothing that identifies a person.
var metadataFields = []exportrows.Column{
	{Name: "Modality"},
	{Name: "SeriesNumber", Number: true},
	{Name: "SeriesDescription"},
}

// metadataPathColumn names the last column of the table: the member's path in
// the archive, so a row finds its file.
const metadataPathColumn = "path"

// CatalogReads is what the files an archive writes itself are made from in
// the catalog: where each instance is, its series' row, and the rows of the
// instance level of the search.
type CatalogReads interface {
	InstanceSeriesPaths(ctx context.Context, uids []string) (map[string]label.Path, error)
	CatalogSeries(ctx context.Context, path label.Path) (tenant.CatalogSeries, error)
	Search(ctx context.Context, q tenant.SearchQuery) (tenant.SearchResult, error)
	HeldInstance(ctx context.Context, path label.Path, sopInstanceUID string) (tenant.SeriesInstance, error)
}

// HeaderSource reads the data set of an instance from its own file, as its
// series' metadata line would keep it, for an instance whose line omitted it
// for its length (sidecar.MaxDataset): an enhanced multi-frame image's or a
// key object's. A header past bound is a *header.TooLargeError, never a data
// set cut.
type HeaderSource interface {
	Header(ctx context.Context, obj checkedread.Object, size, bound int64) ([]byte, error)
}

// storesHeaders is HeaderSource over the checked, failing-over reads of
// checkedread.Stores.
type storesHeaders struct{ s *checkedread.Stores }

// StoresHeaders returns the HeaderSource that reads an instance's file
// through s, checked and failing over to a replica as every other read does.
func StoresHeaders(s *checkedread.Stores) HeaderSource { return storesHeaders{s} }

// Header reads the header of the instance's file within bound.
func (h storesHeaders) Header(ctx context.Context, obj checkedread.Object, size, bound int64) ([]byte, error) {
	return storedheader.Dataset(ctx, h.s.Source(obj).Store(), obj.Key, size, bound)
}

// Computed makes the files an archive writes itself: the file-set's DICOMDIR,
// the table of instances and the list of what was left out. They are made
// once, when the package's bytes are fixed, and kept, so a resumed download
// reads the bytes the first request did.
type Computed struct {
	// DB is the tenant's catalog.
	DB CatalogReads
	// Source reads the series' metadata files, checked and failing over to a
	// replica as every other read does.
	Source Source
	// Headers reads the header of an instance whose metadata line omitted its
	// data set; nil leaves such an instance unindexed, and the package is
	// refused with the reason.
	Headers HeaderSource
	// HeaderLimit returns receiver.header-limit, the most bytes one file's
	// header is read as; nil is header.MaxHeader.
	HeaderLimit func(ctx context.Context) (int64, error)
}

// Files returns the files of every part of the package made of members,
// which are as they will be served: the paths, sizes and checksums of the
// archive. A DICOMDIR is made for the media layout from the headers the
// series' metadata files hold; a table for a package that asks for one; the
// list of what was left out when there is any. A package whose DICOMDIR
// cannot be made, because an instance's header cannot be indexed, is refused
// with the reason, never given a DICOMDIR that leaves an instance out.
func (c Computed) Files(ctx context.Context, p tenant.Package, members []tenant.PackageMember, left []tenant.PackageLeftOut) ([]tenant.PackageFile, error) {
	wantsIndex, wantsTable := p.Layout == tenant.PackageMedia, p.Metadata != tenant.PackageMetaNone
	if (wantsIndex || wantsTable) && len(members) > MaxComputedMembers {
		return nil, fault.New(fault.Invalid, "a package with a DICOMDIR or a table of instances holds at most "+strconv.Itoa(MaxComputedMembers)+" instances: narrow the set or make several packages")
	}
	byPart := map[int][]tenant.PackageMember{}
	var parts []int
	for _, m := range members {
		if _, ok := byPart[m.Part]; !ok {
			parts = append(parts, m.Part)
		}
		byPart[m.Part] = append(byPart[m.Part], m)
	}
	var out []tenant.PackageFile
	for _, part := range parts {
		ms := byPart[part]
		if wantsIndex {
			b, err := c.dicomdir(ctx, p, ms)
			if err != nil {
				return nil, err
			}
			out = append(out, tenant.PackageFile{Part: part, Name: tenant.PackageFileDICOMDIR, Content: b})
		}
		if wantsTable {
			b, err := c.table(ctx, p, ms)
			if err != nil {
				return nil, err
			}
			name := tenant.PackageFileMetadataCSV
			if p.Metadata == tenant.PackageMetaJSONL {
				name = tenant.PackageFileMetadataJSONL
			}
			out = append(out, tenant.PackageFile{Part: part, Name: name, Content: b})
		}
		if len(left) > 0 {
			out = append(out, tenant.PackageFile{Part: part, Name: tenant.PackageFileLeftOut, Content: LeftOutText(left)})
		}
	}
	return out, nil
}

// LeftOutText writes the list of what a package left out: a heading and a
// line of the reference and the reason, tab between, for each. References and
// reasons hold no control character (tenant.ValidatePackageLeftOut).
func LeftOutText(left []tenant.PackageLeftOut) []byte {
	var b bytes.Buffer
	b.WriteString("# Asked for when this package was made, and not in it.\n# reference\treason\n")
	for _, l := range left {
		b.WriteString(l.Ref + "\t" + l.Reason + "\n")
	}
	return b.Bytes()
}

// bySeries groups the members of a part by the series that holds them, in the
// order the series first appear, and returns each member's series.
func (c Computed) bySeries(ctx context.Context, members []tenant.PackageMember) ([]label.Path, map[string][]tenant.PackageMember, error) {
	var order []label.Path
	groups := map[string][]tenant.PackageMember{}
	for start := 0; start < len(members); start += tenant.MaxCRCLookup {
		chunk := members[start:min(start+tenant.MaxCRCLookup, len(members))]
		uids := make([]string, len(chunk))
		for i, m := range chunk {
			uids[i] = m.SOPInstanceUID
		}
		paths, err := c.DB.InstanceSeriesPaths(ctx, uids)
		if err != nil {
			return nil, nil, err
		}
		for _, m := range chunk {
			path, ok := paths[m.SOPInstanceUID]
			if !ok {
				return nil, nil, fault.New(fault.DataLoss, "an instance of the package is no longer in the catalog")
			}
			k := path.Patient + "/" + path.Study + "/" + path.Series
			if _, seen := groups[k]; !seen {
				order = append(order, path)
			}
			groups[k] = append(groups[k], m)
		}
	}
	return order, groups, nil
}

// seriesKey is the key of a series in the groups bySeries makes.
func seriesKey(p label.Path) string { return p.Patient + "/" + p.Study + "/" + p.Series }

// dicomdir makes the DICOMDIR of one part's members (PS3.10 8.1; records PS3.3
// F.5). Each instance's header is read from its series' metadata file, one
// pass over the file for each series, never from the instances' files.
func (c Computed) dicomdir(ctx context.Context, p tenant.Package, members []tenant.PackageMember) ([]byte, error) {
	order, groups, err := c.bySeries(ctx, members)
	if err != nil {
		return nil, err
	}
	idx := mediaset.NewIndex(mediaset.FileSetID(p.ID), mediaset.UIDOf(p.ID+"/"+strconv.Itoa(members[0].Part)))
	for _, path := range order {
		cs, err := c.DB.CatalogSeries(ctx, path)
		if err != nil {
			return nil, err
		}
		if p.Masked && cs.AsReceived {
			// The set left such a series out when it was resolved; one that
			// took an instance archived as received since is refused here.
			return nil, fault.New(fault.Precondition, MaskedMediaReason)
		}
		if err := c.addSeries(ctx, idx, p, cs, path, groups[seriesKey(path)]); err != nil {
			return nil, err
		}
	}
	b, err := idx.Bytes()
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "the DICOMDIR cannot be made: "+err.Error())
	}
	return b, nil
}

// addSeries reads the series' metadata file once and adds the members' records
// to the index. The file lists the series' instances in order of SOP Instance
// UID, so the members are taken in that order and the pass runs forward.
func (c Computed) addSeries(ctx context.Context, idx *mediaset.Index, p tenant.Package, cs tenant.CatalogSeries, path label.Path, members []tenant.PackageMember) error {
	key, err := layout.MetadataKey(path)
	if err != nil {
		return fault.Wrap(fault.Internal, err, "the series' metadata key cannot be made")
	}
	want := make(map[string]tenant.PackageMember, len(members))
	for _, m := range members {
		want[m.SOPInstanceUID] = m
	}
	opened, err := c.Source.Open(ctx, checkedread.Object{Storage: cs.Storage, Key: key, SeriesUID: cs.SeriesUID, Path: path}, 0, -1)
	if err != nil {
		return metadataFailure(err)
	}
	defer func() { _ = opened.Body.Close() }()
	rd := sidecar.NewReader(opened.Body)
	budget := int64(0)
	if c.Headers != nil {
		limit, err := c.headerLimit(ctx)
		if err != nil {
			return err
		}
		budget = max(limit, int64(header.MaxHeader))
	}
	for len(want) > 0 {
		in, _, err := rd.Next()
		switch {
		case errors.Is(err, io.EOF):
			return fault.New(fault.DataLoss, "the series' metadata file does not hold an instance of the package")
		case errors.Is(err, sidecar.ErrFormat), errors.Is(err, sidecar.ErrOrder):
			return fault.Wrap(fault.DataLoss, err, "the series' metadata file is not what was archived")
		case err != nil:
			return metadataFailure(err)
		}
		m, ok := want[in.SOPInstanceUID]
		if !ok {
			continue
		}
		delete(want, in.SOPInstanceUID)
		if p.TransferSyntax == "" && in.SHA256 != m.SHA256.String() {
			return fault.New(fault.DataLoss, "the series' metadata file is not what was archived")
		}
		js := in.KeptDataset()
		if len(js) == 0 && in.DatasetOmitted {
			if js, err = c.fileHeader(ctx, cs, path, m, &budget); err != nil {
				return err
			}
		}
		if err := c.addRecord(idx, p, in, m, js); err != nil {
			return err
		}
	}
	return nil
}

// headerLimit is receiver.header-limit, the most one file's header is read as.
func (c Computed) headerLimit(ctx context.Context) (int64, error) {
	if c.HeaderLimit == nil {
		return header.MaxHeader, nil
	}
	return c.HeaderLimit(ctx)
}

// fileHeader reads the data set of a member whose metadata line omitted it
// for its length (sidecar.MaxDataset) from the instance's file, within
// receiver.header-limit and what is left of *budget, the most the headers of
// one series are read as in all. The record's keys are all the DICOMDIR takes
// of it (PS3.3 F.5), but they stand anywhere in the header, so it is read
// whole. A header past the bound, a file that cannot answer, or no reader of
// files is the refusal a header that cannot be indexed has always been; a
// storage that does not answer is unavailable.
func (c Computed) fileHeader(ctx context.Context, cs tenant.CatalogSeries, path label.Path, m tenant.PackageMember, budget *int64) ([]byte, error) {
	tooLong := fault.New(fault.Precondition, "the header of an instance is too long to be kept in its series' metadata file, so the DICOMDIR cannot index it: ask for another layout")
	if c.Headers == nil {
		return nil, tooLong
	}
	if *budget <= 0 {
		return nil, fault.New(fault.Precondition, "the headers of this series' instances that its metadata file leaves out together pass what a DICOMDIR is built from (the larger of receiver.header-limit and the reader's bound), so it cannot index them all: ask for another layout")
	}
	held, err := c.DB.HeldInstance(ctx, path, m.SOPInstanceUID)
	if err != nil {
		if fault.KindOf(err) == fault.NotFound {
			return nil, fault.New(fault.DataLoss, "an instance of the package is no longer in the catalog")
		}
		return nil, err
	}
	limit, err := c.headerLimit(ctx)
	if err != nil {
		return nil, err
	}
	bound := min(limit, *budget)
	js, err := c.Headers.Header(ctx, checkedread.InstanceObject(held, cs.SeriesUID, path), held.Size, bound)
	var tooLarge *header.TooLargeError
	switch {
	case err == nil:
		*budget -= int64(len(js))
		return js, nil
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.As(err, &tooLarge):
		*budget -= bound
		return nil, tooLong
	case storedheader.Unreadable(err):
		return nil, fault.New(fault.Precondition, "the header of an instance is too long to be kept in its series' metadata file and its file gives no header, so the DICOMDIR cannot index it: ask for another layout")
	}
	return nil, metadataFailure(err)
}

// addRecord adds one instance's record from js, its data set.
func (c Computed) addRecord(idx *mediaset.Index, p tenant.Package, in sidecar.Instance, m tenant.PackageMember, js []byte) error {
	if len(js) == 0 {
		return fault.New(fault.Precondition, "the header of an instance is too long to be kept in its series' metadata file, so the DICOMDIR cannot index it: ask for another layout")
	}
	ts := p.TransferSyntax
	if ts == "" {
		ts = in.TransferSyntax
	}
	if ts == "" {
		return fault.New(fault.Precondition, "an instance's line in its series' metadata file names no transfer syntax, so the DICOMDIR cannot index it: ask for another layout")
	}
	ds, err := mediaset.HeaderFromJSON(js, ts)
	if err != nil {
		return fault.Wrap(fault.Precondition, err, "the header of an instance cannot be read from its series' metadata file, so the DICOMDIR cannot index it: ask for another layout")
	}
	if err := idx.Add(strings.Split(m.Path, "/"), ds); err != nil {
		var missing *fileset.MissingUIDError
		if errors.As(err, &missing) {
			return fault.New(fault.Precondition, "an instance's header holds no "+missing.Name+", which its DICOMDIR record needs: ask for another layout")
		}
		return fault.Wrap(fault.Internal, err, "an instance cannot be indexed: "+err.Error())
	}
	return nil
}

// metadataFailure is a failed read of a series' metadata file: one the
// storage did not answer is unavailable, never an internal fault.
func metadataFailure(err error) error {
	if fault.KindOf(err) == fault.Internal {
		return fault.Wrap(fault.Unavailable, err, "the series' metadata file cannot be read")
	}
	return err
}

// table makes the table of one part's instances, as the instance level of an
// export writes its rows (package exportrows) with the technical fields of a
// path template and the member's path last. A CSV cell that starts like a
// formula is written with a leading apostrophe.
func (c Computed) table(ctx context.Context, p tenant.Package, members []tenant.PackageMember) ([]byte, error) {
	order, groups, err := c.bySeries(ctx, members)
	if err != nil {
		return nil, err
	}
	rows := map[string]tenantRow{}
	for _, path := range order {
		cs, err := c.DB.CatalogSeries(ctx, path)
		if err != nil {
			return nil, err
		}
		got, err := c.seriesRows(ctx, path, p.Masked)
		if err != nil {
			return nil, err
		}
		// The catalog withholds from a masked key the values read from the
		// files of a series with an instance archived as received (a mixed
		// one too): its rows carry neither its Series Instance UID nor its
		// values, as the catalog's own answer to that key does not.
		withheld := p.Masked && cs.AsReceived
		for _, m := range groups[seriesKey(path)] {
			r, ok := got[m.SOPInstanceUID]
			if !ok || withheld {
				// The search tables hold no row yet, or none the key may read:
				// the archive's own values are written and the rest left empty.
				r = tenantRow{in: tenant.SearchInstance{SeriesID: cs.ID, StudyID: cs.StudyID, PatientID: cs.PatientID, PatientLabel: path.Patient,
					StudyLabel: path.Study, SeriesLabel: path.Series, SeriesUID: cs.SeriesUID, SOPInstanceUID: m.SOPInstanceUID}}
			}
			if withheld {
				r.in.SeriesUID = ""
			}
			rows[m.SOPInstanceUID] = r
		}
	}
	var buf bytes.Buffer
	bw := bufio.NewWriter(&buf)
	cols := append(append([]exportrows.Column(nil), metadataFields...), exportrows.Column{Name: metadataPathColumn})
	w := exportrows.NewWriter(bw, p.Metadata == tenant.PackageMetaJSONL, true, query.LevelInstance, cols)
	if err := w.Begin(); err != nil {
		return nil, err
	}
	for _, m := range members {
		r := rows[m.SOPInstanceUID]
		// The row's size is the member's, which a package served in another
		// transfer syntax holds as converted.
		r.in.Size = m.Size
		res := tenant.SearchResult{Instances: []tenant.SearchInstance{r.in}}
		cells := exportrows.Cells(query.LevelInstance, res, 0)
		for _, f := range metadataFields {
			cells = append(cells, r.values[f.Name])
		}
		cells = append(cells, []string{m.Path})
		if err := w.Row(cells); err != nil {
			return nil, err
		}
	}
	if err := w.End(len(members), false); err != nil {
		return nil, err
	}
	if err := bw.Flush(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// tenantRow is one instance's row of the search: its fixed fields and the
// values of the metadata fields.
type tenantRow struct {
	in     tenant.SearchInstance
	values map[string][]string
}

// seriesRows reads the instance rows of one series from the search tables,
// by SOP Instance UID, as a masked key's search reads them when masked
// (tenant.SearchQuery.Hide): none of a series with an instance archived as
// received, and no series value of a study with one.
func (c Computed) seriesRows(ctx context.Context, path label.Path, masked bool) (map[string]tenantRow, error) {
	text := fmt.Sprintf("has patient (patient.label == %q) and has study (study.label == %q) and has series (series.label == %q)", path.Patient, path.Study, path.Series)
	node, err := query.Parse(text)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "the condition of a series' rows does not parse")
	}
	node, err = search.Registry().Resolve(node, query.LevelInstance)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "the condition of a series' rows cannot be resolved")
	}
	fields := make([]string, len(metadataFields))
	for i, f := range metadataFields {
		fields[i] = f.Name
	}
	q := tenant.SearchQuery{Level: query.LevelInstance, Condition: node, Fields: fields, Hide: masked, Page: master.Page{Limit: master.MaxPageLimit}}
	out := map[string]tenantRow{}
	for {
		got, err := c.DB.Search(ctx, q)
		if err != nil {
			return nil, err
		}
		for i, in := range got.Instances {
			r := tenantRow{in: in}
			if i < len(got.Values) {
				r.values = got.Values[i]
			}
			out[in.SOPInstanceUID] = r
		}
		if got.Next == "" {
			return out, nil
		}
		q.Page.Cursor = got.Next
	}
}

// SortFiles puts files in order of part and name, the order a package stores
// them in.
func SortFiles(files []tenant.PackageFile) {
	sort.SliceStable(files, func(i, j int) bool {
		if files[i].Part != files[j].Part {
			return files[i].Part < files[j].Part
		}
		return files[i].Name < files[j].Name
	})
}
