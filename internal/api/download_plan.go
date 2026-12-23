// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"crypto/sha256"
	"fmt"
	"hash/crc32"
	"io"
	"strconv"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/pack"
	"github.com/amrshadid/nopacs/internal/packaging"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/transcode"
)

// The bounds of the CRC-32s a ZIP package reads before it is made. A ZIP's
// local header carries each member's CRC-32 and comes before the member's
// bytes, so every one must be known before the first byte; an instance
// archived before the catalog kept it is read once, synchronously, here, and
// never again. A set that would need more than these is refused, and its
// maker asks for a tar, which needs none, or for fewer instances.
const (
	maxCRCFillInstances = 5000
	maxCRCFillBytes     = int64(8) << 30
)

// The bounds of the packages planned at once. A plan holds every instance of
// its set in memory (up to tenant.MaxPackageMembers), with its path and the
// files the archive writes itself, and reads the catalog and storages to
// make them, so a caller that sends many requests at once is held to a few
// (OWASP API4:2023), and the server to a few more.
const (
	maxPlansPerCaller = 2
	maxPlansAtOnce    = 8
)

// takePlan holds one of the caller's places to plan or make a package, or
// answers Exhausted when it holds all of them, or the server does.
func (c *core) takePlan(d access.Decision) (func(), error) {
	release, err := c.plans.Take(ownerOf(d))
	if err != nil {
		return nil, fault.New(fault.Exhausted, "the caller is planning or making "+strconv.Itoa(maxPlansPerCaller)+
			" download packages already, or the server as many as it makes at once; try again when one ends")
	}
	return release, nil
}

// builtPackage is a package as it would be made, before anything is stored.
type builtPackage struct {
	shape    packaging.Shape
	template packaging.Template
	now      time.Time
	expires  time.Time
	rows     []tenant.PackageMember
	// series holds, for each row in order, the labels of the series its
	// path was made from, as they were read.
	series []label.Path
	// left is what is left out as it is answered and kept beside the
	// package: for one of a snapshot a row for each reason (groupLeftOut),
	// where left-out.txt names each.
	left  []tenant.PackageLeftOut
	etag  string
	bytes int64
	// storage is where a prepared package's converted bytes are written: the
	// storage of its first instance. Empty for a package served as archived.
	storage string
	// stored are the files the archive writes itself, as they are kept with
	// a package that is ready as it is made; none for one that is prepared,
	// whose are made when it is ready.
	stored []tenant.PackageFile
	// partFiles and partSizes are each part's instance count and the exact
	// length of its archive.
	partFiles, partSizes []int64
}

// templateText is the path template the package records: the one its paths
// were made from, none for a file-set, whose File IDs are its paths.
func (b builtPackage) templateText() string {
	if b.shape.Layout == tenant.PackageMedia {
		return ""
	}
	return b.template.String()
}

// details are what the request's entry keeps of the package made: counts,
// never a label.
func (b builtPackage) details() map[string]string {
	return map[string]string{detailPackFiles: strconv.Itoa(len(b.rows)), detailPackParts: strconv.Itoa(len(b.partSizes)),
		detailPackBytes: strconv.FormatInt(b.bytes, 10)}
}

