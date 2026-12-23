// SPDX-License-Identifier: Apache-2.0

package leaktest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// driveAPI calls every call of the table as every key, the keys of lowest
// grant first, and as a bad token and no key.
func driveAPI(t *testing.T, s *site, w *world, known map[string]method, rec *recorder) {
	t.Helper()
	calls := apiCalls(w)
	covered := map[string]bool{}
	for _, c := range calls {
		if m, ok := known[c.method]; !ok {
			t.Errorf("%s: the contract has no such method", c.label())
		} else {
			covered[c.method] = true
			if err := requestParses(m, c.body); err != nil {
				t.Errorf("%s: %v", c.label(), err)
			}
		}
	}
	for n := range known {
		if !covered[n] {
			t.Errorf("no call of %s: add one to apiCalls", n)
		}
	}
	callers := []caller{{name: "no-key"}, {name: "bad-token", secret: "nopacs_111111111111_1111111111111111111111111111111111111111111"}}
	callers = append(callers, w.keys...)
	for _, k := range callers {
		a := newAPI(s.listen, k.secret, k.name, rec)
		for _, last := range []bool{false, true} {
			for _, c := range calls {
				if c.last == last {
					if m, ok := known[c.method]; ok {
						a.call(m, c)
					}
				}
			}
		}
	}
}

// driveHTTP calls the routes that are not methods, as every key: DICOMweb
// search and metadata, the download of an instance, the metrics, and requests
// the server cannot read.
func driveHTTP(t *testing.T, s *site, w *world, known map[string]method, rec *recorder) {
	t.Helper()
	callers := []caller{{name: "no-key"}, {name: "bad-token", secret: "nopacs_111111111111_1111111111111111111111111111111111111111111"}}
	callers = append(callers, w.keys...)
	T := "/tenants/" + w.tenant
	for _, k := range callers {
		a := newAPI(s.listen, k.secret, k.name, rec)
		// The hidden series is asked for as well, under labels of its own
		// (checkHiddenAnswers): an image a note hid answers as one that is
		// not there.
		for _, x := range []struct {
			ref    seriesRef
			prefix string
		}{{w.deid, "http/"}, {w.raw, "http/"}, {w.hidden, "http/hidden-"}} {
			r := x.ref
			a.get(x.prefix+"download", T+"/instances/"+r.patient+"/"+r.study+"/"+r.series+"/"+r.instanceID)
			a.get(x.prefix+"download-range", T+"/instances/"+r.patient+"/"+r.study+"/"+r.series+"/"+r.instanceID+"?x=1")
			a.get(x.prefix+"dicomweb-series-search", T+"/dicom-web/series?SeriesInstanceUID="+r.seriesUID)
			a.get(x.prefix+"dicomweb-instance-metadata", T+"/dicom-web/instances?SOPInstanceUID="+r.sopUID)
		}
		a.get("http/download", T+"/instances/pat-nosuch/stu-nosuch/ser-nosuch/i-nosuch")
		for _, p := range []string{"/studies", "/series", "/instances", "/studies?PatientName=*", "/studies?PatientID=*", "/studies/1.2.3/metadata",
			"/studies/1.2.3/series/1.2.4/instances/1.2.5", "/studies/1.2.3/series/1.2.4/instances/1.2.5/frames/1", "/nothing", "/studies?limit=zzz"} {
			a.get("http/dicomweb"+p, T+"/dicom-web"+p)
		}
		a.get("http/dicomweb-other-tenant", "/tenants/"+w.other+"/dicom-web/studies")
		a.get("http/dicomweb-no-tenant", "/tenants/nosuch/dicom-web/studies")
		a.get("http/metrics", "/metrics")
		a.get("http/unknown", "/no/such/route")
		a.get("http/root", "/")
		// Requests the server cannot read: bad JSON, a field the contract
		// does not have, a wrong type, a wrong content type, a method that
		// does not exist, a GET of a method.
		get := known["GetSeries"]
		for _, body := range []string{"{bad json", `{"tenant":123}`, `{"tenant":"lab1","noSuchField":"x"}`, `{"tenant":"` + w.tenant + `","patientLabel":"` + strings.Repeat("a", 5000) + `"}`, ""} {
			a.unary(context.Background(), "http/bad-request", get, body, false)
		}
		for _, p := range []struct{ label, path, ctype string }{
			{"http/no-such-method", "/nopacs.v1.SeriesService/GetSeries", "application/json"},
			{"http/wrong-content-type", get.procedure, "text/plain"},
			{"http/no-such-service", "/nopacs.v1.Nothing/Nothing", "application/json"},
		} {
			req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, a.base+p.path, strings.NewReader(`{}`))
			req.Header.Set("Content-Type", p.ctype)
			a.do(p.label, req, false)
		}
		a.get("http/get-of-a-method", get.procedure)
	}
	driveStudyLinks(t, s, w, known, rec)
}

