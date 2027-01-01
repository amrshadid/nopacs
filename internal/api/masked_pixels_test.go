// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"net/http"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// pixelsArchive is lab1 after a reception, through receivers that
// de-identify, of four CT images: a chest image (whose pixels are known
// clean) and a screen save of it (Image Type DERIVED\SECONDARY\SCREEN SAVE,
// which shows a person's details) in one series; an image of the head, not
// defaced, in another series of the same study; and, in a study of its own,
// a chest image whose Burned In Annotation says YES, which a pixel rule
// accepted as it is.
type pixelsArchive struct {
	f *placeFixture
	a *archive
	// files are the files received, by what each is.
	files map[string][]byte
	// at are the labels of each one's series.
	at map[string]label.Path
}

// pixelsAt receives the four images and returns the archive.
func pixelsAt(t *testing.T) pixelsArchive {
	t.Helper()
	f := newPlaceFixture(t)
	chest := withBodyPart(t, corpusFile(t, "CT_small.dcm"), "CHEST")
	files := map[string][]byte{
		"chest":  chest,
		"screen": reUID(t, withImageType(t, chest, `DERIVED\SECONDARY\SCREEN SAVE`), '7'),
		"head":   reUIDOf(t, reUID(t, withBodyPart(t, corpusFile(t, "CT_small.dcm"), "HEAD"), '5'), header.SeriesUID, '5'),
		"burned": reUIDOf(t, reUIDOf(t, reUID(t, withBurnedIn(t, chest, "YES"), '9'), header.SeriesUID, '9'), header.StudyUID, '9'),
	}
	deid := f.deidReceiver(t, "deid1", 11121, basicDocument())
	accepting := f.deidReceiver(t, "deid2", 11122, atRiskPixelsDocument())
	a := receiveArchiveAt(t, f, deid, [][]byte{files["chest"], files["screen"], files["head"]})
	a.send(t, accepting, files["burned"])
	a.settle(t)
	out := pixelsArchive{f: f, a: a, files: files, at: map[string]label.Path{}}
	for name, file := range files {
		path, in := a.heldBySOP(t, f.archivedUIDs(t, file).sop)
		if in.Profile.IsZero() {
			t.Fatalf("the %s image was archived as received; the test needs each de-identified", name)
		}
		out.at[name] = path
	}
	if out.at["chest"] != out.at["screen"] || out.at["chest"] == out.at["head"] || out.at["chest"].Study != out.at["head"].Study {
		t.Fatalf("the images are archived at %v; the test needs the chest and the screen save in one series and the head in another of their study", out.at)
	}
	return out
}

// uids returns the archived UIDs of the image named.
func (x pixelsArchive) uids(t *testing.T, name string) uids {
	t.Helper()
	return x.f.archivedUIDs(t, x.files[name])
}

// pixelsRefusals are the images a masked key is refused the pixels of, each
// with what its refusal says.
var pixelsRefusals = map[string][]string{
	"screen": {"Image Type (0008,0008) says SCREEN SAVE", "burned-in text", "as stored are given to a masked key"},
	"head":   {"Body Part Examined (0018,0015)", "can show the face", "deface.masked-pictures true"},
	"burned": {"accepted it as received", "redact pixel rule"},
}

