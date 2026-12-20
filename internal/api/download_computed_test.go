// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/fileset"
	"github.com/amrshadid/go-dicom/tag"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// readDICOMDIR parses the bytes of a DICOMDIR.
func readDICOMDIR(t testing.TB, b []byte) *fileset.DICOMDIR {
	t.Helper()
	df, err := filereader.ReadDICOMFile(filebase.NewFileReader(bytes.NewReader(b)))
	if err != nil {
		t.Fatalf("the DICOMDIR does not read: %v", err)
	}
	dd, err := fileset.ReadDICOMDIR(df)
	if err != nil {
		t.Fatalf("the DICOMDIR is not a file-set index: %v", err)
	}
	return dd
}

// recordFiles returns, for every record that names a file, its File ID and
// the SOP Instance UID and Transfer Syntax UID it names for it.
func recordFiles(dd *fileset.DICOMDIR) (ids, uids, syntaxes []string) {
	dd.Walk(func(rec *fileset.Record) bool {
		if len(rec.ReferencedFileID) > 0 {
			ids = append(ids, rec.Path("/"))
			uids = append(uids, strings.TrimRight(rec.StringValue(tag.New(0x0004, 0x1511)), " \x00"))
			syntaxes = append(syntaxes, strings.TrimRight(rec.StringValue(tag.New(0x0004, 0x1512)), " \x00"))
		}
		return true
	})
	return ids, uids, syntaxes
}

// TestMediaPackageIsAFileSet guards the media layout: the package is served
// as a DICOM file-set whose members sit at File IDs (PS3.10 8.2, 8.5), whose
// DICOMDIR indexes every one of them with the SOP Instance UID it holds, whose
// length and bytes are the same on every request, and which the manifest
// lists as it lists the instances; a file-set takes no path template.
func TestMediaPackageIsAFileSet(t *testing.T) {
	f := newPackageFixture(t)
	made := f.made(t, func(r *v1.CreatePackageRequest) { r.Layout = v1.PackageLayout_PACKAGE_LAYOUT_MEDIA })
	if made.GetPackage().GetLayout() != v1.PackageLayout_PACKAGE_LAYOUT_MEDIA || made.GetPackage().GetPathTemplate() != "" {
		t.Fatalf("the package is %v, want the media layout and no template", made.GetPackage())
	}
	whole := f.fetch(t, http.MethodGet, made.GetParts()[0].GetUrl())
	if whole.status != http.StatusOK || whole.header.Get("Content-Length") != strconv.Itoa(len(whole.body)) {
		t.Fatalf("the link: %d, length %s for %d bytes", whole.status, whole.header.Get("Content-Length"), len(whole.body))
	}
	if made.GetParts()[0].GetArchiveBytes() != int64(len(whole.body)) {
		t.Errorf("the part says %d archive bytes, the archive is %d", made.GetParts()[0].GetArchiveBytes(), len(whole.body))
	}
	names, contents := tarEntries(t, whole.body)
	root := made.GetPackage().GetId() + "/"
	dir := contents[root+"DICOMDIR"]
	if len(dir) == 0 {
		t.Fatalf("the archive holds %v, want a DICOMDIR at its root", names)
	}
	ids, uids, _ := recordFiles(readDICOMDIR(t, dir))
	if len(ids) != len(f.held) {
		t.Fatalf("the DICOMDIR names %d files, the series holds %d", len(ids), len(f.held))
	}
	want := map[string]bool{}
	for _, in := range f.held {
		want[in.SOPInstanceUID] = true
	}
	for i, id := range ids {
		if !want[uids[i]] {
			t.Errorf("the record of %s names the instance %q, which the series does not hold", id, uids[i])
		}
		if _, ok := contents[root+id]; !ok {
			t.Errorf("the record names %s, which the archive does not hold", id)
		}
		for _, c := range strings.Split(id, "/") {
			if len(c) < 1 || len(c) > 8 || strings.Trim(c, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_") != "" {
				t.Errorf("File ID component %q of %s is not 1 to 8 of A-Z, 0-9 and _ (PS3.10 8.5)", c, id)
			}
		}
	}
	// The files are the archived bytes, whole.
	sums := sumLines(t, contents[root+"manifest-sha256.txt"])
	if _, ok := sums["DICOMDIR"]; !ok {
		t.Errorf("the manifest lists %v, want the DICOMDIR among them", sums)
	}
	for _, id := range ids {
		if sums[id] == "" {
			t.Errorf("the manifest does not list %s", id)
		}
	}
	// The same bytes on a second request, and a range of them.
	again := f.fetch(t, http.MethodGet, made.GetParts()[0].GetUrl())
	if !bytes.Equal(again.body, whole.body) || again.header.Get("ETag") != whole.header.Get("ETag") {
		t.Error("a second request answers other bytes or another entity tag")
	}
	mid := len(whole.body) / 2
	ranged := f.fetch(t, http.MethodGet, made.GetParts()[0].GetUrl(), "Range", "bytes="+strconv.Itoa(mid)+"-")
	if ranged.status != http.StatusPartialContent || !bytes.Equal(ranged.body, whole.body[mid:]) {
		t.Errorf("the range from %d answers %d with %d bytes", mid, ranged.status, len(ranged.body))
	}
	// The File IDs are the paths, so a template has nothing to say.
	o := f.create(f.lab1Reader, func(r *v1.CreatePackageRequest) {
		r.Layout, r.PathTemplate = v1.PackageLayout_PACKAGE_LAYOUT_MEDIA, "{patient}/{instance}.dcm"
	})
	if o.code() != connect.CodeInvalidArgument || !strings.Contains(o.message(), "path_template") {
		t.Errorf("a file-set with a path template: %v", o.err)
	}
}

