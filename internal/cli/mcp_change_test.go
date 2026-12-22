// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// changeRig is the masked rig with the key made admin on lab1, a storage, a
// receiver, a sender and a held file to act on.
func changeRig(t *testing.T) *rig {
	t.Helper()
	r := maskedRig(t)
	r.fake.AddGrant("k00000000001", &v1.Scope{Kind: &v1.Scope_Tenant{Tenant: "lab1"}}, v1.Role_ROLE_ADMIN)
	r.fake.CreateStorage("lab1", &v1.Storage{Name: "main", Type: &v1.Storage_Directory{Directory: &v1.DirectoryStorage{Root: "fast", Path: "mri"}}})
	r.fake.CreateReceiver("lab1", &v1.Receiver{Name: "scanner1", Enabled: true, Storage: "main", QuietPeriod: durationpb.New(60 * time.Second),
		Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 11300, AeTitle: "NOPACS"}}})
	r.fake.CreateSender("lab1", &v1.Sender{Name: "pacs1", Type: &v1.Sender_Dimse{Dimse: &v1.DimseSender{Host: "pacs.example.org", Port: 104, CalledAeTitle: "PACS", CallingAeTitle: "NOPACS"}}})
	r.fake.AddQuarantined("lab1", &v1.QuarantinedFile{Id: "q-0001", State: v1.QuarantineState_QUARANTINE_STATE_HELD, ContentKept: true, Receiver: "scanner1"}, `{}`)
	return r
}

// toolDoc calls a tool and reads its answer as JSON, failing on a tool error.
func (m *mcpClient) toolDoc(name, args string) map[string]any {
	m.t.Helper()
	text, isErr := m.tool(name, args)
	if isErr {
		m.t.Fatalf("%s %s: %s", name, args, text)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		m.t.Fatalf("%s: not JSON: %s", name, text)
	}
	return doc
}

// withToken adds "confirm_token" to a call's arguments.
func withToken(args, token string) string {
	return strings.TrimSuffix(args, "}") + fmt.Sprintf(`,"confirm_token":%q}`, token)
}

