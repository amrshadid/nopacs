// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"net/http"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestMaskedKeyPackagesAndLinksAreJudgedAtFetch guards what a masked key
// made while the tenant allowed it the images of heads not defaced
// (deface.masked-pictures true): once the setting is turned off, a package
// of the head's series is refused at its fetch, 403 before any byte, naming
// the face and that a new package leaves such images out; a link to the
// head's file, made while allowed, was made, and the download it acts as
// is refused (its fetch through the server's link is the server's tests');
// a study link answers a retrieve of
// the study 206 with the chest image alone, and of the head 403. With the
// setting on again the package is served.
func TestMaskedKeyPackagesAndLinksAreJudgedAtFetch(t *testing.T) {
	t.Parallel()
	x := pixelsAt(t)
	f := x.f
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	f.setSetting(tenantScope("lab1"), settings.DefaceMaskedPictures, "true")
	f.setSetting(tenantScope("lab1"), "study-link.enabled", "true")
	head, chest := x.at["head"], x.at["chest"]
	hu := x.uids(t, "head")
	pk := mustCall[*v1.CreatePackageResponse](t, "the head's package", call(f.as(masked).downloads.CreatePackage,
		&v1.CreatePackageRequest{Tenant: "lab1", References: []string{head.Patient + "/" + head.Study + "/" + head.Series}}))
	mustCall[*v1.MakeLinksResponse](t, "the head's link", call(f.as(masked).data.MakeLinks,
		&v1.MakeLinksRequest{Tenant: "lab1", PatientLabel: head.Patient, StudyLabel: head.Study, SeriesLabel: head.Series, InstanceId: hu.sop}))
	study := mustCall[*v1.CreateStudyLinkResponse](t, "the study link", call(f.as(masked).studyLinks.CreateStudyLink,
		&v1.CreateStudyLinkRequest{Tenant: "lab1", Study: chest.Patient + "/" + chest.Study}))
	packages, data, web := servePackages(t, f.env), serveData(t, f.env), serveWeb(t, f.env)
	url := pk.GetParts()[0].GetUrl()
	if got := packages.get(t, http.MethodGet, url, caller{}); got.status != http.StatusOK {
		t.Fatalf("the package while allowed: %d %q", got.status, clipBody(got.body))
	}

	f.setSetting(tenantScope("lab1"), settings.DefaceMaskedPictures, "false")
	for _, h := range [][]string{nil, {"Range", "bytes=0-99"}} {
		got := packages.get(t, http.MethodGet, url, caller{}, h...)
		if got.status != http.StatusForbidden || len(got.body) != 0 {
			t.Errorf("the package %v once refused: %d with %d bytes, want 403 before any byte", h, got.status, len(got.body))
		}
		// The stand-in of the server writes no body: the refusal's words are
		// read from its audit entry, which records them.
		en := entriesOf(f.tenantLog("lab1"), got.header.Get(api.RequestIDHeader))
		if len(en) != 1 || en[0].Outcome != master.OutcomeRefused || !strings.Contains(en[0].Reason, "can show the face") || !strings.Contains(en[0].Reason, "make a new package") {
			t.Errorf("the package %v once refused is audited as %+v, want one refusal naming the face and a new package", h, en)
		}
	}
	if got := data.get(t, http.MethodGet, downloadPath(head, hu.sop), masked); got.status != http.StatusForbidden {
		t.Errorf("the head's download by the key whose link it was: %d %q, want 403", got.status, clipBody(got.body))
	}
	lf := &linkFixture{webFixture: &webFixture{f: f, s: web}}
	cu := x.uids(t, "chest")
	for _, fm := range formsOf(study) {
		got := lf.ask(t, fm, "studies/"+cu.studyUID, "Accept", acceptStored)
		if parts := partsOf(t, got, "application/dicom"); got.status != http.StatusPartialContent || len(parts) != 1 {
			t.Errorf("the study by its link %s: %d with %d parts, want 206 with the chest image", fm.name, got.status, len(parts))
		}
		if got := lf.ask(t, fm, instancePath(hu), "Accept", acceptStored); got.status != http.StatusForbidden {
			t.Errorf("the head by the study link %s: %d %q, want 403", fm.name, got.status, clipBody(got.body))
		}
	}

	f.setSetting(tenantScope("lab1"), settings.DefaceMaskedPictures, "true")
	if got := packages.get(t, http.MethodGet, url, caller{}); got.status != http.StatusOK {
		t.Errorf("the package allowed again: %d %q", got.status, clipBody(got.body))
	}
}