// TestMetadataTableBesideTheFiles guards the table of instances: metadata.csv
// holds the columns of an export of instances and the member's path, one row
// for each instance and none that identifies a person, and is listed in the
// manifest; metadata.jsonl holds the same rows as JSON Lines; in a bag the
// table is a tag file listed in the tag manifest and not part of the payload.
func TestMetadataTableBesideTheFiles(t *testing.T) {
	f := newPackageFixture(t)
	wantColumns := []string{"patient", "study", "series", "patient_id", "study_id", "series_id", "series_uid", "sop_instance_uid", "sop_class_uid",
		"instance_number", "bytes", "archived", "Modality", "SeriesNumber", "SeriesDescription", "path"}
	made := f.made(t, func(r *v1.CreatePackageRequest) { r.Metadata = v1.PackageMetadata_PACKAGE_METADATA_CSV })
	if made.GetPackage().GetMetadata() != v1.PackageMetadata_PACKAGE_METADATA_CSV {
		t.Errorf("the package says metadata %v", made.GetPackage().GetMetadata())
	}
	whole := f.fetch(t, http.MethodGet, made.GetParts()[0].GetUrl())
	names, contents := tarEntries(t, whole.body)
	root := made.GetPackage().GetId() + "/"
	table := contents[root+"metadata.csv"]
	rows, err := csv.NewReader(bytes.NewReader(table)).ReadAll()
	if err != nil {
		t.Fatalf("metadata.csv is not CSV: %v", err)
	}
	if !slices.Equal(rows[0], wantColumns) {
		t.Errorf("the columns are %v, want %v", rows[0], wantColumns)
	}
	if len(rows)-1 != len(f.held) {
		t.Fatalf("the table has %d rows, the series holds %d", len(rows)-1, len(f.held))
	}
	sizes := map[string]int64{}
	for _, in := range f.held {
		sizes[in.SOPInstanceUID] = in.Length
	}
	for _, row := range rows[1:] {
		m := map[string]string{}
		for i, c := range rows[0] {
			m[c] = row[i]
		}
		if m["patient"] != f.path.Patient || m["series"] != f.path.Series || strconv.FormatInt(sizes[m["sop_instance_uid"]], 10) != m["bytes"] {
			t.Errorf("a row is %v, want the series' labels and the instance's archived bytes", m)
		}
		if _, ok := contents[root+m["path"]]; !ok || !slices.Contains(names, root+m["path"]) {
			t.Errorf("the row's path %q is no member of the archive", m["path"])
		}
	}
	if _, ok := sumLines(t, contents[root+"manifest-sha256.txt"])["metadata.csv"]; !ok {
		t.Error("the manifest does not list metadata.csv")
	}

	jl := f.made(t, func(r *v1.CreatePackageRequest) { r.Metadata = v1.PackageMetadata_PACKAGE_METADATA_JSONL })
	_, jc := tarEntries(t, f.fetch(t, http.MethodGet, jl.GetParts()[0].GetUrl()).body)
	lines := strings.Split(strings.TrimSpace(string(jc[jl.GetPackage().GetId()+"/metadata.jsonl"])), "\n")
	if len(lines) != len(f.held)+1 || !strings.Contains(lines[len(lines)-1], `"_end": true`) {
		t.Fatalf("metadata.jsonl holds %d lines, want a row for each instance and the end line", len(lines))
	}
	var row map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &row); err != nil || row["Modality"] == nil || row["path"] == nil || row["bytes"] == nil {
		t.Errorf("a JSON Lines row is %v (%v)", row, err)
	}

	// In a bag the table is a tag file, listed in the tag manifest, and the
	// payload stays the instances.
	bag := f.made(t, func(r *v1.CreatePackageRequest) {
		r.Layout, r.Metadata = v1.PackageLayout_PACKAGE_LAYOUT_BAGIT, v1.PackageMetadata_PACKAGE_METADATA_CSV
	})
	bn, bc := tarEntries(t, f.fetch(t, http.MethodGet, bag.GetParts()[0].GetUrl()).body)
	broot := bag.GetPackage().GetId() + "/"
	if _, ok := sumLines(t, bc[broot+"tagmanifest-sha256.txt"])["metadata.csv"]; !ok {
		t.Errorf("the tag manifest does not list metadata.csv: %q", bc[broot+"tagmanifest-sha256.txt"])
	}
	if _, ok := sumLines(t, bc[broot+"manifest-sha256.txt"])["metadata.csv"]; ok {
		t.Error("the payload manifest lists metadata.csv")
	}
	if !strings.Contains(string(bc[broot+"bag-info.txt"]), "Payload-Oxum: ") || !strings.HasSuffix(strings.TrimSpace(string(bc[broot+"bag-info.txt"])), "."+strconv.Itoa(len(f.held))) {
		t.Errorf("bag-info.txt is %q, want a payload of the %d instances only", bc[broot+"bag-info.txt"], len(f.held))
	}
	if !slices.Contains(bn, broot+"metadata.csv") {
		t.Errorf("the bag holds %v, want metadata.csv at its top", bn)
	}
}

