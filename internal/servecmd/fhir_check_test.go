// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fhirServerEnv is the variable of the FHIR outside check, listed in
// docs/develop/testing.md: the base URL of a FHIR 4.0.1 server reachable on
// loopback over http, such as a HAPI FHIR server in a container
// (`make check-fhir` starts one for the run).
const fhirServerEnv = "NOPACS_CHECK_FHIR_URL"

// fhirResource is the part of an ImagingStudy the check compares.
type fhirResource struct {
	ResourceType string `json:"resourceType"`
	ID           string `json:"id"`
	Meta         struct {
		VersionID string `json:"versionId"`
	} `json:"meta"`
	Identifier []struct {
		System string `json:"system"`
		Value  string `json:"value"`
	} `json:"identifier"`
	Status string `json:"status"`
	// Subject is FHIR ImagingStudy.subject (1..1), the Patient reference.
	Subject struct {
		Identifier struct {
			System string `json:"system"`
			Value  string `json:"value"`
		} `json:"identifier"`
	} `json:"subject"`
	NumberOfSeries    int `json:"numberOfSeries"`
	NumberOfInstances int `json:"numberOfInstances"`
	Series            []struct {
		UID               string `json:"uid"`
		NumberOfInstances int    `json:"numberOfInstances"`
		Modality          struct {
			Code string `json:"code"`
		} `json:"modality"`
		Instance []struct {
			UID      string `json:"uid"`
			SOPClass struct {
				Code string `json:"code"`
			} `json:"sopClass"`
		} `json:"instance"`
	} `json:"series"`
}

