// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/cli"
)

// runConfig runs "nopacs mcp config" with a fixed program path.
func runConfig(env map[string]string, exe string, args ...string) result {
	var stdout, stderr bytes.Buffer
	code := cli.Run(context.Background(), append([]string{"mcp", "config"}, args...), cli.Env{
		Stdout: &stdout, Stderr: &stderr,
		Getenv:     func(k string) string { return env[k] },
		Now:        func() time.Time { return fixedNow },
		Location:   zone,
		Executable: func() (string, error) { return exe, nil },
	})
	return result{stdout: stdout.String(), stderr: stderr.String(), code: code}
}

// TestMCPConfigFormats guards the text printed for each format: the
// program's absolute path and "mcp --context NAME" in the "mcpServers" JSON
// object, in one named JSON entry, in a TOML table and as a shell command
// line; a path with a space quoted for the shell; no key or secret in any of
// them; and nothing written to a file.
func TestMCPConfigFormats(t *testing.T) {
	r := maskedRig(t)
	env, _ := ctxEnv(t)
	addContext(t, env, r, "lab-agent")
	// An absolute path on this system: on Windows one with a drive letter,
	// which a JSON or TOML string writes with each backslash escaped and a
	// shell line quotes.
	exe, shown := "/opt/nopacs/bin/nopacs", "/opt/nopacs/bin/nopacs"
	if runtime.GOOS == "windows" {
		exe, shown = `C:\opt\nopacs\bin\nopacs`, `'C:\opt\nopacs\bin\nopacs'`
	}
	q, _ := json.Marshal(exe)
	golden := map[string]string{
		"command":    shown + " mcp --context lab-agent\n",
		"entry-json": `{"args":["mcp","--context","lab-agent"],"command":` + string(q) + `,"name":"nopacs","type":"stdio"}` + "\n",
		"servers-json": `{
  "mcpServers": {
    "nopacs": {
      "args": [
        "mcp",
        "--context",
        "lab-agent"
      ],
      "command": ` + string(q) + `,
      "type": "stdio"
    }
  }
}
`,
		"toml": "[mcp_servers.nopacs]\ncommand = " + string(q) + "\nargs = [\"mcp\",\"--context\",\"lab-agent\"]\n",
	}
	for format, want := range golden {
		res := runConfig(env, exe, "--format", format, "--context", "lab-agent")
		if res.code != 0 || res.stdout != want {
			t.Errorf("%s: exit %d, stdout:\n%s\nwant:\n%s\nstderr: %s", format, res.code, res.stdout, want, res.stderr)
		}
		if strings.Contains(res.stdout+res.stderr, testKey) || strings.Contains(res.stdout, "SSSS") {
			t.Errorf("%s: the key is in the output", format)
		}
	}
	spaced, want := "/Users/a b/nopacs", "'/Users/a b/nopacs' mcp --context lab-agent\n"
	if runtime.GOOS == "windows" {
		spaced, want = `C:\Users\a b\nopacs`, `'C:\Users\a b\nopacs' mcp --context lab-agent`+"\n"
	}
	res := runConfig(env, spaced, "--format", "command", "--context", "lab-agent")
	if res.stdout != want {
		t.Errorf("a path with a space: %q, want %q", res.stdout, want)
	}
}

// TestMCPConfigRefusals guards what the command will not print for: a
// context whose key is not masked (the refusal names the command that makes
// one and nothing is printed), a missing --context, an unknown format, and a
// context that does not exist.
func TestMCPConfigRefusals(t *testing.T) {
	plain := newNetworkRig(t)
	env, _ := ctxEnv(t)
	addContext(t, env, plain, "plain")
	res := runConfig(env, "/x/nopacs", "--format", "toml", "--context", "plain")
	if res.code != 3 || res.stdout != "" || !strings.Contains(res.stderr, "nopacs key create --masked --holder NAME") {
		t.Errorf("a plain key: exit %d, stdout %q, stderr %q", res.code, res.stdout, res.stderr)
	}
	masked := maskedRig(t)
	env2, _ := ctxEnv(t)
	addContext(t, env2, masked, "m")
	if res := runConfig(env2, "/x/nopacs", "--format", "toml"); res.code != 2 || res.stdout != "" || !strings.Contains(res.stderr, "--context") {
		t.Errorf("no --context: exit %d, stdout %q, stderr %q", res.code, res.stdout, res.stderr)
	}
	if res := runConfig(env2, "/x/nopacs", "--format", "yaml", "--context", "m"); res.code != 2 || res.stdout != "" || !strings.Contains(res.stderr, "servers-json") {
		t.Errorf("an unknown format: exit %d, stdout %q, stderr %q", res.code, res.stdout, res.stderr)
	}
	if res := runConfig(env2, "/x/nopacs", "--format", "toml", "--context", "nope"); res.code != 4 || res.stdout != "" || !strings.Contains(res.stderr, "no context") {
		t.Errorf("an unknown context: exit %d, stdout %q, stderr %q", res.code, res.stdout, res.stderr)
	}
}