// TestMCPChangesPreviewThenConfirm guards the two-step changes: a change's
// first call answers a preview (the command line, what is held now and what
// would change, a token) and changes nothing; the second call with the token
// makes it; a token is refused when reused, for other arguments, past its
// five minutes, or when not one this process issued; a command that only
// reads runs at once; a flag that would reach this computer or the
// connection is refused; a destination a masked key may not choose is
// answered with the server's refusal; and standard error holds no value and
// no token.
func TestMCPChangesPreviewThenConfirm(t *testing.T) {
	r := changeRig(t)
	var skew atomic.Int64
	m := startMCPAt(t, r.env, func() time.Time { return fixedNow.Add(time.Duration(skew.Load())) })

	tools := m.request("tools/list", "")["tools"].([]any)
	hints := map[string]map[string]any{}
	for _, tl := range tools {
		tm := tl.(map[string]any)
		hints[tm["name"].(string)] = tm["annotations"].(map[string]any)
	}
	if h := hints["manage_settings"]; h["readOnlyHint"] != false || h["destructiveHint"] != true || h["idempotentHint"] != true {
		t.Errorf("manage_settings hints: %v", h)
	}
	if h := hints["manage_profiles"]; h["readOnlyHint"] != false || h["destructiveHint"] != false {
		t.Errorf("manage_profiles hints: %v", h)
	}
	if h := hints["verify_audit"]; h["readOnlyHint"] != true {
		t.Errorf("verify_audit hints: %v", h)
	}

	// A setting: the preview names the value before and after and changes
	// nothing; the token makes the change, once.
	set := `{"action":"setting set","args":["test.retention","30d"],"flags":{"tenant":"lab1"}}`
	p := m.toolDoc("manage_settings", set)
	token, _ := p["confirmToken"].(string)
	if p["preview"] != true || token == "" || p["commandLine"] != "nopacs setting set --tenant=lab1 -- test.retention 30d" {
		t.Fatalf("setting preview: %v", p)
	}
	if f := p["fields"].([]any)[0].(map[string]any); f["before"] != "365d" || f["after"] != "30d" {
		t.Errorf("setting fields: %v", f)
	}
	if got := m.toolDoc("manage_settings", `{"action":"setting get","args":["test.retention"],"flags":{"tenant":"lab1"}}`); !strings.Contains(fmt.Sprint(got["answer"]), "365d") {
		t.Errorf("the preview changed the setting: %v", got)
	}
	done := m.toolDoc("manage_settings", withToken(set, token))
	if done["done"] != true || !strings.Contains(fmt.Sprint(done["answer"]), "30d") {
		t.Errorf("setting confirmed: %v", done)
	}
	if text, isErr := m.tool("manage_settings", withToken(set, token)); !isErr || !strings.Contains(text, "already used") {
		t.Errorf("a reused token: %v %s", isErr, text)
	}
	// Other arguments, an expired token and a made-up one are refused.
	token = m.toolDoc("manage_settings", set)["confirmToken"].(string)
	other := `{"action":"setting set","args":["test.retention","31d"],"flags":{"tenant":"lab1"}}`
	if text, isErr := m.tool("manage_settings", withToken(other, token)); !isErr || !strings.HasPrefix(text, "INVALID_ARGUMENT: ") || !strings.Contains(text, "another change") {
		t.Errorf("a token for other arguments: %v %s", isErr, text)
	}
	skew.Store(int64(6 * time.Minute))
	if text, isErr := m.tool("manage_settings", withToken(set, token)); !isErr || !strings.Contains(text, "expired") {
		t.Errorf("an expired token: %v %s", isErr, text)
	}
	if text, isErr := m.tool("manage_settings", withToken(set, "bm90LWEtdG9rZW4")); !isErr || !strings.Contains(text, "not one this server issued") {
		t.Errorf("a made-up token: %v %s", isErr, text)
	}

	// A storage test reads only: it runs at once.
	if got := m.toolDoc("manage_storages", `{"action":"storage test","args":["lab1","main"]}`); got["preview"] != nil || !strings.Contains(fmt.Sprint(got["answer"]), "passed:true") {
		t.Errorf("storage test: %v", got)
	}

	// A receiver: the preview shows the quiet period held now.
	quiet := `{"action":"receiver update","args":["lab1","scanner1"],"flags":{"quiet-period":"2m"}}`
	p = m.toolDoc("manage_receivers", quiet)
	if f := p["fields"].([]any)[0].(map[string]any); f["field"] != "quiet-period" || f["before"] != "60s" || f["after"] != "2m" || p["current"] == nil {
		t.Errorf("receiver preview: %v", p)
	}
	if done := m.toolDoc("manage_receivers", withToken(quiet, p["confirmToken"].(string))); done["done"] != true || !strings.Contains(fmt.Sprint(done["answer"]), "quietPeriod:120s") {
		t.Errorf("receiver confirmed: %v", done)
	}

	// Forwarding chooses where data goes: the server refuses the masked key.
	fwd := `{"action":"receiver update","args":["lab1","scanner1"],"flags":{"forward-to":["pacs1"]}}`
	p = m.toolDoc("manage_receivers", fwd)
	if text, isErr := m.tool("manage_receivers", withToken(fwd, p["confirmToken"].(string))); !isErr ||
		!strings.HasPrefix(text, "PERMISSION_DENIED: receiver update: ") || !strings.Contains(text, "a masked key may not choose where archived data goes") {
		t.Errorf("a forward by a masked key: %v %s", isErr, text)
	}

	// A retention rule, and a quarantine decision.
	rule := `{"action":"retention rule create","args":["lab1","seven-years"],"flags":{"keep-at-least":"7y","action":"review"}}`
	p = m.toolDoc("manage_retention", rule)
	if done := m.toolDoc("manage_retention", withToken(rule, p["confirmToken"].(string))); done["done"] != true || !strings.Contains(fmt.Sprint(done["answer"]), "seven-years") {
		t.Errorf("retention rule confirmed: %v", done)
	}
	release := `{"action":"quarantine release","args":["lab1","q-0001"],"flags":{"reason":"checked by hand"}}`
	p = m.toolDoc("manage_quarantine", release)
	if p["current"] == nil {
		t.Errorf("quarantine preview shows no current state: %v", p)
	}
	if done := m.toolDoc("manage_quarantine", withToken(release, p["confirmToken"].(string))); done["done"] != true || !strings.Contains(fmt.Sprint(done["answer"]), "RELEASED") {
		t.Errorf("quarantine release confirmed: %v", done)
	}

	// What a tool never takes.
	for _, c := range []struct{ tool, args, want string }{
		{"manage_storages", `{"action":"storage delete","args":["lab1","main"],"flags":{"yes":true}}`, "--yes is not taken through the assistant"},
		{"manage_jobs", `{"action":"job import","args":["lab1","scanner1"],"flags":{"map-csv":"/etc/passwd"}}`, "it reads a file of this computer"},
		{"manage_settings", `{"action":"setting set","args":["a","b"],"flags":{"server":"https://x"}}`, "the tools use the key this server was started with"},
		{"manage_settings", `{"action":"storage create","args":["lab1","x"]}`, "is not an action of manage_settings"},
		{"manage_settings", `{"action":"setting set","args":["a","b"],"flags":{"nope":"1"}}`, `has no flag "nope"`},
		{"manage_routes", `{"action":"route create","args":["lab1","scanner1"]}`, `give it in the "document" argument`},
	} {
		if text, isErr := m.tool(c.tool, c.args); !isErr || !strings.Contains(text, c.want) {
			t.Errorf("%s %s: %v %s; want %s", c.tool, c.args, isErr, text, c.want)
		}
	}
	if text, isErr := m.tool("manage_receivers", `{"action":"receiver update","args":["lab1","scanner1"],"flags":{"map-file":"x","quiet-period":true}}`); !isErr || !strings.Contains(text, "takes a value") {
		t.Errorf("a switch value for a flag that takes one: %v %s", isErr, text)
	}
	if text, _ := m.tool("command_help", `{"command":"receiver update"}`); !strings.Contains(text, "quiet-period") || !strings.Contains(text, "manage_receivers") {
		t.Errorf("command_help: %s", text)
	}

	if code := m.close(); code != 0 {
		t.Errorf("exit %d; stderr:\n%s", code, m.stderr.String())
	}
	logs := m.stderr.String()
	if !strings.Contains(logs, "tools/call manage_settings: done") || !strings.Contains(logs, "tools/call manage_receivers: tool error") {
		t.Errorf("stderr lacks a request line:\n%s", logs)
	}
	for _, value := range []string{"30d", "pacs1", "seven-years", "checked by hand", token} {
		if strings.Contains(logs, value) {
			t.Errorf("stderr holds %q:\n%s", value, logs)
		}
	}
}