// planPackage resolves what ask names and lays out the package it would
// make, reading the catalog and, for a ZIP of instances whose CRC-32 is not
// yet known and when fill is set, their bytes once. Every refusal is an
// error of the request, for the caller to record.
func (c *core) planPackage(ctx context.Context, d access.Decision, p tenant.Pipeline, st tenant.Store, ask packageAsk, id string, fill bool) (builtPackage, error) {
	if err := checkDatasetAsk(ask); err != nil {
		return builtPackage{}, err
	}
	refs, err := checkRefs("references", ask.references)
	if err != nil {
		return builtPackage{}, err
	}
	excl, err := checkRefs("exclude", ask.exclude)
	if err != nil {
		return builtPackage{}, err
	}
	node, err := searchCondition(&v1.SearchRequest{Query: ask.search})
	if err != nil {
		return builtPackage{}, err
	}
	if len(refs) == 0 && node == nil && ask.dataset == "" {
		return builtPackage{}, invalid("references", "names at least one reference, or a search or a dataset is given")
	}
	switch ask.format {
	case v1.PackageFormat_PACKAGE_FORMAT_UNSPECIFIED, v1.PackageFormat_PACKAGE_FORMAT_TAR, v1.PackageFormat_PACKAGE_FORMAT_ZIP:
	default:
		return builtPackage{}, invalid("format", "is a format the contract defines")
	}
	switch ask.layout {
	case v1.PackageLayout_PACKAGE_LAYOUT_UNSPECIFIED, v1.PackageLayout_PACKAGE_LAYOUT_PLAIN, v1.PackageLayout_PACKAGE_LAYOUT_BAGIT, v1.PackageLayout_PACKAGE_LAYOUT_MEDIA:
	default:
		return builtPackage{}, invalid("layout", "is a layout the contract defines")
	}
	switch ask.metadata {
	case v1.PackageMetadata_PACKAGE_METADATA_UNSPECIFIED, v1.PackageMetadata_PACKAGE_METADATA_NONE, v1.PackageMetadata_PACKAGE_METADATA_CSV, v1.PackageMetadata_PACKAGE_METADATA_JSONL:
	default:
		return builtPackage{}, invalid("metadata", "is a table the contract defines")
	}
	if ask.layout == v1.PackageLayout_PACKAGE_LAYOUT_MEDIA && ask.template != "" {
		return builtPackage{}, invalid("path_template", "is empty with the media layout: the File IDs of a DICOM file-set are its paths")
	}
	if ask.transferSyntax != "" {
		// A lossy syntax is never a target: a lossy copy is a new instance
		// (PS3.3 C.7.6.1.1.5), which the archive does not invent, as a
		// DICOMweb read or a sender refuses it.
		if !transcode.Lossless(ask.transferSyntax) {
			return builtPackage{}, invalid("transfer_syntax", "is a lossless transfer syntax this archive writes, such as 1.2.840.10008.1.2.1 or 1.2.840.10008.1.2.4.90")
		}
		if ask.partBytes != 0 {
			return builtPackage{}, invalid("part_bytes", "is 0 with a transfer syntax: the sizes of converted instances are known only once the package is prepared")
		}
	}
	tmpl, err := packaging.ParseTemplate(ask.template)
	if err != nil {
		return builtPackage{}, invalid("path_template", err.Error())
	}
	if ask.partBytes != 0 && ask.partBytes < packaging.MinPartBytes {
		return builtPackage{}, invalid("part_bytes", "is 0 for one part, or at least 64 MiB")
	}
	if err := checkDescription(ask.description); err != nil {
		return builtPackage{}, err
	}
	values := c.values().OnTenant(st)
	most, err := values.DownloadPackageLifetime(ctx)
	if err != nil {
		return builtPackage{}, err
	}
	life := most
	if ask.hasLife {
		life = ask.life
		if life < time.Minute || life > most {
			return builtPackage{}, invalid("lifetime", "is from 1m to the tenant's download.package-lifetime, "+most.String())
		}
	}
	maxBytes, err := values.DownloadPackageBytes(ctx)
	if err != nil {
		return builtPackage{}, err
	}
	if ask.transferSyntax != "" {
		most, err := values.DownloadPreparedBytes(ctx)
		if err != nil {
			return builtPackage{}, err
		}
		if most == 0 {
			return builtPackage{}, tenant.Precondition("the tenant's download.prepared-bytes allows no package in another transfer syntax: ask for the instances as stored")
		}
	}

	spec := packaging.Spec{References: refs, Exclude: excl, Masked: d.Masked(), Media: ask.layout == v1.PackageLayout_PACKAGE_LAYOUT_MEDIA,
		MaxMembers: tenant.MaxPackageMembers, MaxBytes: maxBytes}
	if node != nil {
		if spec.Series, err = c.searchSeries(ctx, p, d, node); err != nil {
			return builtPackage{}, err
		}
	}
	var set datasetSet
	if ask.dataset != "" {
		if set, err = datasetSetOf(ctx, d, p, ask.dataset, ask.partBytes); err != nil {
			return builtPackage{}, err
		}
		spec.Frozen = set.members
	}
	spec.Numbers = func(ctx context.Context, series label.Path) (map[string]int64, error) {
		return instanceNumbers(ctx, p, series)
	}
	res, err := packaging.Resolve(ctx, p, spec, tmpl.UsesInstanceNumber())
	if err != nil {
		return builtPackage{}, err
	}
	if err := c.leaveOutMaskedPixels(ctx, d, p, st, ask.tenant, &res); err != nil {
		return builtPackage{}, err
	}
	res.LeftOut = append(set.left, res.LeftOut...)
	if ask.transferSyntax != "" {
		if err := c.refuseOverQuota(ctx, st, res.Bytes, ask.transferSyntax); err != nil {
			return builtPackage{}, err
		}
	}

	now := c.now()
	shape := packaging.Shape{ID: id, Format: tenant.PackageTar, Layout: tenant.PackagePlain, PartBytes: ask.partBytes, FixedTime: now.Truncate(time.Second).UTC(), SafePathVersion: pack.SafePathVersion}
	if ask.format == v1.PackageFormat_PACKAGE_FORMAT_ZIP {
		shape.Format = tenant.PackageZip
	}
	switch ask.layout {
	case v1.PackageLayout_PACKAGE_LAYOUT_BAGIT:
		shape.Layout = tenant.PackageBagIt
	case v1.PackageLayout_PACKAGE_LAYOUT_MEDIA:
		shape.Layout = tenant.PackageMedia
	}
	shape.Metadata = metadataName(ask.metadata)
	var crcs map[string]tenant.CRC32
	prepared := ask.transferSyntax != ""
	// A prepared package's CRC-32s are those of the converted bytes, known
	// when it is ready, so none is read now.
	if shape.Format == tenant.PackageZip && !prepared {
		if crcs, err = c.packageCRCs(ctx, d, p, ask.tenant, res.Items, fill); err != nil {
			return builtPackage{}, err
		}
	}
	b := builtPackage{shape: shape, template: tmpl, now: now, expires: now.Add(life).Truncate(time.Second), left: res.LeftOut, bytes: res.Bytes}
	if ask.dataset != "" {
		b.left = groupLeftOut(ask.dataset, res.LeftOut)
	}
	for _, it := range res.Items {
		b.series = append(b.series, it.Path)
	}
	if prepared {
		b.storage = res.Items[0].Instance.Storage
	}
	// The files the archive writes itself are made from the parts, once they
	// are cut, so the cut keeps room for them; a part they carry past its
	// bound all the same is cut again with more room, so a part served is
	// never larger than part_bytes.
	room := packaging.RoomFor(shape, res.LeftOut)
	if len(set.list) > 0 {
		room.Files++
		room.Fixed += int64(len(set.list))
	}
	var parts [][]pack.Member
	var files []tenant.PackageFile
	for attempt := 1; ; attempt++ {
		b.rows, parts, err = shape.Rows(res.Items, tmpl, crcs, room)
		if err != nil {
			return builtPackage{}, invalid("path_template", err.Error())
		}
		if files, err = c.packageFiles(ctx, d, p, ask, shape, id, b.rows, res.LeftOut); err != nil {
			return builtPackage{}, err
		}
		if len(set.list) > 0 {
			files = append(files, tenant.PackageFile{Part: 0, Name: tenant.PackageFileDataset, Content: set.list})
			packaging.SortFiles(files)
		}
		more, over, err := packaging.RoomNeeded(shape, parts, files, room)
		if err != nil {
			return builtPackage{}, err
		}
		if !over {
			break
		}
		if attempt == packaging.MaxCuts {
			return builtPackage{}, fault.New(fault.Internal, "the files a package's parts carry do not fit within part_bytes after "+strconv.Itoa(packaging.MaxCuts)+" cuts")
		}
		room = more
	}
	rows := b.rows
	for i, part := range parts {
		b.partFiles = append(b.partFiles, int64(len(part)))
		if prepared {
			// The archive's length follows from converted sizes not known yet.
			b.partSizes = append(b.partSizes, 0)
			continue
		}
		cont, err := shape.Container(part, i+1, len(parts), packaging.ExtraMembers(files, i))
		if err != nil {
			return builtPackage{}, err
		}
		b.partSizes = append(b.partSizes, cont.Size())
	}
	if prepared {
		return b, nil
	}
	b.stored = files
	b.etag = shape.ETag(rows, len(parts), files)
	return b, nil
}

