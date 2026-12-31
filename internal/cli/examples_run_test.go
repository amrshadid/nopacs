// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/cli"
)

// TestEveryExampleRuns guards the examples in each command's help by running
// them, against a small server (the fake) with tenant lab1 seeded and the
// files the examples name written into a scratch directory: none may be
// refused as a bad request. TestEveryExampleParses proves an example names
// real flags; this proves their values are ones the command accepts, as a
// search example once was not.
func TestEveryExampleRuns(t *testing.T) {
	var lines [][]string
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		text := strings.ReplaceAll(c.Example, "\\\n", " ")
		for _, line := range strings.Split(text, "\n") {
			if words := exampleWords(line); len(words) > 0 && runnableExample(words) {
				lines = append(lines, words)
			}
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(cli.Command(cli.Env{}))
	for _, words := range lines {
		r := newArchiveRig(t)
		if len(words) > 2 && words[1] == "backup" && words[2] == "bucket" {
			// Its examples change one thing of the bucket that is set.
			r.env["BACKUP_S3_SECRET"] = "example-secret"
			r.must("backup", "bucket", "set", "--endpoint", "https://s3.example.org", "--region", "eu-central-1", "--bucket", "held",
				"--access-key-id", "AKIAHELD", "--credential-env", "BACKUP_S3_SECRET")
		}
		dir := t.TempDir()
		for _, name := range []string{"research.json", "rules.json", "patients.csv", "doc.json", "template.json"} {
			_ = os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600)
		}
		_ = os.WriteFile(filepath.Join(dir, "no-localizers.json"), []byte(discardRules), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "labels.csv"), []byte("study_instance_uid,patient_label,study_label\n1.2.3,P-001,V1\n"), 0o600)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		args := append([]string{}, words[1:]...)
		res := runExample(ctx, r.env, dir, args...)
		cancel()
		if res.code == 2 && !needsTheMachine(res.stderr+res.stdout) {
			t.Errorf("%s: refused as a bad request: %s", strings.Join(words, " "), res.stderr)
		}
	}
}

// runCtx runs the command line with a context, from a directory.
func runExample(ctx context.Context, env map[string]string, dir string, args ...string) result {
	old, _ := os.Getwd()
	_ = os.Chdir(dir)
	defer func() { _ = os.Chdir(old) }()
	var stdout, stderr strings.Builder
	code := cli.Run(ctx, args, cli.Env{
		Stdout: &stdout, Stderr: &stderr, Getenv: func(k string) string { return env[k] },
		Now: func() time.Time { return fixedNow }, Location: zone, WatchPause: time.Millisecond,
	})
	return result{stdout: stdout.String(), stderr: stderr.String(), code: code}
}

// needsTheMachine reports whether a refusal is only that the example names a
// file, a variable or a terminal this test does not have, or asks to be
// confirmed: the example is right and its command line is valid.
func needsTheMachine(text string) bool {
	for _, s := range []string{"cannot read", "does not exist", "is not set or is empty", "nothing was", "no standard input", "run it again with --yes"} {
		if strings.Contains(text, s) {
			return true
		}
	}
	return false
}

// runnableExample reports whether an example may run in the test: not a
// command that serves or follows without end.
func runnableExample(words []string) bool {
	for _, w := range words[1:] {
		if w == "serve" || w == "--wait" || w == "--follow" || w == "mcp" || w == "watch" {
			return false
		}
	}
	return true
}