// TestPreparedFileSetNamesTheTransferSyntax guards a file-set served in
// another transfer syntax: the DICOMDIR is made when the converted bytes are
// fixed, and every record names the syntax the file is in, with the
// converted members and the table's sizes those of the converted bytes.
func TestPreparedFileSetNamesTheTransferSyntax(t *testing.T) {
	f := newPackageFixture(t)
	const target = "1.2.840.10008.1.2.1"
	var refs []string
	for _, p := range f.a.seriesList(t) {
		refs = append(refs, p.Patient+"/"+p.Study+"/"+p.Series)
	}
	made := f.made(t, func(r *v1.CreatePackageRequest) {
		r.References, r.TransferSyntax = refs, target
		r.Layout, r.Metadata = v1.PackageLayout_PACKAGE_LAYOUT_MEDIA, v1.PackageMetadata_PACKAGE_METADATA_JSONL
	})
	if err := f.preparer(t, 1<<30).Prepare(context.Background(), made.GetPackage().GetId()); err != nil {
		t.Fatal(err)
	}
	whole := f.fetch(t, http.MethodGet, made.GetParts()[0].GetUrl())
	if whole.status != http.StatusOK {
		t.Fatalf("the link: %d %q", whole.status, clipBody(whole.body))
	}
	_, contents := tarEntries(t, whole.body)
	root := made.GetPackage().GetId() + "/"
	ids, _, syntaxes := recordFiles(readDICOMDIR(t, contents[root+"DICOMDIR"]))
	if len(ids) == 0 {
		t.Fatal("the DICOMDIR names no file")
	}
	for i, ts := range syntaxes {
		if ts != target {
			t.Errorf("the record of %s names transfer syntax %q, want %q", ids[i], ts, target)
		}
		if _, ok := contents[root+ids[i]]; !ok {
			t.Errorf("the record names %s, which the archive does not hold", ids[i])
		}
	}
	var table int64
	for _, line := range strings.Split(strings.TrimSpace(string(contents[root+"metadata.jsonl"])), "\n") {
		var row struct {
			Bytes int64  `json:"bytes"`
			Path  string `json:"path"`
		}
		if json.Unmarshal([]byte(line), &row) == nil && row.Path != "" {
			if int64(len(contents[root+row.Path])) != row.Bytes {
				t.Errorf("the table says %d bytes for %s, the file holds %d", row.Bytes, row.Path, len(contents[root+row.Path]))
			}
			table++
		}
	}
	if table != int64(len(ids)) {
		t.Errorf("the table has %d rows, the DICOMDIR names %d files", table, len(ids))
	}
	pk, err := f.a.p.Package(context.Background(), made.GetPackage().GetId())
	if err != nil || pk.State != tenant.PackageReady {
		t.Errorf("the package is %+v (%v)", pk, err)
	}
}