// packageFiles makes the files the archive writes itself, from the rows as
// they are: the DICOMDIR of a file-set, the table of instances, and the list
// of what was left out. A package that asks for none of the first two and
// leaves nothing out has none, and reads nothing. The members' headers and
// rows are read here, once: a request for a plan reads them as the request
// for the package does, so the sizes it answers are the real ones. A
// prepared package's are made again when it is ready, from the converted
// sizes; they are made now only to refuse what cannot be indexed at the
// request.
func (c *core) packageFiles(ctx context.Context, d access.Decision, p tenant.Pipeline, ask packageAsk, shape packaging.Shape, id string,
	rows []tenant.PackageMember, left []tenant.PackageLeftOut) ([]tenant.PackageFile, error) {
	if shape.Layout != tenant.PackageMedia && shape.Metadata == tenant.PackageMetaNone && len(left) == 0 {
		return nil, nil
	}
	release, err := c.reads.Take(ownerOf(d))
	if err != nil {
		return nil, err
	}
	defer release()
	stores := c.newReadStores(p, ask.tenant)
	defer stores.Close()
	pk := tenant.Package{ID: id, Layout: shape.Layout, Metadata: shape.Metadata, TransferSyntax: ask.transferSyntax, Masked: d.Masked()}
	files, err := packaging.Computed{DB: p, Source: stores, Headers: packaging.StoresHeaders(stores), HeaderLimit: c.values().HeaderLimit}.Files(ctx, pk, rows, left)
	if err != nil {
		return nil, err
	}
	return files, nil
}

