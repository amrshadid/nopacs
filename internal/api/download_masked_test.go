// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/packaging"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestMaskedPackageWithholdsTheValuesTheCatalogWithholds guards what a
// masked key's package carries of a series with an instance archived as
// received (here a mixed one): the catalog answers such a key that series
// without its Series Instance UID, modality, description and number, so the
// package's paths are made without them and its table of instances leaves
// them empty, while a plain reader's package of the same series carries
// them.
func TestMaskedPackageWithholdsTheValuesTheCatalogWithholds(t *testing.T) {
	t.Parallel()
	f, a, path, _ := mixedSeries(t)
	cs, err := a.p.CatalogSeries(ctx, path)
	if err != nil || !cs.AsReceived || cs.Values.Modality == "" || !cs.Values.HasSeriesNumber {
		t.Fatalf("the fixture's series is %+v (%v): the test needs one withheld from a masked key, with a modality and a number", cs, err)
	}
	number := strconv.Itoa(int(cs.Values.SeriesNumber))
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	ref := path.Patient + "/" + path.Study + "/" + path.Series
	ask := func() *v1.CreatePackageRequest {
		return &v1.CreatePackageRequest{Tenant: "lab1", References: []string{ref},
			PathTemplate: "{modality}-{series_number}-{series_description}/{instance}.dcm", Metadata: v1.PackageMetadata_PACKAGE_METADATA_CSV}
	}
	web := servePackages(t, f.env)
	read := func(res *v1.CreatePackageResponse) ([]string, [][]string) {
		t.Helper()
		body := web.get(t, http.MethodGet, res.GetParts()[0].GetUrl(), caller{})
		if body.status != http.StatusOK {
			t.Fatalf("the link answers %d", body.status)
		}
		names, contents := tarEntries(t, body.body)
		rows, err := csv.NewReader(bytes.NewReader(contents[res.GetPackage().GetId()+"/metadata.csv"])).ReadAll()
		if err != nil || len(rows) < 2 {
			t.Fatalf("the table: %v, %d rows", err, len(rows))
		}
		return names, rows
	}
	col := func(rows [][]string, name string) int {
		for i, c := range rows[0] {
			if c == name {
				return i
			}
		}
		t.Fatalf("the table has no column %s", name)
		return -1
	}

	res := mustCall[*v1.CreatePackageResponse](t, "masked package", call(f.as(masked).downloads.CreatePackage, ask()))
	names, rows := read(res)
	for _, n := range names {
		if parts := strings.Split(n, "/"); len(parts) == 3 && strings.HasSuffix(n, ".dcm") && parts[1] != "--" {
			t.Errorf("the masked package's path %q holds a value withheld from the key, want the folder %q", n, "--")
		}
	}
	for _, r := range rows[1:] {
		for _, name := range []string{"series_uid", "Modality", "SeriesNumber", "SeriesDescription"} {
			if v := r[col(rows, name)]; v != "" {
				t.Errorf("the masked package's table says %s %q, withheld from the key", name, v)
			}
		}
		for _, cell := range r {
			if cell == cs.SeriesUID {
				t.Errorf("the masked package's table holds the series' Series Instance UID")
			}
		}
	}

	// A plain reader's package of the same series carries them.
	plain := mustCall[*v1.CreatePackageResponse](t, "plain package", call(f.as(f.lab1Reader).downloads.CreatePackage, ask()))
	names, rows = read(plain)
	want := cs.Values.Modality + "-" + number + "-"
	found := false
	for _, n := range names {
		found = found || strings.Contains(n, "/"+want)
	}
	if !found {
		t.Errorf("the plain reader's paths %v do not start a folder with %q", names, want)
	}
	if got := rows[1][col(rows, "series_uid")]; got != cs.SeriesUID {
		t.Errorf("the plain reader's table says series_uid %q, want %q", got, cs.SeriesUID)
	}
}