// TestMaskedKeyRetrieveVariantsLeaveOutPixelsNotKnownClean guards the other
// forms of a masked key's retrieve: HEAD of a study answers 206 with the
// Warning and no body, a Range request of a refused instance's download is
// 403, a retrieve asked in another transfer syntax refuses the head as the
// stored one does, and frames asked in any syntax are refused for the head.
func TestMaskedKeyRetrieveVariantsLeaveOutPixelsNotKnownClean(t *testing.T) {
	t.Parallel()
	x := pixelsAt(t)
	f := x.f
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web, data := serveWeb(t, f.env), serveData(t, f.env)
	cu, hu := x.uids(t, "chest"), x.uids(t, "head")
	head := web.get(t, http.MethodHead, webPath("studies/"+cu.studyUID), masked, "Accept", acceptStored)
	if head.status != http.StatusPartialContent || !strings.Contains(head.header.Get("Warning"), "This key is masked") || len(head.body) != 0 {
		t.Errorf("HEAD of the study, masked: %d, Warning %q, %d bytes; want 206 with the Warning and no body", head.status, head.header.Get("Warning"), len(head.body))
	}
	if got := data.get(t, http.MethodGet, downloadPath(x.at["head"], hu.sop), masked, "Range", "bytes=0-99"); got.status != http.StatusForbidden {
		t.Errorf("a range of the head's download, masked: %d %q, want 403", got.status, clipBody(got.body))
	}
	converted := `multipart/related; type="application/dicom"; transfer-syntax=1.2.840.10008.1.2`
	for _, c := range []struct {
		rest, accept string
	}{
		{instancePath(hu), converted},
		{instancePath(hu) + "/frames/1", `multipart/related; type="application/octet-stream"; transfer-syntax=*`},
	} {
		if plain := web.get(t, http.MethodGet, webPath(c.rest), f.lab1Reader, "Accept", c.accept); plain.status != http.StatusOK {
			t.Errorf("%s %s, plain reader: %d %q", c.rest, c.accept, plain.status, clipBody(plain.body))
		}
		if got := web.get(t, http.MethodGet, webPath(c.rest), masked, "Accept", c.accept); got.status != http.StatusForbidden || !strings.Contains(string(got.body), "can show the face") {
			t.Errorf("%s %s, masked: %d %q, want 403 naming the face", c.rest, c.accept, got.status, clipBody(got.body))
		}
	}
}

// TestMaskedKeyJudgesPixelsWithinItsReads guards that a masked key's
// judgment of an instance's pixels, which reads its header, is made within
// the server's bound on open reads: with every read held, a retrieve of the
// head (one instance and its study), its frames, its bulk data and its
// download each answer 429, as for any key, and not the 403 a judgment made
// outside the bound would give; once the reads are free each is refused
// with its reason.
func TestMaskedKeyJudgesPixelsWithinItsReads(t *testing.T) {
	t.Parallel()
	x := pixelsAt(t)
	f := x.f
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web, data := serveWeb(t, f.env), serveData(t, f.env)
	api.SetReadWait(web.h, -1)
	hu := x.uids(t, "head")
	inst := instancePath(hu)
	ask := func(want int, held string) {
		t.Helper()
		for _, rest := range []string{inst, "studies/" + hu.studyUID + "/series/" + hu.seriesUID, inst + "/frames/1", inst + "/bulkdata?offset=0&length=16"} {
			if got := web.get(t, http.MethodGet, webPath(rest), masked, "Accept", acceptAny(rest)); got.status != want {
				t.Errorf("%s, masked, %s: %d %q, want %d", rest, held, got.status, clipBody(got.body), want)
			}
		}
		if got := data.get(t, http.MethodGet, downloadPath(x.at["head"], hu.sop), masked); got.status != want {
			t.Errorf("the download, masked, %s: %d %q, want %d", held, got.status, clipBody(got.body), want)
		}
	}
	releaseWeb, releaseData := api.HoldServerReads(web.h), api.HoldServerReads(data.h)
	ask(http.StatusTooManyRequests, "every read held")
	releaseWeb()
	releaseData()
	ask(http.StatusForbidden, "the reads free")
}