// TestMaskedKeyIsGivenNoStoredPixelsNotKnownClean guards every route that
// hands out one instance's stored pixels: its DICOMweb retrieve (multipart
// and bare), its frames, a bulk value of it, its download (whole and a
// window), a link to it and its ReadFiles stream. A masked key is refused
// each for a screen save, a head not defaced and an image a pixel rule
// accepted at risk of burned-in text, the refusal naming why (403 audited as
// refused, or permission denied), and given each for the chest image; a key
// that is not masked is given every one.
func TestMaskedKeyIsGivenNoStoredPixelsNotKnownClean(t *testing.T) {
	t.Parallel()
	x := pixelsAt(t)
	f := x.f
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web, files := serveWeb(t, f.env), serveData(t, f.env)
	for _, name := range []string{"chest", "screen", "head", "burned"} {
		says, refused := pixelsRefusals[name]
		u, path := x.uids(t, name), x.at[name]
		inst := instancePath(u)
		for _, route := range []struct {
			rest   string
			header []string
		}{
			{inst, []string{"Accept", acceptStored}},
			{inst, []string{"Accept", "application/dicom"}},
			{inst + "/frames/1", nil},
			{inst + "/bulkdata?offset=0&length=16", nil},
		} {
			got := web.get(t, http.MethodGet, webPath(route.rest), masked, route.header...)
			switch {
			case !refused && got.status != http.StatusOK:
				t.Errorf("%s %s %v, masked: %d %q, want 200", name, route.rest, route.header, got.status, clipBody(got.body))
			case refused && got.status != http.StatusForbidden:
				t.Errorf("%s %s %v, masked: %d %q, want 403", name, route.rest, route.header, got.status, clipBody(got.body))
			case refused:
				for _, s := range says {
					if !strings.Contains(string(got.body), s) {
						t.Errorf("%s %s, masked: the refusal %q does not say %q", name, route.rest, got.body, s)
					}
				}
				id := got.header.Get(api.RequestIDHeader)
				if en := entriesOf(f.tenantLog("lab1"), id); len(en) != 1 || en[0].Outcome != master.OutcomeRefused {
					t.Errorf("%s %s, masked: the refusal is audited as %+v, want one refused entry", name, route.rest, en)
				}
			}
			if plain := web.get(t, http.MethodGet, webPath(route.rest), f.lab1Reader, route.header...); plain.status != http.StatusOK {
				t.Errorf("%s %s %v, plain reader: %d %q", name, route.rest, route.header, plain.status, clipBody(plain.body))
			}
		}
		for _, rest := range []string{downloadPath(path, u.sop), downloadPath(path, u.sop) + "?offset=0&length=16"} {
			got := files.get(t, http.MethodGet, rest, masked)
			if want := map[bool]int{false: http.StatusOK, true: http.StatusForbidden}[refused]; got.status != want {
				t.Errorf("%s download %s, masked: %d %q, want %d", name, rest, got.status, clipBody(got.body), want)
			}
			if plain := files.get(t, http.MethodGet, rest, f.lab1Reader); plain.status != http.StatusOK {
				t.Errorf("%s download %s, plain reader: %d", name, rest, plain.status)
			}
		}
		link := &v1.MakeLinksRequest{Tenant: "lab1", PatientLabel: path.Patient, StudyLabel: path.Study, SeriesLabel: path.Series, InstanceId: u.sop}
		read := &v1.ReadFilesRequest{Tenant: "lab1", PatientLabel: path.Patient, StudyLabel: path.Study, SeriesLabel: path.Series, InstanceId: u.sop}
		o, stream := call(f.as(masked).data.MakeLinks, link), files.readFiles(masked, read)
		if refused {
			if o.code() != connect.CodePermissionDenied || !strings.Contains(o.message(), says[0]) {
				t.Errorf("%s, a masked key's link: %v, want permission denied naming %q", name, o.err, says[0])
			}
			if connect.CodeOf(stream.err) != connect.CodePermissionDenied || len(stream.msgs) != 0 || !strings.Contains(stream.err.Error(), says[0]) {
				t.Errorf("%s, a masked key's ReadFiles: %v after %d messages, want permission denied naming %q before the first", name, stream.err, len(stream.msgs), says[0])
			}
		} else {
			if o.err != nil {
				t.Errorf("%s, a masked key's link: %v", name, o.err)
			}
			if stream.err != nil || len(stream.msgs) == 0 {
				t.Errorf("%s, a masked key's ReadFiles: %v, %d messages", name, stream.err, len(stream.msgs))
			}
		}
		if o := call(f.as(f.lab1Reader).data.MakeLinks, link); o.err != nil {
			t.Errorf("%s, the plain reader's link: %v", name, o.err)
		}
		if plain := files.readFiles(f.lab1Reader, read); plain.err != nil || len(plain.msgs) == 0 {
			t.Errorf("%s, the plain reader's ReadFiles: %v, %d messages", name, plain.err, len(plain.msgs))
		}
	}
}

