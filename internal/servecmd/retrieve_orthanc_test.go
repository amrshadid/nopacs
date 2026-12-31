// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// The variables of the retrieve outside check, listed in
// docs/develop/testing.md: Orthanc's REST address, its DICOM port on this
// machine, and the address by which Orthanc reaches this machine (from a
// container, the host's address in the container's network), which a
// C-MOVE's files are sent to.
const (
	orthancURLEnv  = "NOPACS_CHECK_RETRIEVE_ORTHANC"
	orthancDIMSE   = "NOPACS_CHECK_RETRIEVE_ORTHANC_DIMSE"
	orthancHostEnv = "NOPACS_CHECK_RETRIEVE_HOST"
)

// TestRetrieveFromOrthanc guards the pulling of studies from other nodes
// against an archive that is not nopacs, Orthanc, on a real server process:
// Orthanc is loaded with public corpus files and synthetic files made from
// them; three nodes of one tenant point at it, by C-MOVE, by C-GET and by
// DICOMweb; each answers an echo; a STUDY query answers every study loaded
// with its count; each node retrieves a third of the studies into
// de-identifying receivers. Each study's report must hold what Orthanc was
// loaded with: expected and received the files loaded, the node's completed
// count the same, archived, duplicate and quarantined adding up to what was
// received, no instance missing by verification, the archived Study
// Instance UID the catalog's and never the original. A study asked for
// before its node's pull window opens waits for it and then comes in
// (retrieveInAWindow). The server's log names no original Study Instance UID.
func TestRetrieveFromOrthanc(t *testing.T) {
	base, asked := os.LookupEnv(orthancURLEnv)
	if !asked {
		t.Skip(orthancURLEnv + " is not set; `make check-retrieve` runs this check against an Orthanc container")
	}
	corpus := os.Getenv(corpusQREnv)
	if base == "" || corpus == "" {
		t.Fatal(orthancURLEnv + " and " + corpusQREnv + " name Orthanc's REST address and the public corpus's directory")
	}
	if testing.Short() {
		t.Skip("runs a server process against Orthanc; left out under -short")
	}
	dimse := os.Getenv(orthancDIMSE)
	if dimse == "" {
		dimse = "127.0.0.1:4242"
	}
	hostFromOrthanc := os.Getenv(orthancHostEnv)
	if hostFromOrthanc == "" {
		hostFromOrthanc = "host.docker.internal"
	}
	o := orthanc{t: t, base: strings.TrimRight(base, "/")}
	o.clear()

	// The files: the corpus's (each its own study) and synthetic studies of
	// several series, loaded through Orthanc's REST API, which says the
	// study each landed in.
	var files [][]byte
	for _, name := range qrCorpus {
		b, err := os.ReadFile(filepath.Join(corpus, name)) // #nosec G304 G703 -- a file of the public corpus the operator names.
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, b)
	}
	for _, f := range testkit.SearchFiles(t, filepath.Join("..", "receive", "testdata"), 3) {
		files = append(files, f.Bytes)
	}
	loaded := map[string]int{} // Study Instance UID → files loaded
	for _, b := range files {
		loaded[o.studyUIDOf(o.upload(b))]++
	}
	var studyUIDs []string
	for u := range loaded {
		studyUIDs = append(studyUIDs, u)
	}
	slices.Sort(studyUIDs)
	t.Logf("Orthanc holds %d files in %d studies", len(files), len(studyUIDs))

	dataDir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dataDir); err != nil {
		t.Fatal(err)
	}
	child := startChildEnv(t, []string{childRealEnv + "=1"}, "serve", "--data-dir", dataDir)
	waitServing(t, dataDir, child)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the server's log:\n%s", child.logText())
		}
	})
	hc := socketClient(dataDir)
	hc.Timeout = 5 * time.Minute
	defer hc.CloseIdleConnections()
	roots := filepath.Join(filepath.Dir(dataDir), "roots")
	if err := os.MkdirAll(roots, 0o700); err != nil {
		t.Fatal(err)
	}
	const tenantName = "pull1"
	dimseHost, dimsePort, _ := strings.Cut(dimse, ":")
	webURL, _ := url.Parse(o.base)
	setting := func(name, scope, value string) {
		post(t, hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"`+name+`","scope":`+scope+`,"value":`+quoted(value)+`}}`)
	}
	setting("storage.directory-roots", `{"installation":{}}`, "fast="+roots)
	dests := dimseHost
	if h := webURL.Hostname(); h != dimseHost {
		dests += "\n" + h
	}
	setting("sender.destinations", `{"installation":{}}`, dests)
	setting("sender.allow-plain-http", `{"installation":{}}`, "true")
	post(t, hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"`+tenantName+`","databaseType":"DATABASE_TYPE_SQLITE"}`)
	port := freePort(t)
	setting("receiver.ports", `{"tenant":"`+tenantName+`"}`, strconv.Itoa(port))
	post(t, hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"`+tenantName+`","storage":{"name":"main","directory":{"root":"fast","path":"main"}}}`)
	post(t, hc, "/nopacs.v1.ProfileService/CreateProfileVersion", `{"tenant":"`+tenantName+`","name":"research","document":{"bases":["annex-e/basic:2026d"]}}`)
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+tenantName+`","receiver":{"name":"scanner","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","profile":{"name":"research","version":1},"dimse":{"port":`+strconv.Itoa(port)+`,"aeTitle":"ARCHIVE",`+
		`"allowedCallers":{"rules":[{"callingAeTitle":"ORTHANC"}]}}}}`)
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+tenantName+`","receiver":{"name":"pulled","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","profile":{"name":"research","version":1},"job":{}}}`)
	waitWithin(t, "the receiver to be up", 15*time.Second, func() bool {
		return bytes.Contains(post(t, hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"`+tenantName+`"}`), []byte(`"RECEIVER_STATE_UP"`))
	})
	// Orthanc's own table: the receiver's AE title to this machine, for its
	// C-MOVEs, and the server's calling AE title, which it answers.
	o.modality("archive", "ARCHIVE", hostFromOrthanc, port)
	o.modality("nopacs", "NOPACS", hostFromOrthanc, 104)

	cc := connect.NewClient(connecthttp.NewTransport(hc, "http://local"))
	nodes := nopacsv1connect.NewNodeServiceClient(cc)
	jobs := nopacsv1connect.NewJobServiceClient(cc)
	ctx := context.Background()
	dimseNode := func(name, method, receiver string) {
		m := v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_MOVE
		if method == "get" {
			m = v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_GET
		}
		p, _ := strconv.Atoi(dimsePort)
		res, err := nodes.CreateNode(ctx, &v1.CreateNodeRequest{Tenant: tenantName, Node: &v1.Node{Name: name, Receiver: receiver,
			Type: &v1.Node_Dimse{Dimse: &v1.DimseNode{Host: dimseHost, Port: int32(p), CalledAeTitle: "ORTHANC", CallingAeTitle: "NOPACS", Method: m}}}}) //nolint:gosec // G115: a port.
		if err != nil {
			t.Fatalf("CreateNode %s: %v", name, err)
		}
		if len(res.GetWarnings()) != 0 {
			t.Errorf("node %s warned: %q", name, res.GetWarnings())
		}
	}
	dimseNode("orthanc-move", "move", "scanner")
	dimseNode("orthanc-get", "get", "pulled")
	if _, err := nodes.CreateNode(ctx, &v1.CreateNodeRequest{Tenant: tenantName, Node: &v1.Node{Name: "orthanc-web", Receiver: "pulled",
		Type: &v1.Node_Dicomweb{Dicomweb: &v1.DicomwebNode{Url: o.base + "/dicom-web", Authentication: v1.StowAuthentication_STOW_AUTHENTICATION_NONE}}}}); err != nil {
		t.Fatalf("CreateNode orthanc-web: %v", err)
	}
	for _, n := range []string{"orthanc-move", "orthanc-get", "orthanc-web"} {
		res, err := nodes.EchoNode(ctx, &v1.EchoNodeRequest{Tenant: tenantName, Name: n})
		if err != nil || !res.GetAnswered() {
			t.Fatalf("node %s did not answer an echo: %v %q", n, err, res.GetPhrase())
		}
	}

	// A STUDY query of each node answers every study loaded, with its count.
	for _, n := range []string{"orthanc-move", "orthanc-web"} {
		got := queryStudies(t, nodes, tenantName, n, "")
		if len(got) != len(loaded) {
			t.Errorf("node %s: the query answered %d studies, want %d", n, len(got), len(loaded))
		}
		for u, c := range loaded {
			if got[u] != strconv.Itoa(c) {
				t.Errorf("node %s: study %d answered %q instances, want %d", n, slices.Index(studyUIDs, u), got[u], c)
			}
		}
	}
	// A condition narrows the query, as Orthanc matches it.
	if one := queryStudies(t, nodes, tenantName, "orthanc-move", `StudyInstanceUID == "`+studyUIDs[0]+`"`); len(one) != 1 {
		t.Errorf("a query by Study Instance UID answered %d studies", len(one))
	}

	// Each node retrieves a third of the studies.
	groups := map[string][]string{}
	for i, u := range studyUIDs {
		n := []string{"orthanc-move", "orthanc-get", "orthanc-web"}[i%3]
		groups[n] = append(groups[n], u)
	}
	for _, n := range []string{"orthanc-move", "orthanc-get", "orthanc-web"} {
		res, err := nodes.Retrieve(ctx, &v1.RetrieveRequest{Tenant: tenantName, Node: n, StudyInstanceUids: groups[n], VerifyInstances: true,
			Reason: "outside check of retrieves"})
		if err != nil {
			t.Fatalf("Retrieve from %s: %v", n, err)
		}
		job := res.GetJob().GetId()
		var final *v1.GetJobReportResponse
		waitWithin(t, "the retrieve from "+n+" to end", 4*time.Minute, func() bool {
			rep, err := jobs.GetJobReport(ctx, &v1.GetJobReportRequest{Tenant: tenantName, Id: job, PageSize: 100})
			if err != nil {
				t.Fatalf("GetJobReport: %v", err)
			}
			final = rep
			s := rep.GetJob().GetState()
			return s != v1.JobState_JOB_STATE_QUEUED && s != v1.JobState_JOB_STATE_RUNNING
		})
		t.Logf("retrieve from %s: %s %q", n, final.GetJob().GetState(), final.GetJob().GetReason())
		checkRetrieveReport(t, hc, tenantName, n, final, groups[n], loaded)
	}
	retrieveInAWindow(t, nodes, jobs, tenantName, "orthanc-move", studyUIDs[0])
	log := child.logText()
	for _, u := range studyUIDs {
		if strings.Contains(log, u) {
			t.Errorf("the server's log names an original Study Instance UID")
			break
		}
	}
}

// retrieveInAWindow gives the node a pull window that opens in one to two
// minutes, asks for a study, and checks that the job waits until then with
// its reason, that nothing is asked of the node before, that an echo and a
// query are answered meanwhile, and that the study comes in once the window
// opens. The windows are removed after.
func retrieveInAWindow(t *testing.T, nodes nopacsv1connect.NodeServiceClient, jobs nopacsv1connect.JobServiceClient, tenantName, node, studyUID string) {
	t.Helper()
	ctx := context.Background()
	setWindows := func(windows ...*v1.PullWindow) {
		t.Helper()
		if _, err := nodes.UpdateNode(ctx, &v1.UpdateNodeRequest{Tenant: tenantName, Node: &v1.Node{Name: node, PullWindows: windows, PullTimeZone: "UTC"},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"pull_windows", "pull_time_zone"}}}); err != nil {
			t.Fatalf("UpdateNode %s: %v", node, err)
		}
	}
	opens := time.Now().UTC().Truncate(time.Minute).Add(2 * time.Minute)
	everyDay := []v1.Weekday{1, 2, 3, 4, 5, 6, 7}
	setWindows(&v1.PullWindow{Days: everyDay, Start: opens.Format("15:04"), End: opens.Add(30 * time.Minute).Format("15:04")})
	defer setWindows()
	res, err := nodes.Retrieve(ctx, &v1.RetrieveRequest{Tenant: tenantName, Node: node, StudyInstanceUids: []string{studyUID}, Reason: "outside check of a pull window"})
	if err != nil {
		t.Fatalf("Retrieve in a window: %v", err)
	}
	if j := res.GetJob(); j.GetReason() != "waiting for its window" || !j.GetRetrieve().GetWaitsUntil().AsTime().Equal(opens) {
		t.Errorf("the job waits %q until %v, want its window at %v", j.GetReason(), j.GetRetrieve().GetWaitsUntil().AsTime(), opens)
	}
	if e, err := nodes.EchoNode(ctx, &v1.EchoNodeRequest{Tenant: tenantName, Name: node}); err != nil || !e.GetAnswered() {
		t.Errorf("an echo outside the window: %v %q", err, e.GetPhrase())
	}
	if got := queryStudies(t, nodes, tenantName, node, `StudyInstanceUID == "`+studyUID+`"`); len(got) != 1 {
		t.Errorf("a query outside the window answered %d studies", len(got))
	}
	var final *v1.GetJobReportResponse
	waitWithin(t, "the retrieve in a window to end", 6*time.Minute, func() bool {
		asked := time.Now()
		rep, err := jobs.GetJobReport(ctx, &v1.GetJobReportRequest{Tenant: tenantName, Id: res.GetJob().GetId()})
		if err != nil {
			t.Fatalf("GetJobReport: %v", err)
		}
		final = rep
		s := rep.GetJob().GetState()
		if s != v1.JobState_JOB_STATE_QUEUED && time.Now().Before(opens) {
			t.Fatalf("at %v, before the window opens at %v, the job is %s", asked, opens, s)
		}
		return s != v1.JobState_JOB_STATE_QUEUED && s != v1.JobState_JOB_STATE_RUNNING
	})
	if s := final.GetRetrieve().GetStudies(); len(s) != 1 || s[0].GetReceived() == 0 || s[0].GetNodeFailed() != 0 {
		t.Errorf("the study pulled once the window opened: %v", s)
	}
}

// queryStudies asks a node at STUDY level and answers each study's UID with
// its Number of Study Related Instances.
func queryStudies(t *testing.T, nodes nopacsv1connect.NodeServiceClient, tenantName, node, condition string) map[string]string {
	t.Helper()
	s, err := nodes.Query(context.Background(), &v1.QueryRequest{Tenant: tenantName, Node: node, Condition: condition})
	if err != nil {
		t.Fatalf("Query %s: %v", node, err)
	}
	defer func() { _ = s.Close() }()
	out := map[string]string{}
	for {
		m, err := s.Receive()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatalf("Query %s: %v", node, err)
		}
		for _, match := range m.GetMatches() {
			var uid, count string
			for _, a := range match.GetAttributes() {
				switch a.GetKeyword() {
				case "StudyInstanceUID":
					uid = a.GetValue()
				case "NumberOfStudyRelatedInstances":
					count = a.GetValue()
				}
			}
			out[uid] = count
		}
	}
}

// checkRetrieveReport compares a retrieve's report with what Orthanc was
// loaded with, study by study, and the catalog with the archived UIDs.
func checkRetrieveReport(t *testing.T, hc *http.Client, tenantName, node string, rep *v1.GetJobReportResponse, asked []string, loaded map[string]int) {
	t.Helper()
	studyUIDs := rep.GetRetrieve().GetStudies()
	quarantined := 0
	defer func() {
		want := v1.JobState_JOB_STATE_DONE
		if quarantined > 0 {
			want = v1.JobState_JOB_STATE_PARTIAL
		}
		if s := rep.GetJob().GetState(); s != want {
			t.Errorf("node %s: the retrieve ended %s (%q), want %s", node, s, rep.GetJob().GetReason(), want)
		}
	}()
	if len(studyUIDs) != len(asked) {
		t.Fatalf("node %s: the report has %d studies, want %d", node, len(studyUIDs), len(asked))
	}
	var studies struct {
		Studies []struct {
			StudyInstanceUID string `json:"studyInstanceUid"`
		} `json:"studies"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.CatalogService/ListStudies", `{"tenant":"`+tenantName+`","pageSize":1000}`), &studies); err != nil {
		t.Fatal(err)
	}
	held := map[string]bool{}
	for _, s := range studies.Studies {
		held[s.StudyInstanceUID] = true
	}
	for _, s := range studyUIDs {
		want := int64(loaded[asked[s.GetUnit()]])
		label := fmt.Sprintf("node %s, study %d", node, s.GetUnit())
		// A file the receiver's profile holds in quarantine is the
		// pipeline's verdict, which the report must state, not hide: such a
		// study differs, and each file held is missing from the catalog.
		if s.GetState() != v1.RetrieveStudyState_RETRIEVE_STUDY_STATE_DONE || s.GetDiffers() != (s.GetQuarantined() > 0) {
			t.Errorf("%s: %s, differs %v (%q), %d quarantined %v", label, s.GetState(), s.GetDiffers(), s.GetDetail(), s.GetQuarantined(),
				s.GetQuarantinedByReason())
		}
		if s.GetQuarantined() > 0 {
			quarantined++
			t.Logf("%s: %d of %d files held in quarantine: %v", label, s.GetQuarantined(), s.GetReceived(), s.GetQuarantinedByReason())
		}
		if s.GetExpected() != want || s.GetReceived() != want || s.GetNodeCompleted() != want || s.GetNodeFailed() != 0 {
			t.Errorf("%s: expected %d, received %d, the node completed %d and failed %d; Orthanc was loaded with %d",
				label, s.GetExpected(), s.GetReceived(), s.GetNodeCompleted(), s.GetNodeFailed(), want)
		}
		if s.GetArchived()+s.GetDuplicate()+s.GetQuarantined() != s.GetReceived() {
			t.Errorf("%s: archived %d, duplicate %d and quarantined %d do not add up to received %d",
				label, s.GetArchived(), s.GetDuplicate(), s.GetQuarantined(), s.GetReceived())
		}
		if missing := int64(len(s.GetMissingInstanceUids())) + s.GetMissingNotListed(); missing != s.GetQuarantined() {
			t.Errorf("%s: %d instances missing from the catalog, %d held in quarantine", label, missing, s.GetQuarantined())
		}
		uid := s.GetArchivedStudyInstanceUid()
		if uid == asked[s.GetUnit()] || !strings.HasPrefix(uid, "2.25.") {
			t.Errorf("%s: the archived Study Instance UID is not the keyed remapping of the original", label)
		}
		if s.GetArchived() > 0 && !held[uid] {
			t.Errorf("%s: the catalog has no study of the archived Study Instance UID", label)
		}
		if s.GetPatientLabel() == "" {
			t.Errorf("%s: the report names no patient label", label)
		}
	}
}

// orthanc is the REST API of the Orthanc the check loads and reads.
type orthanc struct {
	t    *testing.T
	base string
}

// do sends a request to Orthanc and returns its answer, failing the test
// unless it is 2xx.
func (o orthanc) do(method, path string, body []byte, contentType string) []byte {
	o.t.Helper()
	req, err := http.NewRequest(method, o.base+path, bytes.NewReader(body))
	if err != nil {
		o.t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // G704: the address of the operator's own Orthanc.
	if err != nil {
		o.t.Fatalf("Orthanc %s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		o.t.Fatalf("Orthanc %s %s: %d %s", method, path, resp.StatusCode, out)
	}
	return out
}

// clear deletes every patient Orthanc holds, so a run starts from nothing.
func (o orthanc) clear() {
	var ids []string
	if err := json.Unmarshal(o.do(http.MethodGet, "/patients", nil, ""), &ids); err != nil {
		o.t.Fatal(err)
	}
	for _, id := range ids {
		o.do(http.MethodDelete, "/patients/"+id, nil, "")
	}
}

// upload stores one file and answers the Orthanc id of its study.
func (o orthanc) upload(b []byte) string {
	var r struct {
		ParentStudy string `json:"ParentStudy"`
	}
	if err := json.Unmarshal(o.do(http.MethodPost, "/instances", b, "application/dicom"), &r); err != nil || r.ParentStudy == "" {
		o.t.Fatalf("Orthanc did not say where it stored a file: %v", err)
	}
	return r.ParentStudy
}

// studyUIDOf answers the Study Instance UID of the study of that Orthanc id.
func (o orthanc) studyUIDOf(id string) string {
	var r struct {
		MainDicomTags struct {
			StudyInstanceUID string `json:"StudyInstanceUID"`
		} `json:"MainDicomTags"`
	}
	if err := json.Unmarshal(o.do(http.MethodGet, "/studies/"+id, nil, ""), &r); err != nil {
		o.t.Fatal(err)
	}
	return r.MainDicomTags.StudyInstanceUID
}

// modality puts an entry in Orthanc's table of DICOM peers, allowed every
// service.
func (o orthanc) modality(id, aet, host string, port int) {
	body, _ := json.Marshal(map[string]any{"AET": aet, "Host": host, "Port": port, "AllowEcho": true, "AllowFind": true,
		"AllowGet": true, "AllowMove": true, "AllowStore": true})
	o.do(http.MethodPut, "/modalities/"+id, body, "application/json")
}