// searchSeries returns the series a search's condition finds, read at the
// series level as SearchService reads it, a masked key's search leaving out
// every series with a file archived as received.
func (c *core) searchSeries(ctx context.Context, p tenant.Searching, d access.Decision, node query.Node) ([]label.Path, error) {
	cond, err := resolveCondition(node, query.LevelSeries)
	if err != nil {
		return nil, err
	}
	q := tenant.SearchQuery{Level: query.LevelSeries, Condition: cond, Hide: originalsFor(d) == tenant.OriginalsHidden, Now: c.now(),
		Page: master.Page{Limit: master.MaxPageLimit}}
	var out []label.Path
	for {
		got, err := p.Search(ctx, q)
		if err != nil {
			return nil, listError(err, q.Page.Cursor)
		}
		for _, s := range got.Series {
			out = append(out, label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label})
			if len(out) > tenant.MaxPackageMembers {
				return nil, fault.New(fault.Invalid, "the search finds more series than a package holds instances: narrow it")
			}
		}
		if got.Next == "" {
			return out, nil
		}
		q.Page.Cursor = got.Next
	}
}

// instanceNumbers returns the Instance Numbers the search rows of a series'
// instances hold, by SOP Instance UID, through the instance level of the
// search: the catalog's own lists do not carry them.
func instanceNumbers(ctx context.Context, p tenant.Searching, series label.Path) (map[string]int64, error) {
	// Labels are held at their own levels, so each is compared inside the
	// "has" of that level (the search's own rule for a value of an ancestor).
	text := fmt.Sprintf("has patient (patient.label == %q) and has study (study.label == %q) and has series (series.label == %q)", series.Patient, series.Study, series.Series)
	node, err := searchCondition(&v1.SearchRequest{Query: text})
	if err != nil {
		return nil, err
	}
	if node, err = resolveCondition(node, query.LevelInstance); err != nil {
		return nil, err
	}
	q := tenant.SearchQuery{Level: query.LevelInstance, Condition: node, Page: master.Page{Limit: master.MaxPageLimit}}
	out := map[string]int64{}
	for {
		got, err := p.Search(ctx, q)
		if err != nil {
			return nil, listError(err, q.Page.Cursor)
		}
		for _, in := range got.Instances {
			if in.HasInstanceNumber {
				out[in.SOPInstanceUID] = in.InstanceNumber
			}
		}
		if got.Next == "" {
			return out, nil
		}
		q.Page.Cursor = got.Next
	}
}

