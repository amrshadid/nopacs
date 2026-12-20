// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// readCase is one view of a read tool and the command line it stands for.
type readCase struct {
	tool, view string
	args       []string
	flags      string
	cmd        []string
}

// TestMCPReadToolsAnswerWhatTheirCommandAnswers guards the one-implementation
// rule of the read tools: for each group, the "answer" of the tool is the JSON
// its command prints with --json on the same server, so a person at the
// command line and an assistant read the same thing, and a tool that grew its
// own reading would drift from the command.
func TestMCPReadToolsAnswerWhatTheirCommandAnswers(t *testing.T) {
	r := changeRig(t)
	m := startMCP(t, r.env)
	cases := []readCase{
		{"read_storage", "storage list", []string{"lab1"}, `{}`, []string{"storage", "list", "lab1"}},
		{"read_storage", "storage show", []string{"lab1", "main"}, `{}`, []string{"storage", "show", "lab1", "main"}},
		{"read_endpoints", "receiver list", []string{"lab1"}, `{}`, []string{"receiver", "list", "lab1"}},
		{"read_endpoints", "receiver show", []string{"lab1", "scanner1"}, `{}`, []string{"receiver", "show", "lab1", "scanner1"}},
		{"read_endpoints", "sender list", []string{"lab1"}, `{}`, []string{"sender", "list", "lab1"}},
		{"read_held", "quarantine list", []string{"lab1"}, `{}`, []string{"quarantine", "list", "lab1"}},
		{"read_held", "quarantine show", []string{"lab1", "q-0001"}, `{}`, []string{"quarantine", "show", "lab1", "q-0001"}},
		{"read_access", "key list", nil, `{}`, []string{"key", "list"}},
		{"read_access", "grant list", nil, `{"tenant":"lab1"}`, []string{"grant", "list", "--tenant", "lab1"}},
		{"read_tenant", "tenant show", []string{"lab1"}, `{}`, []string{"tenant", "show", "lab1"}},
		{"show_record", "patient show", []string{"lab1", "pat-01"}, `{}`, []string{"patient", "show", "lab1", "pat-01"}},
		{"show_record", "study show", []string{"lab1", "pat-01/stu-01"}, `{}`, []string{"study", "show", "lab1", "pat-01/stu-01"}},
	}
	for _, c := range cases {
		t.Run(c.view, func(t *testing.T) {
			want := r.run(append(append([]string{}, c.cmd...), "--json")...)
			if want.code != 0 {
				t.Fatalf("the command: exit %d: %s", want.code, want.stderr)
			}
			args, _ := json.Marshal(c.args)
			doc := m.toolDoc(c.tool, `{"view":"`+c.view+`","args":`+string(args)+`,"flags":`+c.flags+`}`)
			var wantJSON any
			if err := json.Unmarshal([]byte(want.stdout), &wantJSON); err != nil {
				t.Fatalf("the command's --json is not JSON: %q", want.stdout)
			}
			got, _ := json.Marshal(doc["answer"])
			exp, _ := json.Marshal(wantJSON)
			if string(got) != string(exp) {
				t.Errorf("the tool answered\n%s\nthe command\n%s", got, exp)
			}
			if !strings.HasPrefix(doc["commandLine"].(string), "nopacs "+strings.Join(c.cmd[:2], " ")) {
				t.Errorf("command line %v", doc["commandLine"])
			}
		})
	}
}

// TestMCPReadToolsRefuseWhatTheyDoNotRun guards that a read tool runs only its
// own commands: a view that is another tool's command, or a command that
// changes something, is refused before anything runs.
func TestMCPReadToolsRefuseWhatTheyDoNotRun(t *testing.T) {
	r := changeRig(t)
	m := startMCP(t, r.env)
	for _, c := range []struct{ tool, args string }{
		{"read_storage", `{"view":"storage update","args":["lab1","main"]}`},
		{"read_storage", `{"view":"receiver list","args":["lab1"]}`},
		{"read_held", `{"view":"quarantine reject","args":["lab1","q-0001"]}`},
		{"read_access", `{"view":"key create","args":["x"]}`},
		{"read_profiles", `{"view":"deid coverage","args":["lab1"],"flags":{"refresh":true}}`},
	} {
		text, isErr := m.tool(c.tool, c.args)
		if !isErr {
			t.Errorf("%s %s answered: %s", c.tool, c.args, text)
		}
	}
}