// TestMCPChangesActExactlyAsShown guards that a change acts on what its
// preview showed and that the command line shown is the one run: a delete
// is confirmed with the server's own token from the preview (one call to
// the server, no fresh preview behind the person's back); a switch
// without --confirm answers the server's preview and no token of this
// program, and its --confirm step shows the server's preview again; a
// disposal is offered by no tool; the
// command line shown puts the flags first and the arguments after "--"; and
// a control character in an argument or a value is refused.
func TestMCPChangesActExactlyAsShown(t *testing.T) {
	r := changeRig(t)
	m := startMCP(t, r.env)

	del := `{"action":"correction delete","args":["lab1","pat-01"],"flags":{"reason":"consent withdrawn"}}`
	p := m.toolDoc("manage_corrections", del)
	line, _ := p["commandLine"].(string)
	// The fake's token is the target written out; the command line run
	// carries the one the preview answered, and no --yes, under which the
	// command would preview again on its own.
	if line != "nopacs correction delete '--reason=consent withdrawn' --confirm=fake.pat-01/// -- lab1 pat-01" || p["serverPreview"] == nil {
		t.Errorf("delete preview: %v", p)
	}
	if done := m.toolDoc("manage_corrections", withToken(del, p["confirmToken"].(string))); done["done"] != true || done["commandLine"] != line {
		t.Errorf("delete confirmed: %v; shown %q", done, line)
	}
	// The token passed is the one sent: a stale one is the server's
	// refusal, never a fresh preview acted on.
	if res := r.run("correction", "delete", "lab1", "pat-01", "--reason", "r", "--confirm", "stale"); res.code != 5 || !strings.Contains(res.stderr, "the target changed since the preview that gave this token; run it again") {
		t.Errorf("a stale token: exit %d, %s", res.code, res.stderr)
	}

	// A switch's two steps are the server's own: without --confirm the
	// call answers the server's preview and its token, and no token of
	// this program; the --confirm step shows the server's preview again.
	r.fake.CreateStorage("lab1", &v1.Storage{Name: "copy", ReplicaOf: "main", Type: &v1.Storage_Directory{Directory: &v1.DirectoryStorage{Root: "slow", Path: "mri"}}})
	sw := `{"action":"replica switch","args":["lab1","main","copy"]}`
	first := m.toolDoc("manage_storages", sw)
	if first["confirmToken"] != nil || first["preview"] != nil || !strings.Contains(fmt.Sprint(first["answer"]), "sw.main.copy.0") || first["next"] == nil {
		t.Errorf("a switch without --confirm: %v", first)
	}
	confirmed := `{"action":"replica switch","args":["lab1","main","copy"],"flags":{"confirm":"sw.main.copy.0"}}`
	p = m.toolDoc("manage_storages", confirmed)
	if !strings.Contains(fmt.Sprint(p["serverPreview"]), "sw.main.copy.0") || p["confirmToken"] == nil ||
		p["commandLine"] != "nopacs replica switch --confirm=sw.main.copy.0 -- lab1 main copy" {
		t.Errorf("a switch's --confirm step: %v", p)
	}
	if done := m.toolDoc("manage_storages", withToken(confirmed, p["confirmToken"].(string))); done["done"] != true {
		t.Errorf("switch confirmed: %v", done)
	}
	// A disposal deletes in bulk, which the server refuses to a masked key:
	// no tool offers it.
	if text, isErr := m.tool("manage_retention", `{"action":"retention dispose","args":["lab1"],"flags":{"rule":"seven","reason":"period over"}}`); !isErr ||
		!strings.Contains(text, "is not an action of manage_retention") {
		t.Errorf("a disposal through the assistant: %v %s", isErr, text)
	}
	if text, _ := m.tool("command_help", `{"command":"retention dispose"}`); !strings.Contains(text, "acts in bulk") {
		t.Errorf("command_help of a disposal: %s", text)
	}

	for _, args := range []string{
		`{"action":"setting set","args":["a","b\nnopacs key revoke x"]}`,
		`{"action":"setting set","args":["a","b"],"flags":{"tenant":"lab1\u001b[2J"}}`,
	} {
		if text, isErr := m.tool("manage_settings", args); !isErr || !strings.Contains(text, "control character") {
			t.Errorf("%s: %v %s", args, isErr, text)
		}
	}
	if code := m.close(); code != 0 {
		t.Errorf("exit %d", code)
	}
}

