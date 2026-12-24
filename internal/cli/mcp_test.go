// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// mcpToolCount is how many tools "nopacs mcp" lists, and mcpToolCountParts
// says of what: the one count every test of the list shares.
const (
	mcpToolCount      = 55
	mcpToolCountParts = "13 that read the archive by rows, 11 read tools that run commands, read_topics, view_images, 2 of this computer's files, 2 that read and upload a disc, upload_files, download_data, send_data, 21 that run commands, command_help"
)

// lockedBuffer is a buffer two goroutines may use.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

// Write appends p.
func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

// String returns what was written.
func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// mcpClient is "nopacs mcp" run in this process, and the client's end of its
// standard streams.
type mcpClient struct {
	t      *testing.T
	in     *io.PipeWriter
	out    *bufio.Scanner
	stderr *lockedBuffer
	code   chan int
	id     int
}

// startMCP runs "nopacs mcp" with env.
func startMCP(t *testing.T, env map[string]string) *mcpClient {
	t.Helper()
	return startMCPAt(t, env, func() time.Time { return fixedNow })
}

// startMCPAt is startMCP with the clock now.
func startMCPAt(t *testing.T, env map[string]string, now func() time.Time) *mcpClient {
	t.Helper()
	return startMCPArgs(t, env, now)
}

// startMCPArgs is startMCPAt with more flags of "nopacs mcp".
func startMCPArgs(t *testing.T, env map[string]string, now func() time.Time, flags ...string) *mcpClient {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	stderr := &lockedBuffer{}
	code := make(chan int, 1)
	go func() {
		code <- cli.Run(context.Background(), append([]string{"mcp"}, flags...), cli.Env{
			Stdin: inR, Stdout: outW, Stderr: stderr,
			Getenv: func(k string) string { return env[k] },
			Now:    now, Location: zone,
		})
		_ = outW.Close()
	}()
	sc := bufio.NewScanner(outR)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20) // an answer of pictures is up to 8 MiB of base64
	return &mcpClient{t: t, in: inW, out: sc, stderr: stderr, code: code}
}

// close ends the session as a host does, by closing standard input, and
// returns the exit code.
func (m *mcpClient) close() int {
	_ = m.in.Close()
	select {
	case c := <-m.code:
		return c
	case <-time.After(10 * time.Second):
		m.t.Fatal("nopacs mcp did not end after its input closed")
		return -1
	}
}

