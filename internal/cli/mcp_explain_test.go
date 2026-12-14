// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/mcp"
)

// listedTools builds every tool of the server over the command tree, as the
// server does, without a client: the descriptions and schemas need none.
func listedTools(t *testing.T) (*mcpTools, []mcp.Tool) {
	t.Helper()
	tools := &mcpTools{root: Command(Env{})}
	return tools, tools.list()
}

// selfDescribed are the tools whose own description, written with their code,
// says what they need and what comes next, so the table adds nothing to them.
var selfDescribed = []string{toolDicomdirTree, toolUploadSelection, toolUploadFiles, toolDownloadData}

// mentions reports whether text names the tool by its whole name.
func mentions(text, tool string) bool {
	return regexp.MustCompile(`(^|[^a-z_])` + regexp.QuoteMeta(tool) + `([^a-z_]|$)`).MatchString(text)
}

// TestMCPToolsExplainThemselves guards the description of every tool: it
// names the command of the command line it matches (or says it has none and
// why) and at least one other tool that exists to call next or first, the
// table of notes names no tool that does not exist, and every tool has a note
// or describes itself. A renamed tool fails here, not in a model's context.
func TestMCPToolsExplainThemselves(t *testing.T) {
	_, tools := listedTools(t)
	names := map[string]bool{}
	for _, tool := range tools {
		names[tool.Name] = true
	}
	for _, tool := range tools {
		d := tool.Description
		if !strings.Contains(d, "nopacs ") && !strings.Contains(d, "Command line: none (") {
			t.Errorf("%s: the description names no command of the command line", tool.Name)
		}
		linked := false
		for other := range names {
			if other != tool.Name && mentions(d, other) {
				linked = true
			}
		}
		if !linked {
			t.Errorf("%s: the description names no other tool to call before or after", tool.Name)
		}
		if _, noted := mcpToolNotes[tool.Name]; !noted && !slices.Contains(selfDescribed, tool.Name) {
			t.Errorf("%s: no note in mcpToolNotes and not self-described", tool.Name)
		}
		if n, noted := mcpToolNotes[tool.Name]; noted && (n.when == "" || (n.command == "") == (n.none == "")) {
			t.Errorf("%s: its note needs a use and exactly one of a command or why it has none", tool.Name)
		}
	}
	for name, n := range mcpToolNotes {
		if !names[name] {
			t.Errorf("mcpToolNotes names %q, which is not a tool", name)
		}
		for _, other := range append([]string{n.first}, n.next...) {
			if other != "" && !names[other] {
				t.Errorf("%s: its note names %q, which is not a tool", name, other)
			}
		}
	}
	for name := range mcpOutputs {
		if !names[name] {
			t.Errorf("mcpOutputs names %q, which is not a tool", name)
		}
	}
	for _, tool := range tools {
		if len(tool.OutputSchema) > 0 && !json.Valid(tool.OutputSchema) {
			t.Errorf("%s: its output schema is not JSON", tool.Name)
		}
	}
}

// TestMCPFlowsNameOnlyToolsThatExist guards the task flows, the one table the
// instructions, the agent resource and the prompts are made from: every step
// names a tool that exists, each flow's first line is in the instructions, its
// whole is in the agent resource, and its prompt carries it whole; the
// prompts list holds each flow once beside the older prompts.
func TestMCPFlowsNameOnlyToolsThatExist(t *testing.T) {
	tools, list := listedTools(t)
	names := map[string]bool{}
	for _, tool := range list {
		names[tool.Name] = true
	}
	prompts := map[string]mcp.Prompt{}
	for _, p := range mcpPrompts() {
		if _, dup := prompts[p.Name]; dup {
			t.Errorf("prompt %s is listed twice", p.Name)
		}
		prompts[p.Name] = p
	}
	guide, err := tools.read(context.Background(), mcpGuideURI)
	if err != nil {
		t.Fatal(err)
	}
	instructions := mcpInstructions()
	if len(mcpFlows) < 4 {
		t.Fatalf("%d flows; want find, take, bring in, see what happened", len(mcpFlows))
	}
	for _, f := range mcpFlows {
		if len(f.steps) == 0 {
			t.Errorf("flow %s has no step", f.name)
		}
		for i, s := range f.steps {
			if !names[s.tool] {
				t.Errorf("flow %s step %d names %q, which is not a tool", f.name, i+1, s.tool)
			}
		}
		if !strings.Contains(instructions, flowLine(f)) {
			t.Errorf("flow %s: its first line is not in the instructions", f.name)
		}
		if !strings.Contains(guide.Text, flowText(f)) {
			t.Errorf("flow %s: its whole is not in the agent resource", f.name)
		}
		p, ok := prompts[f.name]
		if !ok || !strings.Contains(p.Text, flowText(f)) || p.Description != f.goal {
			t.Errorf("flow %s: no prompt of its name carries it whole", f.name)
		}
	}
	if want := len(mcpFlows) + 2; len(prompts) != want {
		t.Errorf("%d prompts, want %d (the flows, tour and explain_masking)", len(prompts), want)
	}
}