// TestFHIRWithHAPI guards the FHIR ImagingStudy webhook against a FHIR
// server that is not NoPACs, on a real server process: the CT study sent
// by dcmtk's storescu through a receiver that de-identifies settles, and
// the webhook puts its ImagingStudy on the server by a conditional update,
// answered 201; the rest of the study sent after settles again, and the
// same resource is updated, answered 200, its version 2, one resource for
// the study.
// The resource holds what the catalog holds (the archived Study Instance
// UID, each series' UID, modality and count, every instance with the CT
// Image Storage class), no UID the files were sent with, and the server's
// own validator ($validate) finds no error in it. The study comes in two
// arrivals, the second completing it.
func TestFHIRWithHAPI(t *testing.T) {
	base, asked := os.LookupEnv(fhirServerEnv)
	if !asked {
		t.Skip(fhirServerEnv + " is not set; `make check-fhir` runs this check against a HAPI FHIR server")
	}
	if testing.Short() {
		t.Skip("runs a server process and a FHIR server; left out under -short")
	}
	u, err := url.Parse(strings.TrimSuffix(base, "/"))
	fhirPort, perr := strconv.Atoi(u.Port())
	if err != nil || perr != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Path != "/fhir" || fhirPort < 1 || fhirPort > 65535 {
		t.Fatal(fhirServerEnv + " is the base URL of a FHIR server on loopback, http://127.0.0.1:<port>/fhir")
	}
	// The base is written again from the port alone, so nothing of the
	// variable but a number reaches a request.
	base = "http://127.0.0.1:" + strconv.Itoa(fhirPort) + "/fhir"
	scu := storescu(t)
	originals := fhirOriginalUIDs(t)

	dataDir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dataDir); err != nil {
		t.Fatal(err)
	}
	child := startChildEnv(t, []string{childRealEnv + "=1"}, "serve", "--data-dir", dataDir)
	waitServing(t, dataDir, child)
	hc := socketClient(dataDir)
	defer hc.CloseIdleConnections()
	roots := filepath.Join(filepath.Dir(dataDir), "roots")
	if err := os.MkdirAll(roots, 0o700); err != nil {
		t.Fatal(err)
	}
	const tenantName = "fhir1"
	installation := func(name, value string) {
		post(t, hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"`+name+`","scope":{"installation":{}},"value":`+quoted(value)+`}}`)
	}
	installation("storage.directory-roots", "fast="+roots)
	installation("webhook.destinations", "127.0.0.1 ports="+strconv.Itoa(fhirPort))
	installation("webhook.allow-plain-http", "true")
	post(t, hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"`+tenantName+`","databaseType":"DATABASE_TYPE_SQLITE"}`)
	port := freePort(t)
	post(t, hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"receiver.ports","scope":{"tenant":"`+tenantName+`"},"value":"`+strconv.Itoa(port)+`"}}`)
	post(t, hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"`+tenantName+`","storage":{"name":"main","directory":{"root":"fast","path":"main"}}}`)
	post(t, hc, "/nopacs.v1.ProfileService/CreateProfileVersion", `{"tenant":"`+tenantName+`","name":"research","document":{"bases":["annex-e/basic:2026d"]}}`)
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+tenantName+`","receiver":{"name":"scanner","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","profile":{"name":"research","version":1},"dimse":{"port":`+strconv.Itoa(port)+`,"aeTitle":"ARCHIVE",`+
		`"allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"}]}}}}`)
	post(t, hc, "/nopacs.v1.WebhookService/CreateWebhook", `{"tenant":"`+tenantName+`","name":"fhir","url":`+quoted(base)+
		`,"format":"WEBHOOK_FORMAT_FHIR_IMAGINGSTUDY","mode":"WEBHOOK_MODE_FHIR_SERVER","credential":"a-token-the-server-ignores"}`)
	waitWithin(t, "the receiver to be up", 10*time.Second, func() bool {
		return bytes.Contains(post(t, hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"`+tenantName+`"}`), []byte(`"RECEIVER_STATE_UP"`))
	})

	send := func(files []string) {
		t.Helper()
		args := []string{"-aet", "STORESCU", "-aec", "ARCHIVE", "127.0.0.1", strconv.Itoa(port)}
		for _, f := range files {
			args = append(args, filepath.Join("..", "receive", "testdata", f))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if out, err := exec.CommandContext(ctx, scu, args...).CombinedOutput(); err != nil { //nolint:gosec // G204: a test's own tool and files.
			t.Fatalf("storescu: %v\n%s", err, out)
		}
	}
	// The study comes in two arrivals, so the second completion changes the
	// resource: a server keeps an update that changes nothing as the same
	// version.
	send(ctStudy[:5])
	fhirDeliveries(t, hc, tenantName, 1, child)
	sendFirst := len(ctStudy[:5])
	send(ctStudy[5:])
	codes := fhirDeliveries(t, hc, tenantName, 2, child)
	if !slices.Equal(codes, []int{200, 201}) {
		t.Errorf("the delivery log holds %v, newest first; want 200 (updated) after 201 (created)", codes)
	}

	var studies struct {
		Studies []struct {
			PatientLabel     string `json:"patientLabel"`
			Label            string `json:"label"`
			StudyInstanceUID string `json:"studyInstanceUid"`
		} `json:"studies"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.CatalogService/ListStudies", `{"tenant":"`+tenantName+`"}`), &studies); err != nil || len(studies.Studies) != 1 {
		t.Fatalf("the catalog's studies: %v, %v", studies, err)
	}
	sess := studies.Studies[0]
	var seriesList struct {
		Series []struct {
			SeriesInstanceUID string `json:"seriesInstanceUid"`
			Modality          string `json:"modality"`
			InstanceCount     string `json:"instanceCount"`
		} `json:"series"`
	}
	// Every series of the tenant, which holds the one study.
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.CatalogService/ListSeries", `{"tenant":"`+tenantName+`"}`), &seriesList); err != nil {
		t.Fatal(err)
	}

	raw, found := fhirSearch(t, base, sess.StudyInstanceUID)
	t.Logf("the FHIR server holds %d resource(s) for the study: %s", len(found), raw)
	if len(found) == 1 && found[0].NumberOfInstances == sendFirst {
		t.Errorf("the resource still counts the first arrival's %d instances", sendFirst)
	}
	if len(found) != 1 {
		t.Fatalf("the FHIR server holds %d ImagingStudy resources for the study, want 1", len(found))
	}
	r := found[0]
	if r.Meta.VersionID != "2" || r.Status != "available" || r.Identifier[0].System != "urn:dicom:uid" ||
		r.Identifier[0].Value != "urn:oid:"+sess.StudyInstanceUID || r.Subject.Identifier.Value != sess.PatientLabel {
		t.Errorf("the resource: version %q, status %q, identifier %+v, subject %+v", r.Meta.VersionID, r.Status, r.Identifier, r.Subject)
	}
	if r.NumberOfSeries != len(seriesList.Series) || r.NumberOfInstances != len(ctStudy) || len(r.Series) != len(seriesList.Series) {
		t.Errorf("the resource counts %d series and %d instances, the catalog %d and %d", r.NumberOfSeries, r.NumberOfInstances, len(seriesList.Series), len(ctStudy))
	}
	listed := 0
	for _, se := range r.Series {
		i := slices.IndexFunc(seriesList.Series, func(s struct {
			SeriesInstanceUID string `json:"seriesInstanceUid"`
			Modality          string `json:"modality"`
			InstanceCount     string `json:"instanceCount"`
		}) bool {
			return s.SeriesInstanceUID == se.UID
		})
		if i < 0 {
			t.Errorf("the resource's series %s is not in the catalog", se.UID)
			continue
		}
		if c := seriesList.Series[i]; strconv.Itoa(se.NumberOfInstances) != c.InstanceCount || se.Modality.Code != c.Modality || len(se.Instance) != se.NumberOfInstances {
			t.Errorf("series %s: %d instances (%d listed), modality %s; the catalog %s, %s", se.UID, se.NumberOfInstances, len(se.Instance), se.Modality.Code,
				c.InstanceCount, c.Modality)
		}
		for _, in := range se.Instance {
			listed++
			if in.SOPClass.Code != "urn:oid:1.2.840.10008.5.1.4.1.1.2" {
				t.Errorf("instance %s has the class %s", in.UID, in.SOPClass.Code)
			}
		}
	}
	if listed != len(ctStudy) {
		t.Errorf("%d instances listed, want %d", listed, len(ctStudy))
	}
	for _, o := range originals {
		if strings.Contains(raw, o) {
			t.Errorf("the resource holds the UID %s the study was sent with", o)
		}
	}
	fhirValidate(t, base, raw)

	// A relabel of the study updates the one resource under the same
	// conditions (its stable id), so the server never holds a second one;
	// then a published delete removes the resource, which a platform
	// mirroring the archive must not keep after the data is gone.
	var relabel struct {
		Correction struct {
			ID string `json:"id"`
		} `json:"correction"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.CorrectionService/Relabel", `{"tenant":"`+tenantName+`","target":{"patientLabel":`+
		quoted(sess.PatientLabel)+`,"studyLabel":`+quoted(sess.Label)+`},"toLabel":"relabeled-study","reason":"outside check"}`), &relabel); err != nil ||
		relabel.Correction.ID == "" {
		t.Fatalf("the relabel: %+v, %v", relabel, err)
	}
	fhirDeliveries(t, hc, tenantName, 3, child)
	raw, found = fhirSearch(t, base, sess.StudyInstanceUID)
	if len(found) != 1 || found[0].Meta.VersionID != "3" || !strings.Contains(raw, sess.PatientLabel+"/relabeled-study") {
		t.Fatalf("after the relabel the FHIR server holds %d resources, want one of version 3 named by the new label: %s", len(found), raw)
	}
	// A study with an earlier correction not yet purged is not deleted.
	post(t, hc, "/nopacs.v1.CorrectionService/PurgeCorrection", `{"tenant":"`+tenantName+`","id":`+quoted(relabel.Correction.ID)+`}`)
	waitWithin(t, "the relabel to be purged", time.Minute, func() bool {
		return bytes.Contains(post(t, hc, "/nopacs.v1.CorrectionService/GetCorrection", `{"tenant":"`+tenantName+`","id":`+quoted(relabel.Correction.ID)+`}`),
			[]byte("CORRECTION_STATE_PURGED"))
	})
	target := `"target":{"patientLabel":` + quoted(sess.PatientLabel) + `,"studyLabel":"relabeled-study"}`
	var preview struct {
		Preview struct {
			Confirm string `json:"confirm"`
		} `json:"preview"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.CorrectionService/Delete",
		`{"tenant":"`+tenantName+`",`+target+`,"reason":"outside check","validateOnly":true}`), &preview); err != nil || preview.Preview.Confirm == "" {
		t.Fatalf("the delete's preview: %+v, %v", preview, err)
	}
	post(t, hc, "/nopacs.v1.CorrectionService/Delete", `{"tenant":"`+tenantName+`",`+target+`,"reason":"outside check","confirm":`+quoted(preview.Preview.Confirm)+`}`)
	fhirDeliveries(t, hc, tenantName, 4, child)
	if raw, found = fhirSearch(t, base, sess.StudyInstanceUID); len(found) != 0 {
		t.Errorf("after the delete the FHIR server still holds %d resources: %s", len(found), raw)
	}
}

