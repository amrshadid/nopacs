// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// sendRig is a masked key on a fake that holds series ser-1 and ser-2 of
// pat-p/stu-1 (two instances each) and a sender named research, and an
// "nopacs mcp" started on it.
func sendRig(t *testing.T) (*mcpClient, *rig) {
	t.Helper()
	r := maskedRig(t)
	archiveSeries(r, 1, 2)
	archiveSeries(r, 2, 2)
	searchRows(r, 1, 2)
	r.fake.CreateSender("lab1", &v1.Sender{Name: "research"})
	return startMCP(t, r.env), r
}

// sendJobs lists the send jobs of lab1 the fake holds, as "sender
// patient/study/series", by id.
func sendJobs(r *rig, ids ...string) []string {
	var out []string
	for _, id := range ids {
		if j := r.fake.Job("lab1", id); j != nil && j.GetSend() != nil {
			s := j.GetSend()
			out = append(out, fmt.Sprintf("%s %s/%s/%s", s.GetSender(), s.GetPatientLabel(), s.GetStudyLabel(), s.GetSeriesLabel()))
		}
	}
	return out
}

// TestMCPSendPreviewThenConfirm guards send_data: the first call answers the
// plan (the sender and the counts, no label) and a token and makes no job;
// the confirmed call makes one send job per target to the sender named and
// answers their ids; a search makes one per row; a token is refused for
// another sender or set, when reused and when made up, and makes no job.
func TestMCPSendPreviewThenConfirm(t *testing.T) {
	m, r := sendRig(t)
	args := `{"tenant":"lab1","sender":"research","refs":["pat-p/stu-1"]}`
	p := m.toolDoc("send_data", args)
	token, _ := p["confirmToken"].(string)
	plan, _ := p["plan"].(map[string]any)
	if p["preview"] != true || token == "" || p["sender"] != "research" || plan["files"].(float64) != 4 || plan["series"].(float64) != 2 {
		t.Fatalf("the preview: %v", p)
	}
	if text, _ := json.Marshal(p); strings.Contains(string(text), "pat-p") || strings.Contains(string(text), "ser-1") {
		t.Errorf("the preview holds a label: %s", text)
	}
	if got := sendJobs(r, "job_1", "job_1-1"); len(got) != 0 {
		t.Fatalf("the preview made jobs: %v", got)
	}
	for name, a := range map[string]string{
		"another sender":  withToken(`{"tenant":"lab1","sender":"pacs","refs":["pat-p/stu-1"]}`, token),
		"another set":     withToken(`{"tenant":"lab1","sender":"research","refs":["pat-p/stu-1/ser-1"]}`, token),
		"a made-up token": withToken(args, "bm90LWEtdG9rZW4"),
	} {
		if text, isErr := m.tool("send_data", a); !isErr || !strings.HasPrefix(text, "FAILED_PRECONDITION: ") {
			t.Errorf("%s: error %v, %q", name, isErr, text)
		}
	}
	doc := m.toolDoc("send_data", withToken(args, token))
	if doc["sent"] != true || fmt.Sprint(doc["jobs"]) != "[job_1-1]" {
		t.Fatalf("the send: %v", doc)
	}
	if got := sendJobs(r, "job_1-1"); fmt.Sprint(got) != "[research pat-p/stu-1/]" {
		t.Errorf("the jobs: %v", got)
	}
	if text, isErr := m.tool("send_data", withToken(args, token)); !isErr || !strings.Contains(text, "already used") {
		t.Errorf("a token twice: %v %q", isErr, text)
	}
	if got := sendJobs(r, "job_2-1"); len(got) != 0 {
		t.Errorf("a used token made jobs: %v", got)
	}

	search := `{"tenant":"lab1","sender":"research","search":"Modality == \"MR\""}`
	token = m.toolDoc("send_data", search)["confirmToken"].(string)
	doc = m.toolDoc("send_data", withToken(search, token))
	if got := sendJobs(r, "job_2-1", "job_2-2"); doc["sent"] != true || fmt.Sprint(got) != "[research pat-p/stu-1/ser-1 research pat-p/stu-1/ser-2]" {
		t.Errorf("the send by search: %v, jobs %v", doc, got)
	}
	for bad, want := range map[string]string{
		`{"tenant":"lab1","sender":"research"}`:                                                  "name what to send",
		`{"tenant":"lab1","refs":["pat-p"]}`:                                                     `"sender" is required`,
		`{"tenant":"lab1","sender":"research","refs":["pat-p"],"search":"Modality == \"MR\""}`:   "not both",
		`{"tenant":"lab1","sender":"research","refs":["pat-p/stu-1/ser-1/1.7.1.1"]}`:             "names an instance",
		`{"tenant":"lab1","sender":"research","search":"Modality == \"MR\"","level":"instance"}`: "series, study or patient",
	} {
		if text, isErr := m.tool("send_data", bad); !isErr || !strings.Contains(text, want) {
			t.Errorf("%s: error %v, %q; want %s", bad, isErr, text, want)
		}
	}
	m.close()
}