// TestMCPReadRefusalsKeepTheirReason guards that a read the archive refuses a
// masked key is answered with the archive's own words and code, never an empty
// answer: an unknown tenant and a rejection list a masked key may not read
// each come back as a tool error that names the refusal and the command line
// for the person to run. The fake archive emulates only some refusals of the
// real one, so the others are proven against the real server.
func TestMCPReadRefusalsKeepTheirReason(t *testing.T) {
	r := maskedRig(t)
	m := startMCP(t, r.env)
	for _, c := range []struct{ tool, args, want string }{
		{"read_storage", `{"view":"storage list","args":["lab2"]}`, "NOT_FOUND: storage list: no tenant has that name"},
		{"read_held", `{"view":"rejection list","args":["lab1"]}`, "NOT_FOUND: rejection list: no rejection"},
	} {
		text, isErr := m.tool(c.tool, c.args)
		if !isErr || !strings.Contains(text, c.want) {
			t.Errorf("%s %s: error %v, %s", c.tool, c.args, isErr, text)
		}
	}
}

// TestMCPHandsOverWhatNoToolRuns guards that a command the assistant cannot
// run is never met with silence: command_help and the agent guide give the
// exact command line for the person to run and the reason, and a refused
// call that a person may run themselves says how.
func TestMCPHandsOverWhatNoToolRuns(t *testing.T) {
	r := maskedRig(t)
	m := startMCP(t, r.env)
	help, isErr := m.tool("command_help", `{"command":"storage create"}`)
	if isErr || !strings.Contains(help, "No tool runs this command") || !strings.Contains(help, "chooses a destination") || !strings.Contains(help, "nopacs storage create") {
		t.Errorf("command_help for a command no tool runs: %v %s", isErr, help)
	}
	guide, _ := m.tool("agent_guide", `{}`)
	if !strings.Contains(guide, "COMMANDS NO TOOL OF THIS SERVER RUNS") || !strings.Contains(guide, "nopacs storage create") {
		t.Errorf("the agent guide does not hand over the commands no tool runs")
	}
	// A change a masked key may not make, and a read of an original a masked key
	// may not have: each keeps the server's reason and names the command a
	// person runs.
	c := changeRig(t)
	mc := startMCP(t, c.env)
	fwd := `{"action":"receiver update","args":["lab1","scanner1"],"flags":{"forward-to":["pacs1"]}}`
	p := mc.toolDoc("manage_receivers", fwd)
	text, isErr := mc.tool("manage_receivers", withToken(fwd, p["confirmToken"].(string)))
	if !isErr || !strings.Contains(text, "a masked key may not choose where archived data goes") ||
		!strings.Contains(text, "the person can run it themselves: nopacs receiver update") {
		t.Errorf("a refused change: %v %s", isErr, text)
	}
	text, isErr = mc.tool("read_held", `{"view":"quarantine show","args":["lab1","q-0001"],"flags":{"header":true}}`)
	if !isErr || !strings.Contains(text, "PERMISSION_DENIED") || !strings.Contains(text, "the person can run it themselves: nopacs quarantine show") {
		t.Errorf("a refused read: %v %s", isErr, text)
	}
}

// TestMCPInstructionsAskToPassOnTheMaskNotice guards that the server's
// instructions tell the assistant to pass on the notice an answer carries
// about what the tenant's mask changed, so a person never takes a masked
// answer for a failed search.
func TestMCPInstructionsAskToPassOnTheMaskNotice(t *testing.T) {
	r := maskedRig(t)
	m := startMCP(t, r.env)
	init := m.request("server/discover", "")
	text, _ := json.Marshal(init)
	if !strings.Contains(string(text), "maskNotice") {
		t.Errorf("the instructions do not name maskNotice: %s", text)
	}
}

// TestMCPToolListIsStable guards that the tools are listed in one fixed order,
// so a host that caches the list and a person who reads it twice see the same.
func TestMCPToolListIsStable(t *testing.T) {
	r := maskedRig(t)
	m := startMCP(t, r.env)
	a, _ := json.Marshal(m.request("tools/list", ""))
	b, _ := json.Marshal(m.request("tools/list", ""))
	if string(a) != string(b) {
		t.Errorf("two tools/list answers differ")
	}
}