// packageCRCs returns the CRC-32 of every item's archived bytes, by SOP
// Instance UID. Those the catalog does not hold yet are, when fill is set,
// computed by reading the instance once (checking the bytes against the
// archived SHA-256) and recorded, within maxCRCFillInstances and
// maxCRCFillBytes; without fill they stand as known zeros, which lay a ZIP
// out as the real values do, for a plan.
func (c *core) packageCRCs(ctx context.Context, d access.Decision, p tenant.Pipeline, name string, items []packaging.Item, fill bool) (map[string]tenant.CRC32, error) {
	out := make(map[string]tenant.CRC32, len(items))
	for start := 0; start < len(items); start += tenant.MaxCRCLookup {
		end := min(start+tenant.MaxCRCLookup, len(items))
		uids := make([]string, 0, end-start)
		for _, it := range items[start:end] {
			uids = append(uids, it.Instance.SOPInstanceUID)
		}
		got, err := p.InstanceChecksums(ctx, uids)
		if err != nil {
			return nil, err
		}
		for _, it := range items[start:end] {
			if g, ok := got[it.Instance.SOPInstanceUID]; ok && g.ArchivedSHA256 == it.Instance.ArchivedSHA256 && g.CRC32.Known {
				out[it.Instance.SOPInstanceUID] = g.CRC32
			}
		}
	}
	var unknown []packaging.Item
	var bytes int64
	for _, it := range items {
		if _, ok := out[it.Instance.SOPInstanceUID]; !ok {
			unknown = append(unknown, it)
			bytes += it.Instance.Length
		}
	}
	if len(unknown) == 0 {
		return out, nil
	}
	if len(unknown) > maxCRCFillInstances || bytes > maxCRCFillBytes {
		return nil, tenant.Precondition("a ZIP needs each instance's CRC-32 before its first byte, and " + strconv.Itoa(len(unknown)) +
			" of the set's instances were archived without one: more than can be read now (at most " + strconv.Itoa(maxCRCFillInstances) +
			" instances and 8 GiB); ask for a tar, or for fewer instances")
	}
	if !fill {
		for _, it := range unknown {
			out[it.Instance.SOPInstanceUID] = tenant.KnownCRC32(0)
		}
		return out, nil
	}
	release, err := c.reads.Take(ownerOf(d))
	if err != nil {
		return nil, err
	}
	defer release()
	stores := c.newReadStores(p, name)
	defer stores.Close()
	for _, it := range unknown {
		if f := c.seams.crcFilled; f != nil {
			f()
		}
		sum, err := readCRC(ctx, stores, it)
		if err != nil {
			return nil, err
		}
		if _, err := p.FillInstanceCRC32(ctx, it.Instance.SOPInstanceUID, it.Instance.ArchivedSHA256, sum); err != nil {
			return nil, err
		}
		out[it.Instance.SOPInstanceUID] = tenant.KnownCRC32(sum)
	}
	return out, nil
}

// readCRC reads an instance's archived bytes once and returns their CRC-32,
// after checking their SHA-256 and length against the catalog's, so a CRC-32
// of other bytes is never recorded.
func readCRC(ctx context.Context, stores *checkedread.Stores, it packaging.Item) (uint32, error) {
	in := it.Instance
	obj := checkedread.InstanceObject(in, "", it.Path)
	if err := stores.Readable(ctx, obj); err != nil {
		return 0, instanceFailure(err, it.Path)
	}
	opened, err := stores.Open(ctx, obj, in.Offset, in.Length)
	if err != nil {
		return 0, instanceFailure(err, it.Path)
	}
	defer func() { _ = opened.Body.Close() }() // Only read from.
	sha, crc := sha256.New(), crc32.NewIEEE()
	n, err := io.Copy(io.MultiWriter(sha, crc), opened.Body)
	if err != nil {
		return 0, instanceFailure(err, it.Path)
	}
	var got tenant.SHA256
	copy(got[:], sha.Sum(nil))
	if n != in.Length || got != in.ArchivedSHA256 {
		return 0, fault.New(fault.DataLoss, "an instance of the series "+it.Path.Patient+"/"+it.Path.Study+"/"+it.Path.Series+
			" does not match its archived checksum on its storage; no package is made of it")
	}
	return crc.Sum32(), nil
}

// PackagePath is the URL path of a package's part, starting "/": the route
// of the link, the tenant, the token and the part's number from 1.
func PackagePath(tenantName, token string, part int) string {
	return "/packages/" + tenantName + "/" + token + "/" + strconv.Itoa(part)
}