// TestLeftOutListIsATagFileOfABag guards what a bag says of what it left out:
// the list is a tag file, listed in the tag manifest with its digest and not
// in the payload manifest, so a bag validator checks it and the payload's
// count and size (Payload-Oxum) stay the instances' (RFC 8493 2.2.1, 2.2.4).
func TestLeftOutListIsATagFileOfABag(t *testing.T) {
	t.Parallel()
	f, _, path, _ := mixedSeries(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	ref := path.Patient + "/" + path.Study + "/" + path.Series
	res := mustCall[*v1.CreatePackageResponse](t, "masked bag", call(f.as(masked).downloads.CreatePackage,
		&v1.CreatePackageRequest{Tenant: "lab1", References: []string{ref}, Layout: v1.PackageLayout_PACKAGE_LAYOUT_BAGIT}))
	web := servePackages(t, f.env)
	body := web.get(t, http.MethodGet, res.GetParts()[0].GetUrl(), caller{})
	_, contents := tarEntries(t, body.body)
	id := res.GetPackage().GetId() + "/"
	tags := sumLines(t, contents[id+"tagmanifest-sha256.txt"])
	payload := sumLines(t, contents[id+"manifest-sha256.txt"])
	sum, ok := tags["left-out.txt"]
	if !ok || sum != fmt.Sprintf("%x", sha256.Sum256(contents[id+"left-out.txt"])) {
		t.Errorf("the tag manifest does not list left-out.txt with its digest: %v", tags)
	}
	if _, ok := payload["left-out.txt"]; ok || len(payload) != 1 || !strings.Contains(string(contents[id+"bag-info.txt"]), "Payload-Oxum: ") || !strings.HasSuffix(strings.TrimSpace(string(contents[id+"bag-info.txt"])), ".1") {
		t.Errorf("the payload manifest or its Oxum counts the list: %v\n%s", payload, contents[id+"bag-info.txt"])
	}
}