// driveStudyLinks reads a study through a link each key made, in both forms,
// with every read a viewer makes and some it should not: what a link's holder
// is answered, and what the server writes of it, holds no original value. A
// study the key may not see makes no link, and what it is told is searched
// too.
func driveStudyLinks(t *testing.T, s *site, w *world, known map[string]method, rec *recorder) {
	t.Helper()
	made := 0
	for _, k := range w.keys {
		maker := newAPI(s.listen, k.secret, k.name, rec)
		for _, x := range []seriesRef{w.deid, w.raw} {
			req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, maker.base+known["CreateStudyLink"].procedure,
				strings.NewReader(`{"tenant":"`+w.tenant+`","study":"`+x.patient+"/"+x.study+`"}`))
			req.Header.Set("Content-Type", "application/json")
			status, body := maker.do("http/study-link-made", req, false)
			var link struct {
				Token, LinkPath, TenantPath string
				Link                        struct{ StudyUID string }
			}
			if status != http.StatusOK {
				continue
			}
			if err := json.Unmarshal(body, &link); err != nil || link.Token == "" || link.Link.StudyUID == "" {
				t.Fatalf("a study link for %s: %v", k.name, err)
			}
			made++
			for form, a := range map[string]*api{link.LinkPath: newAPI(s.listen, "", k.name+" by link", rec), link.TenantPath: newAPI(s.listen, link.Token, k.name+" by token", rec)} {
				study := "/studies/" + link.Link.StudyUID
				instance := study + "/series/" + x.seriesUID + "/instances/" + x.sopUID
				for _, p := range []string{"/studies", "/series", "/instances", "/studies?PatientName=*&includefield=all", study, study + "/metadata", study + "/series", study + "/instances",
					study + "/series/" + x.seriesUID + "/metadata", instance, instance + "/metadata", instance + "/frames/1", instance + "/rendered", "/studies/1.2.3/metadata", "/nothing", "/studies?limit=zzz"} {
					a.get("http/study-link"+strings.NewReplacer(link.Link.StudyUID, "S", x.seriesUID, "SE", x.sopUID, "I").Replace(p), form+p)
				}
			}
		}
	}
	if made < 2 {
		t.Errorf("only %d study links were made, so what their holders are answered was not searched", made)
	}
}

// driveCanceled calls a few reading methods as keys that may, and a stream,
// with a context that ends before the answer, in the middle of it, and at
// once, so the server logs and audits a request whose client went away:
// what is written for a cancellation (the log, the audit entry of a
// request that ended) must hold no original value either.
func driveCanceled(w *world, s *site, known map[string]method, rec *recorder) {
	canceled := map[string]bool{"GetSeriesMetadata": true, "GetSeries": true, "ListPatients": true, "Search": true, "ListQuarantinedFiles": true}
	for _, k := range w.keys {
		if k.name != "tenant-reader" && k.name != "tenant-operator" && k.name != "installation-admin" {
			continue
		}
		a := newAPI(s.listen, k.secret, k.name, rec)
		for _, c := range apiCalls(w) {
			m, ok := known[c.method]
			if !ok || !canceled[c.method] {
				continue
			}
			for _, after := range []time.Duration{0, 200 * time.Microsecond, 2 * time.Millisecond} {
				ctx, cancel := context.WithTimeout(context.Background(), max(after, time.Nanosecond))
				a.unary(ctx, "http/canceled-"+c.method, m, c.body, false)
				cancel()
			}
		}
		for _, after := range []time.Duration{0, 5 * time.Millisecond} {
			ctx, cancel := context.WithTimeout(context.Background(), max(after, time.Nanosecond))
			a.stream(ctx, "http/canceled-Watch", known["Watch"], `{"tenant":"`+w.tenant+`"}`, false)
			cancel()
		}
	}
}

// drainAudit reads the audit log and the event feed through the API as keys
// that may, last, so that they hold every call of the run: every page of the
// installation's log and of lab1's, the verification and the export, and the
// event feed from its start.
func drainAudit(t *testing.T, s *site, w *world, rec *recorder) {
	t.Helper()
	known := contract()
	for _, k := range w.keys {
		if k.name != "installation-admin" && k.name != "installation-reader" && k.name != "installation-operator" && k.name != "tenant-admin" && k.name != "tenant-reader" {
			continue
		}
		a := newAPI(s.listen, k.secret, k.name, rec)
		for _, scope := range []string{`{"installation":{}}`, `{"tenant":"lab1"}`} {
			token := ""
			for page := 0; page < 400; page++ {
				body := fmt.Sprintf(`{"scope":%s,"pageSize":1000,"pageToken":%q}`, scope, token)
				req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, a.base+known["ListAuditEntries"].procedure, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				status, out := a.do("audit-api", req, false)
				var next struct {
					NextPageToken string `json:"nextPageToken"`
				}
				if status != http.StatusOK || json.Unmarshal(out, &next) != nil || next.NextPageToken == "" {
					break
				}
				token = next.NextPageToken
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			a.stream(ctx, "audit-api export", known["ExportAudit"], fmt.Sprintf(`{"scope":%s}`, scope), false)
			cancel()
			a.unary(context.Background(), "audit-api verify", known["VerifyAudit"], fmt.Sprintf(`{"scope":%s}`, scope), false)
			// The events kept so far are read from an installation's feed
			// (resume); one tenant's feed starts from now.
			feed := fmt.Sprintf(`{"scope":%s,"resume":true}`, scope)
			if scope != `{"installation":{}}` {
				feed = fmt.Sprintf(`{"scope":%s}`, scope)
			}
			ctx, cancel = context.WithTimeout(context.Background(), 6*time.Second)
			a.stream(ctx, "events-feed", known["Watch"], feed, false)
			cancel()
		}
	}
}