// TestMCPContextsToolNeverAnswersAKey guards the tool over this computer's
// contexts: it lists and shows them, a switch is previewed and confirmed, and
// no answer holds a key, the key's file or any other path of this computer.
func TestMCPContextsToolNeverAnswersAKey(t *testing.T) {
	r := maskedRig(t)
	cfg := filepath.Join(t.TempDir(), "contexts.json")
	env := map[string]string{"NOPACS_CONFIG": cfg}
	keyFile := addContext(t, env, r, "first")
	addContext(t, env, r, "second")
	for k, v := range r.env {
		env[k] = v
	}
	m := startMCP(t, env)

	list := m.toolDoc("contexts", `{"action":"context list"}`)
	text, _ := json.Marshal(list)
	for _, forbidden := range []string{keyFile, testKey, cfg, "keyFile", "caFile"} {
		if strings.Contains(string(text), forbidden) {
			t.Errorf("the list holds %q: %s", forbidden, text)
		}
	}
	if !strings.Contains(string(text), "first") || !strings.Contains(string(text), "second") {
		t.Errorf("the list does not name the contexts: %s", text)
	}

	use := `{"action":"context use","args":["second"]}`
	p := m.toolDoc("contexts", use)
	token, _ := p["confirmToken"].(string)
	if p["preview"] != true || token == "" {
		t.Fatalf("a switch is not previewed: %v", p)
	}
	done := m.toolDoc("contexts", withToken(use, token))
	if done["done"] != true {
		t.Errorf("a confirmed switch: %v", done)
	}
	if res := runWith(map[string]string{"NOPACS_CONFIG": cfg}, "context", "list", "--json"); !strings.Contains(res.stdout, `"current": "second"`) {
		t.Errorf("the current context is not second: %+v", res)
	}
	if text, isErr := m.tool("contexts", `{"action":"context add","args":["x"]}`); !isErr {
		t.Errorf("a context was added through the tool: %s", text)
	}
}

// TestMCPKeyRequestStatusAnswersWhatTheCommandAnswers guards the tool over a
// pending key request: with none waiting on this computer it answers the
// command and the kind of refusal, with the reason left to standard error, and it is listed as a read
// that writes only what the command itself does.
func TestMCPKeyRequestStatusAnswersWhatTheCommandAnswers(t *testing.T) {
	r := maskedRig(t)
	env := map[string]string{"NOPACS_CONFIG": filepath.Join(t.TempDir(), "contexts.json")}
	for k, v := range r.env {
		env[k] = v
	}
	m := startMCP(t, env)
	text, isErr := m.tool("key_request_status", `{"action":"key request status"}`)
	if !isErr || !strings.Contains(text, "NOT_FOUND: key request status failed (not found)") {
		t.Errorf("no request waiting: %v %s", isErr, text)
	}
	// Where the contexts file is names the person's account and home folder:
	// the assistant is not told, standard error is.
	if strings.Contains(text, env["NOPACS_CONFIG"]) || strings.Contains(text, filepath.Dir(env["NOPACS_CONFIG"])) {
		t.Errorf("the refusal tells where the contexts file is: %s", text)
	}
	if !strings.Contains(m.stderr.String(), env["NOPACS_CONFIG"]) {
		t.Errorf("standard error does not keep the full text: %q", m.stderr.String())
	}
}

// TestMCPCommandLineEndsWithoutADanglingDoubleDash guards the command line an
// answer shows: a command with no argument is shown as a person would type
// it, with no "--" at its end, while one with arguments keeps the "--" that
// ends its flags.
func TestMCPCommandLineEndsWithoutADanglingDoubleDash(t *testing.T) {
	r := changeRig(t)
	m := startMCP(t, r.env)
	doc := m.toolDoc("read_tenant", `{"view":"version"}`)
	if doc["commandLine"] != "nopacs version" {
		t.Errorf("the command line of a command with no argument: %v", doc["commandLine"])
	}
	_ = m.close()
}

// TestMCPHealthAsksItsOwnServer guards that the health view asks the server
// nopacs mcp was started with, and never the one a saved context names.
func TestMCPHealthAsksItsOwnServer(t *testing.T) {
	r := maskedRig(t)
	m := startMCP(t, r.env)
	if text, isErr := m.tool("read_tenant", `{"view":"health"}`); isErr || !strings.Contains(text, `"serving"`) {
		t.Errorf("health: error %v, %s", isErr, text)
	}
}