// TestMCPToolsRunAtOnce guards calls that run at the same time: many
// previews and reads sent before any answer each get their own answer, with
// no race on the command tree (run with -race).
func TestMCPToolsRunAtOnce(t *testing.T) {
	r := changeRig(t)
	m := startMCP(t, r.env)
	meta := `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`
	calls := []string{
		`"name":"manage_receivers","arguments":{"action":"receiver update","args":["lab1","scanner1"],"flags":{"quiet-period":"2m"}}`,
		`"name":"manage_settings","arguments":{"action":"setting get","args":["test.retention"],"flags":{"tenant":"lab1"}}`,
		`"name":"command_help","arguments":{"command":"receiver create"}`,
		`"name":"manage_storages","arguments":{"action":"storage test","args":["lab1","main"]}`,
		`"name":"manage_quarantine","arguments":{"action":"quarantine reject","args":["lab1","q-0001"],"flags":{"reason":"r"}}`,
		`"name":"command_help","arguments":{"command":"profile create"}`,
		`"name":"manage_settings","arguments":{"action":"setting set","args":["test.retention","9d"],"flags":{"tenant":"lab1"}}`,
		`"name":"manage_receivers","arguments":{"action":"receiver update","args":["lab1","scanner1"],"flags":{"enabled":false}}`,
	}
	for i, c := range calls {
		line := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{%s,%s}}`, 100+i, meta, c)
		if _, err := io.WriteString(m.in, line+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[float64]bool{}
	for range calls {
		if !m.out.Scan() {
			t.Fatalf("an answer is missing; stderr:\n%s", m.stderr.String())
		}
		var res map[string]any
		if err := json.Unmarshal(m.out.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		id, _ := res["id"].(float64)
		result, _ := res["result"].(map[string]any)
		if seen[id] || result == nil || result["isError"] != false {
			t.Errorf("answer %v: %v", id, res)
		}
		seen[id] = true
	}
	if code := m.close(); code != 0 {
		t.Errorf("exit %d", code)
	}
}