// TestMaskedKeyRetrieveLeavesOutPixelsNotKnownClean guards the retrieve of
// several instances for a masked key: a study that holds the chest image,
// its screen save and a head not defaced answers 206 with the chest image
// alone and a Warning that says what was left out; a series whose only
// instance is refused answers 403 with its reason; a key that is not masked
// is answered every instance with 200. Once the tenant allows masked keys
// the images of heads not defaced (deface.masked-pictures), the head's
// series is retrieved by the masked key.
func TestMaskedKeyRetrieveLeavesOutPixelsNotKnownClean(t *testing.T) {
	t.Parallel()
	x := pixelsAt(t)
	f := x.f
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web := serveWeb(t, f.env)
	chest, head := x.uids(t, "chest"), x.uids(t, "head")
	study := "studies/" + chest.studyUID
	got := web.get(t, http.MethodGet, webPath(study), masked, "Accept", acceptStored)
	if got.status != http.StatusPartialContent {
		t.Fatalf("the study, masked: %d %q, want 206", got.status, clipBody(got.body))
	}
	if parts := partsOf(t, got, "application/dicom"); len(parts) != 1 || !strings.Contains(string(parts[0].body), chest.sop) {
		t.Errorf("the study, masked: %d parts, want the chest image alone", len(parts))
	}
	if w := got.header.Get("Warning"); !strings.Contains(w, "This key is masked") || !strings.Contains(w, "left out") {
		t.Errorf("the study, masked: Warning %q, want the one that says instances were left out (%q)", w, dicomweb.WarnMaskedPixels)
	}
	plain := web.get(t, http.MethodGet, webPath(study), f.lab1Reader, "Accept", acceptStored)
	if plain.status != http.StatusOK || len(partsOf(t, plain, "application/dicom")) != 3 || plain.header.Get("Warning") != "" {
		t.Errorf("the study, plain reader: %d, Warning %q, want 200 with the three images", plain.status, plain.header.Get("Warning"))
	}
	series := study + "/series/" + head.seriesUID
	refused := web.get(t, http.MethodGet, webPath(series), masked, "Accept", acceptStored)
	if refused.status != http.StatusForbidden || !strings.Contains(string(refused.body), "can show the face") {
		t.Errorf("the head's series, masked: %d %q, want 403 naming the face", refused.status, clipBody(refused.body))
	}
	f.setSetting(tenantScope("lab1"), settings.DefaceMaskedPictures, "true")
	if got := web.get(t, http.MethodGet, webPath(series), masked, "Accept", acceptStored); got.status != http.StatusOK {
		t.Errorf("the head's series, masked, with %s true: %d %q, want 200", settings.DefaceMaskedPictures, got.status, clipBody(got.body))
	}
}