// TestMaskedFileSetLeavesOutASeriesWhoseValuesAreWithheld guards the media
// layout for a masked key: a DICOMDIR's records copy the Series and Study
// Instance UIDs, the modality and the number from the instances' headers
// (PS3.3 F.5), so a series the catalog withholds those of from such a key is
// left out whole and named with the reason, its UID nowhere in the DICOMDIR,
// while a series archived de-identified in the same request is the file-set;
// a set of nothing else holds nothing the key may read and is refused.
func TestMaskedFileSetLeavesOutASeriesWhoseValuesAreWithheld(t *testing.T) {
	t.Parallel()
	f, a, path, clean := mixedSeries(t)
	cs, err := a.p.CatalogSeries(ctx, path)
	if err != nil || !cs.AsReceived {
		t.Fatalf("the fixture's series is %+v (%v)", cs, err)
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	mixedRef := path.Patient + "/" + path.Study + "/" + path.Series
	cleanRef := clean.Patient + "/" + clean.Study + "/" + clean.Series
	res := mustCall[*v1.CreatePackageResponse](t, "masked file-set", call(f.as(masked).downloads.CreatePackage, &v1.CreatePackageRequest{Tenant: "lab1",
		References: []string{mixedRef, cleanRef}, Layout: v1.PackageLayout_PACKAGE_LAYOUT_MEDIA}))
	pk := res.GetPackage()
	if pk.GetFiles() != int64(len(a.held(t, clean))) {
		t.Errorf("the masked file-set holds %d files, want the de-identified series' %d alone", pk.GetFiles(), len(a.held(t, clean)))
	}
	named := false
	for _, l := range pk.GetLeftOut() {
		if l.GetReference() == mixedRef && strings.Contains(l.GetReason(), packaging.MaskedMediaReason) {
			named = true
		}
	}
	if !named {
		t.Errorf("left_out is %v, want the withheld series named with the reason", pk.GetLeftOut())
	}
	web := servePackages(t, f.env)
	body := web.get(t, http.MethodGet, res.GetParts()[0].GetUrl(), caller{})
	_, contents := tarEntries(t, body.body)
	dir := contents[pk.GetId()+"/DICOMDIR"]
	if len(dir) == 0 || bytes.Contains(dir, []byte(cs.SeriesUID)) {
		t.Errorf("the DICOMDIR (%d bytes) holds the withheld series' UID", len(dir))
	}
	if left := contents[pk.GetId()+"/left-out.txt"]; bytes.Contains(left, []byte(cs.SeriesUID)) || !bytes.Contains(left, []byte(mixedRef)) {
		t.Errorf("left-out.txt is %q, want the series by its labels and no UID", left)
	}
	o := call(f.as(masked).downloads.CreatePackage, &v1.CreatePackageRequest{Tenant: "lab1", References: []string{mixedRef}, Layout: v1.PackageLayout_PACKAGE_LAYOUT_MEDIA})
	if o.err == nil {
		t.Error("a masked file-set of the withheld series alone was made")
	}
}

// TestAPackageAnswerFitsAMessageHoweverMuchIsLeftOut guards the answer that
// carries a package's link, said once: with the most rows a package keeps,
// each as long as it may be, it stays well inside a message, names the first
// and says how many it does not name.
func TestAPackageAnswerFitsAMessageHoweverMuchIsLeftOut(t *testing.T) {
	t.Parallel()
	rows := make([]tenant.PackageLeftOut, tenant.MaxPackageLeftOut)
	for i := range rows {
		rows[i] = tenant.PackageLeftOut{Ref: strings.Repeat("r", tenant.MaxPackageRef), Reason: strings.Repeat("w", tenant.MaxPackageReason)}
	}
	const message = 4 << 20 // The server's MaxMessageBytes.
	m := api.PackageMessage(tenant.Package{ID: "p"}, rows)
	if size := proto.Size(m); size > message/2 {
		t.Errorf("the answer takes %d bytes, a message holds %d", size, message)
	}
	got := m.GetLeftOut()
	if len(got) != 1001 || got[0].GetReference() != rows[0].Ref {
		t.Fatalf("the answer has %d rows, want 1,000 named and one that counts the rest", len(got))
	}
	if last := got[1000]; last.GetReference() != "" || !strings.HasPrefix(last.GetReason(), "99000 more left out: ") {
		t.Errorf("the last row is %v, want the count of the 99,000 not named", last)
	}
	if whole := api.PackageMessage(tenant.Package{ID: "p"}, rows[:1000]).GetLeftOut(); len(whole) != 1000 || whole[999].GetReference() == "" {
		t.Errorf("1,000 rows answer as %d, want each named and no count", len(whole))
	}
}