// fhirOriginalUIDs returns the Study, Series and SOP Instance UIDs the CT
// study's files hold, read by dcmtk's dcmdump.
func fhirOriginalUIDs(t *testing.T) []string {
	t.Helper()
	dump := filepath.Join(filepath.Dir(storescu(t)), "dcmdump")
	seen := map[string]bool{}
	for _, f := range ctStudy {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		out, err := exec.CommandContext(ctx, dump, "+P", "StudyInstanceUID", "+P", "SeriesInstanceUID", "+P", "SOPInstanceUID", //nolint:gosec // G204: a test's own tool.
			filepath.Join("..", "receive", "testdata", f)).Output()
		cancel()
		if err != nil {
			t.Fatalf("dcmdump %s: %v", f, err)
		}
		for line := range strings.SplitSeq(string(out), "\n") {
			if a, b := strings.Index(line, "["), strings.Index(line, "]"); a >= 0 && b > a {
				seen[line[a+1:b]] = true
			}
		}
	}
	if len(seen) < 3 {
		t.Fatalf("dcmdump read %d UIDs of the CT study", len(seen))
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	return out
}

// fhirDeliveries waits until the webhook's delivery log holds n attempts,
// each answered, and returns their HTTP statuses, newest first.
func fhirDeliveries(t *testing.T, hc *http.Client, tenantName string, n int, c *child) []int {
	t.Helper()
	var codes []int
	waitWithin(t, strconv.Itoa(n)+" deliveries to the FHIR server", 2*time.Minute, func() bool {
		var log struct {
			Deliveries []struct {
				Code   int    `json:"code"`
				Phrase string `json:"phrase"`
			} `json:"deliveries"`
		}
		if err := json.Unmarshal(post(t, hc, "/nopacs.v1.WebhookService/ListWebhookDeliveries", `{"tenant":"`+tenantName+`","name":"fhir"}`), &log); err != nil {
			t.Fatal(err)
		}
		codes = codes[:0]
		for _, d := range log.Deliveries {
			if d.Code < 200 || d.Code > 299 {
				t.Fatalf("a delivery was answered %d, %q\n%s", d.Code, d.Phrase, c.stderr.String())
			}
			codes = append(codes, d.Code)
		}
		return len(codes) >= n
	})
	return codes
}

// fhirSearch returns the FHIR server's ImagingStudy resources of the study,
// searched by its identifier, as JSON and read; the search is asked not to
// be answered from the server's cache.
func fhirSearch(t *testing.T, base, studyUID string) (string, []fhirResource) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, base+"/ImagingStudy?identifier="+url.QueryEscape("urn:dicom:uid|urn:oid:"+studyUID), nil)
	req.Header.Set("Accept", "application/fhir+json")
	req.Header.Set("Cache-Control", "no-cache")
	body := fhirDo(t, req)
	var bundle struct {
		Entry []struct {
			Resource json.RawMessage `json:"resource"`
		} `json:"entry"`
	}
	if err := json.Unmarshal(body, &bundle); err != nil {
		t.Fatalf("the search's bundle: %v\n%s", err, body)
	}
	var out []fhirResource
	raw := ""
	for _, e := range bundle.Entry {
		var r fhirResource
		if err := json.Unmarshal(e.Resource, &r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
		raw = string(e.Resource)
	}
	return raw, out
}