// TestMaskedKeyPackageLeavesOutPixelsNotKnownClean guards a masked key's
// package: of the study, it holds the chest image alone and names in its
// list of what was left out each series an instance was left out of, with
// the reason, in the package's answer and in the archive its link serves;
// of the head's series alone, which leaves nothing, it is refused with the
// head's reason; a key that is not masked packs every image. A masked key's
// links to the series of the chest image and its screen save are refused
// with the screen save's reason, and its ReadFiles of the study before its
// first message.
func TestMaskedKeyPackageLeavesOutPixelsNotKnownClean(t *testing.T) {
	t.Parallel()
	x := pixelsAt(t)
	f := x.f
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	at := x.at["chest"]
	ask := func(ref string) *v1.CreatePackageRequest {
		return &v1.CreatePackageRequest{Tenant: "lab1", References: []string{ref}}
	}
	res := mustCall[*v1.CreatePackageResponse](t, "masked package", call(f.as(masked).downloads.CreatePackage, ask(at.Patient+"/"+at.Study)))
	pk := res.GetPackage()
	if pk.GetFiles() != 1 || len(pk.GetLeftOut()) != 2 {
		t.Fatalf("the masked package: %d files, left out %v; want the chest image, and the two series left out of", pk.GetFiles(), pk.GetLeftOut())
	}
	for _, l := range pk.GetLeftOut() {
		if !strings.Contains(l.GetReason(), api.MaskedPixelsReason) || !strings.HasPrefix(l.GetReason(), "1 instance(s)") {
			t.Errorf("left out %v: the reason does not say one instance was left out for its pixels", l)
		}
	}
	body := servePackages(t, f.env).get(t, http.MethodGet, res.GetParts()[0].GetUrl(), caller{})
	_, contents := tarEntries(t, body.body)
	if body.status != http.StatusOK || !strings.Contains(string(contents[pk.GetId()+"/left-out.txt"]), api.MaskedPixelsReason) {
		t.Errorf("the masked link: %d, left-out.txt %q, want the reason", body.status, contents[pk.GetId()+"/left-out.txt"])
	}
	plain := mustCall[*v1.CreatePackageResponse](t, "plain package", call(f.as(f.lab1Reader).downloads.CreatePackage, ask(at.Patient+"/"+at.Study)))
	if plain.GetPackage().GetFiles() != 3 || len(plain.GetPackage().GetLeftOut()) != 0 {
		t.Errorf("the plain reader's package: %v", plain.GetPackage())
	}
	head := x.at["head"]
	if o := call(f.as(masked).downloads.CreatePackage, ask(head.Patient+"/"+head.Study+"/"+head.Series)); o.code() != connect.CodePermissionDenied || !strings.Contains(o.message(), "can show the face") {
		t.Errorf("the head's series, masked: %v, want permission denied naming the face", o.err)
	}
	links := &v1.MakeLinksRequest{Tenant: "lab1", PatientLabel: at.Patient, StudyLabel: at.Study, SeriesLabel: at.Series}
	if o := call(f.as(masked).data.MakeLinks, links); o.code() != connect.CodePermissionDenied || !strings.Contains(o.message(), "SCREEN SAVE") {
		t.Errorf("the links of the series, masked: %v, want permission denied naming the screen save", o.err)
	}
	if res := mustCall[*v1.MakeLinksResponse](t, "the plain reader's links", call(f.as(f.lab1Reader).data.MakeLinks, links)); len(res.GetLinks()) != 2 {
		t.Errorf("the plain reader's links: %d, want 2", len(res.GetLinks()))
	}
	s := serveData(t, f.env)
	read := &v1.ReadFilesRequest{Tenant: "lab1", PatientLabel: at.Patient, StudyLabel: at.Study}
	if got := s.readFiles(masked, read); connect.CodeOf(got.err) != connect.CodePermissionDenied || len(got.msgs) != 0 {
		t.Errorf("ReadFiles of the study, masked: %v after %d messages, want a refusal before the first", got.err, len(got.msgs))
	}
	if got := s.readFiles(f.lab1Reader, read); got.err != nil || len(got.msgs) == 0 {
		t.Errorf("ReadFiles of the study, plain reader: %v, %d messages", got.err, len(got.msgs))
	}
}

// TestMaskedKeyIsRefusedAnImageWhoseSeriesMayHoldAHead guards an image labeled
// as the chest, or as a knee, in a series defacing judged: where its record says a head is
// there, or may be, and was not defaced, a masked key is refused its pixels as
// it is a head's, and where the record says there is none, or there is no
// record, it is given them as before. Judged by the label alone, a wrong label
// gives a masked key the face.
func TestMaskedKeyIsRefusedAnImageWhoseSeriesMayHoldAHead(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		part, reason string
		refused      bool
	}{{"CHEST", "fit_too_poor", true}, {"CHEST", "head_not_found_in_view", true}, {"CHEST", "partly_defaced", true}, {"KNEE", "fit_too_poor", true},
		{"CHEST", "not_a_head", false}, {"CHEST", "localizer", false}, {"CHEST", "", false}, {"KNEE", "not_a_head", false}} {
		reason, refused := c.reason, c.refused
		t.Run(c.part+" "+reason, func(t *testing.T) {
			t.Parallel()
			f := newPlaceFixture(t)
			chest := withBodyPart(t, corpusFile(t, "CT_small.dcm"), c.part)
			record := &tenant.SeriesDefacing{}
			if reason != "" {
				record = &tenant.SeriesDefacing{Reason: reason, Method: "test"}
			}
			deid := f.deidReceiver(t, "deid1", 11121, basicDocument())
			a := startArchive(t, f, func(p tenant.Pipeline) tenant.Pipeline { return defacingInjector{Pipeline: p, record: record} }, true)
			a.send(t, deid, chest)
			masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
			web, rest := serveWeb(t, f.env), instancePath(f.archivedUIDs(t, chest))
			for name, c := range map[string]struct {
				as   caller
				want int
			}{"masked": {masked, map[bool]int{true: http.StatusForbidden, false: http.StatusOK}[refused]}, "plain": {f.lab1Reader, http.StatusOK}} {
				if got := web.get(t, http.MethodGet, webPath(rest+"/frames/1"), c.as); got.status != c.want {
					t.Errorf("%s key: %d %q, want %d", name, got.status, clipBody(got.body), c.want)
				}
			}
		})
	}
}