// modernCall sends a 2026-07-28 tools/call whose client declares
// elicitation, with more params, and returns its result.
func (m *mcpClient) modernCall(name, args, more string) map[string]any {
	m.t.Helper()
	m.id++
	line := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{"elicitation":{}}},"name":%q,"arguments":%s%s}}`,
		m.id, name, args, more)
	return m.line(line)
}

// line writes one message and reads the next one the server writes.
func (m *mcpClient) line(line string) map[string]any {
	m.t.Helper()
	if _, err := io.WriteString(m.in, line+"\n"); err != nil {
		m.t.Fatalf("writing: %v", err)
	}
	if !m.out.Scan() {
		m.t.Fatalf("no answer; stderr:\n%s", m.stderr.String())
	}
	var r map[string]any
	if err := json.Unmarshal(m.out.Bytes(), &r); err != nil {
		m.t.Fatalf("not JSON: %q", m.out.Text())
	}
	return r
}

// TestMCPSendAsksThePerson guards the question to the person on a confirmed
// send, in both forms: a 2026-07-28 client that declares elicitation is
// answered input_required with the plan as the message, and no job is made
// until it calls again with the person's answer; a decline or a cancel makes
// no job and spends the token; an accept makes it. A client of an earlier
// revision that declared elicitation at initialize is asked by a request of
// the server's own, with the same outcomes.
func TestMCPSendAsksThePerson(t *testing.T) {
	m, r := sendRig(t)
	args := `{"tenant":"lab1","sender":"research","refs":["pat-p/stu-1/ser-1"]}`
	ask := func() (string, string) {
		t.Helper()
		token := m.toolDoc("send_data", args)["confirmToken"].(string)
		res := m.modernCall("send_data", withToken(args, token), "")["result"].(map[string]any)
		q, _ := res["inputRequests"].(map[string]any)["approve"].(map[string]any)
		msg, _ := q["params"].(map[string]any)["message"].(string)
		if res["resultType"] != "input_required" || q["method"] != "elicitation/create" || !strings.Contains(msg, "research") || !strings.Contains(msg, "2 files") || strings.Contains(msg, "ser-1") {
			t.Fatalf("the question: %v", res)
		}
		return token, res["requestState"].(string)
	}
	for i, action := range []string{`{"action":"decline"}`, `{"action":"cancel"}`, `{"action":"accept","content":{"approve":false}}`} {
		token, state := ask()
		res := m.modernCall("send_data", withToken(args, token), fmt.Sprintf(`,"requestState":%q,"inputResponses":{"approve":%s}`, state, action))["result"].(map[string]any)
		text := res["content"].([]any)[0].(map[string]any)["text"].(string)
		if res["isError"] != true || !strings.Contains(text, "nothing was changed or sent") {
			t.Errorf("%s: %v", action, res)
		}
		if got := sendJobs(r, fmt.Sprintf("job_%d-1", i+1)); len(got) != 0 {
			t.Errorf("%s made jobs: %v", action, got)
		}
		if text, isErr := m.tool("send_data", withToken(args, token)); !isErr || !strings.Contains(text, "already used") {
			t.Errorf("%s left the token good: %q", action, text)
		}
	}
	token, state := ask()
	res := m.modernCall("send_data", withToken(args, token), fmt.Sprintf(`,"requestState":%q,"inputResponses":{"approve":{"action":"accept","content":{"approve":true}}}`, state))["result"].(map[string]any)
	if res["isError"] == true || fmt.Sprint(sendJobs(r, "job_1-1")) != "[research pat-p/stu-1/ser-1]" {
		t.Errorf("an accept: %v, jobs %v", res, sendJobs(r, "job_1-1"))
	}
	m.close()

	// An earlier revision, over stdio.
	old, r2 := sendRig(t)
	old.line(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{"elicitation":{}},"clientInfo":{"name":"test","version":"1"}}}`)
	if _, err := io.WriteString(old.in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	for i, answer := range []string{`{"action":"decline"}`, `{"action":"accept","content":{"approve":true}}`} {
		pre := old.line(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"send_data","arguments":%s}}`, 10+2*i, args))
		var doc map[string]any
		if err := json.Unmarshal([]byte(pre["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)), &doc); err != nil {
			t.Fatalf("the preview: %v", pre)
		}
		q := old.line(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"send_data","arguments":%s}}`, 11+2*i, withToken(args, doc["confirmToken"].(string))))
		if q["method"] != "elicitation/create" || q["id"] == nil {
			t.Fatalf("the question: %v", q)
		}
		id, _ := json.Marshal(q["id"])
		res := old.line(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, id, answer))["result"].(map[string]any)
		made := sendJobs(r2, "job_1-1")
		if i == 0 && (res["isError"] != true || len(made) != 0) {
			t.Errorf("a decline: %v, jobs %v", res, made)
		}
		if i == 1 && (res["isError"] == true || fmt.Sprint(made) != "[research pat-p/stu-1/ser-1]") {
			t.Errorf("an accept: %v, jobs %v", res, made)
		}
	}
	old.close()
}