// fhirValidate asks the FHIR server's validator ($validate, FHIR 4.0.1
// resource-operation-validate) to check the resource against ImagingStudy,
// and fails on any issue of severity error or fatal; the others are logged.
func fhirValidate(t *testing.T, base, resource string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, base+"/ImagingStudy/$validate", strings.NewReader(resource))
	req.Header.Set("Content-Type", "application/fhir+json")
	req.Header.Set("Accept", "application/fhir+json")
	// A server answers a resource it finds errors in with 412 and the same
	// OperationOutcome, which the issues below then fail on.
	body := fhirDo(t, req, http.StatusPreconditionFailed)
	var outcome struct {
		ResourceType string `json:"resourceType"`
		Issue        []struct {
			Severity    string `json:"severity"`
			Diagnostics string `json:"diagnostics"`
			Location    []string
		} `json:"issue"`
	}
	if err := json.Unmarshal(body, &outcome); err != nil || outcome.ResourceType != "OperationOutcome" {
		t.Fatalf("$validate answered: %v\n%s", err, body)
	}
	for _, i := range outcome.Issue {
		t.Logf("$validate: %s: %s %v", i.Severity, i.Diagnostics, i.Location)
		if i.Severity == "error" || i.Severity == "fatal" {
			t.Errorf("$validate found an %s: %s", i.Severity, i.Diagnostics)
		}
	}
}

// fhirDo makes a request of the FHIR server and returns its body, failing
// the test unless it is answered 2xx or one of also.
func fhirDo(t *testing.T, req *http.Request, also ...int) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if (resp.StatusCode < 200 || resp.StatusCode > 299) && !slices.Contains(also, resp.StatusCode) {
		t.Fatalf("%s %s: %d\n%s", req.Method, req.URL, resp.StatusCode, body)
	}
	return body
}