// request sends a modern request and returns its result, failing on a
// protocol error.
func (m *mcpClient) request(method, params string) map[string]any {
	m.t.Helper()
	m.id++
	meta := `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`
	if params != "" {
		meta += "," + params
	}
	line := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,"params":{%s}}`, m.id, method, meta)
	if _, err := io.WriteString(m.in, line+"\n"); err != nil {
		m.t.Fatalf("writing: %v", err)
	}
	if !m.out.Scan() {
		m.t.Fatalf("%s: no answer; stderr:\n%s", method, m.stderr.String())
	}
	var r map[string]any
	if err := json.Unmarshal(m.out.Bytes(), &r); err != nil {
		m.t.Fatalf("%s: not JSON: %q", method, m.out.Text())
	}
	if r["error"] != nil {
		m.t.Fatalf("%s: %v", method, r["error"])
	}
	return r["result"].(map[string]any)
}

// tool calls a tool and returns its text and whether it is a tool error.
func (m *mcpClient) tool(name, args string) (string, bool) {
	m.t.Helper()
	res := m.request("tools/call", fmt.Sprintf(`"name":%q,"arguments":%s`, name, args))
	return res["content"].([]any)[0].(map[string]any)["text"].(string), res["isError"].(bool)
}

// maskedRig is a fake over TLS whose caller is a masked key with the reader
// role on lab1, holding a small catalog.
func maskedRig(t *testing.T) *rig {
	t.Helper()
	r := newNetworkRigAs(t, false)
	r.fake.AddKey(&v1.Key{Id: "k00000000001", Holder: "review agent", Masked: true})
	r.fake.SetCallerMasked(true)
	r.fake.AddTenant(&v1.Tenant{Name: "lab1", DatabaseType: v1.DatabaseType_DATABASE_TYPE_SQLITE, State: v1.TenantState_TENANT_STATE_READY})
	r.fake.AddGrant("k00000000001", &v1.Scope{Kind: &v1.Scope_Tenant{Tenant: "lab1"}}, v1.Role_ROLE_READER)
	r.fake.AddPatient("lab1", &v1.Patient{Label: "pat-01", StudyCount: 1})
	r.fake.AddStudy("lab1", &v1.Study{PatientLabel: "pat-01", Label: "stu-01", StudyDate: "20240131", SeriesCount: 1})
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-01", StudyLabel: "stu-01", Label: "3", Modality: "MR", SeriesDescription: "t1 mprage", InstanceCount: 1},
		&fakeserver.Instance{ID: "i1", JSON: `{"00080060":{"vr":"CS","Value":["MR"]},"0008103E":{"vr":"LO","Value":["t1 mprage"]},"00180050":{"vr":"DS","Value":[1]}}`})
	r.fake.SetSearchRows(nil, nil, []*v1.Series{{PatientLabel: "pat-01", StudyLabel: "stu-01", Label: "3", Modality: "MR"}})
	r.fake.SetSearchCount(1, false)
	r.fake.SetSearchAttributes(&v1.SearchAttribute{Field: "Modality", Ready: true, Kind: "code", Example: "MR"})
	r.fake.ExportHandler = func(w http.ResponseWriter, req *http.Request) {
		// As the server does: at most limit rows, and "more" when rows
		// were left.
		w.Header().Set("Trailer", "Nopacs-Rows, Nopacs-Complete, Nopacs-More")
		rows := []string{`{"patient":"pat-01","study":"stu-01","series":"3","Modality":"MR"}`, `{"patient":"pat-01","study":"stu-01","series":"4","Modality":"MR"}`}
		n, more := len(rows), false
		if l, err := strconv.Atoi(req.URL.Query().Get("limit")); err == nil && l < n {
			n, more = l, true
		}
		for _, row := range rows[:n] {
			_, _ = io.WriteString(w, row+"\n")
		}
		end := fmt.Sprintf(`{"_end":true,"rows":%d`, n)
		if more {
			end += `,"more":true`
		}
		_, _ = io.WriteString(w, end+"}\n")
		w.Header().Set("Nopacs-Rows", strconv.Itoa(n))
		w.Header().Set("Nopacs-Complete", "true")
		w.Header().Set("Nopacs-More", strconv.FormatBool(more))
	}
	r.fake.AddJob("lab1", &v1.Job{Id: "retrieve_1", Kind: &v1.Job_Retrieve{Retrieve: &v1.RetrieveJob{}}, State: v1.JobState_JOB_STATE_DONE, Counts: &v1.JobCounts{}})
	var studyUIDs []*v1.RetrieveStudyReport
	for i := range 4000 {
		studyUIDs = append(studyUIDs, &v1.RetrieveStudyReport{Unit: int32(i), ArchivedStudyInstanceUid: "2.25." + strings.Repeat("7", 60)})
	}
	r.fake.SetRetrieveReport("lab1", "retrieve_1", &v1.RetrieveReport{Studies: studyUIDs})
	return r
}

// TestMCPRefusesAKeyThatIsNotMasked guards the rule that an assistant is
// served only with a masked key: a key without the flag and the local
// operator (who holds every value) are refused with exit 3 before any
// message is read, and nothing is written to standard output, which belongs
// to the protocol.
func TestMCPRefusesAKeyThatIsNotMasked(t *testing.T) {
	plain := newNetworkRig(t)
	plain.fake.AddKey(&v1.Key{Id: "k00000000001", Holder: "a person"})
	res := plain.run("mcp")
	if res.code != 3 || res.stdout != "" || !strings.Contains(res.stderr, "key k00000000001 is not masked") || !strings.Contains(res.stderr, "key create --masked") {
		t.Errorf("a plain key: exit %d, stdout %q, stderr %q", res.code, res.stdout, res.stderr)
	}
	local := newRig(t)
	res = local.run("mcp")
	if res.code != 3 || res.stdout != "" || !strings.Contains(res.stderr, "local operator") {
		t.Errorf("the local operator: exit %d, stdout %q, stderr %q", res.code, res.stdout, res.stderr)
	}
}

// TestMCPSession guards the tools over the API with a masked key: each
// answers the server's rows as JSON, the arguments reach the request, a
// refusal is a tool error naming the server's reason, the resources are
// served, standard error holds one line per request and no value, and the
// command ends with exit 0 when its input closes.
func TestMCPSession(t *testing.T) {
	r := maskedRig(t)
	m := startMCP(t, r.env)
	tools := m.request("tools/list", "")["tools"].([]any)
	if len(tools) != mcpToolCount {
		t.Errorf("%d tools listed, want %d (%s)", len(tools), mcpToolCount, mcpToolCountParts)
	}
	checks := []struct{ tool, args, want string }{
		{"list_tenants", `{}`, `"name":"lab1"`},
		{"list_patients", `{"tenant":"lab1"}`, `"label":"pat-01"`},
		{"list_studies", `{"tenant":"lab1","patient":"pat-01"}`, `"studyDate":"20240131"`},
		{"list_series", `{"tenant":"lab1","patient":"pat-01","study":"stu-01"}`, `"seriesDescription":"t1 mprage"`},
		{"search", `{"tenant":"lab1","condition":"Modality == \"MR\"","count":true}`, `"totalCount":1`},
		{"search_attributes", `{"tenant":"lab1"}`, `"field":"Modality"`},
		{"search_attributes", `{"tenant":"lab1"}`, `"aliases":["StudyInstanceUID","(0020,000D)"]`},
		{"series_metadata", `{"tenant":"lab1","patient":"pat-01","study":"stu-01","series":"3","attributes":["SeriesDescription","(0018,0050)"]}`, `"0008103E"`},
		{"export_search", `{"tenant":"lab1","limit":1}`, `"more":true`},
		{"export_search", `{"tenant":"lab1"}`, `"more":false`},
		{"agent_guide", `{}`, "nopacs agent guide"},
		// A report past one answer's bound is cut to its rows, not refused.
		{"job_report", `{"tenant":"lab1","id":"retrieve_1"}`, `"truncated"`},
	}
	for _, c := range checks {
		text, isErr := m.tool(c.tool, c.args)
		if isErr || !strings.Contains(text, c.want) {
			t.Errorf("%s %s: error %v, answer %s; want %s", c.tool, c.args, isErr, text, c.want)
		}
	}
	if text, _ := m.tool("series_metadata", `{"tenant":"lab1","patient":"pat-01","study":"stu-01","series":"3","attributes":["SeriesDescription"]}`); strings.Contains(text, "00080060") || strings.Contains(text, "dicomJson") {
		t.Errorf("series_metadata kept an attribute not asked, or the raw text: %s", text)
	}
	if text, _ := m.tool("export_search", `{"tenant":"lab1","limit":1}`); strings.Contains(text, `"series":"4"`) {
		t.Errorf("export_search answered past its limit: %s", text)
	}
	if reqs := r.fake.SearchRequests(); len(reqs) == 0 || reqs[0].GetQuery() != `Modality == "MR"` || !reqs[0].GetCount() {
		t.Errorf("the search request: %v", reqs)
	}
	if text, isErr := m.tool("list_patients", `{"tenant":"nope"}`); !isErr || !strings.HasPrefix(text, "NOT_FOUND: list patients: ") || !strings.Contains(text, "request id") {
		t.Errorf("a refusal: error %v, %q", isErr, text)
	}
	if text, isErr := m.tool("list_series", `{"tenant":"lab1","study":"stu-01"}`); !isErr || !strings.HasPrefix(text, "INVALID_ARGUMENT: ") {
		t.Errorf("a study without its patient: error %v, %q", isErr, text)
	}
	if text, isErr := m.tool("series_metadata", `{"tenant":"lab1","patient":"../x","study":"s","series":"3"}`); !isErr || !strings.Contains(text, "not a label") {
		t.Errorf("a path as a label: error %v, %q", isErr, text)
	}
	res := m.request("resources/list", "")["resources"].([]any)
	if len(res) != 3 || res[2].(map[string]any)["uri"] != "nopacs://tenants/lab1/search-attributes" {
		t.Errorf("resources: %v", res)
	}
	for uri, want := range map[string]string{
		"nopacs://guide/conditions":               "has series (",
		"nopacs://guide/agent":                    "Exit codes|view_images: Look at a series' images|COMMANDS NO TOOL OF THIS SERVER RUNS|nopacs storage create",
		"nopacs://tenants/lab1/search-attributes": `"field":"Modality"`,
	} {
		c := m.request("resources/read", fmt.Sprintf(`"uri":%q`, uri))["contents"].([]any)[0].(map[string]any)
		for _, part := range strings.Split(want, "|") {
			if !strings.Contains(c["text"].(string), part) {
				t.Errorf("%s does not hold %q: %v", uri, part, c)
			}
		}
	}
	if code := m.close(); code != 0 {
		t.Errorf("exit %d; stderr:\n%s", code, m.stderr.String())
	}
	logs := m.stderr.String()
	if !strings.Contains(logs, "serving with masked key k00000000001") || !strings.Contains(logs, "tools/call search: done") {
		t.Errorf("stderr lacks the start or a request line:\n%s", logs)
	}
	for _, value := range []string{"mprage", "pat-01", "Modality =="} {
		if strings.Contains(logs, value) {
			t.Errorf("stderr holds %q:\n%s", value, logs)
		}
	}
}

// TestMCPSendsItsClientRun guards "nopacs mcp --client-run": every call the
// session makes to the server carries the run as Nopacs-Client-Run, and a
// run the server would refuse is refused at start, before any call.
func TestMCPSendsItsClientRun(t *testing.T) {
	r := maskedRig(t)
	m := startMCPArgs(t, r.env, func() time.Time { return fixedNow }, "--client-run", "assistant session 7")
	if text, isErr := m.tool("list_tenants", `{}`); isErr || !strings.Contains(text, `"name":"lab1"`) {
		t.Fatalf("list_tenants: %v %s", isErr, text)
	}
	if code := m.close(); code != 0 {
		t.Fatalf("exit %d: %s", code, m.stderr.String())
	}
	runs := r.fake.ClientRuns()
	if len(runs) == 0 {
		t.Fatal("the session made no call")
	}
	for i, run := range runs {
		if run != "assistant session 7" {
			t.Errorf("call %d carried the run %q", i, run)
		}
	}
	before := len(r.fake.ClientRuns())
	if res := r.run("mcp", "--client-run", strings.Repeat("r", 129)); res.code != 2 || !strings.Contains(res.stderr, "--client-run is 1 to 128 bytes") {
		t.Errorf("a run too long: exit %d, %s", res.code, res.stderr)
	}
	if after := len(r.fake.ClientRuns()); after != before {
		t.Errorf("a refused run made %d calls", after-before)
	}
}
