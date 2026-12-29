// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stoppedOnceWritten is a context that is canceled from the moment dir holds
// something: an interrupt that arrives after the first file is written.
type stoppedOnceWritten struct {
	context.Context
	dir string
}

// Err reports the cancellation.
func (c stoppedOnceWritten) Err() error {
	if entries, err := os.ReadDir(c.dir); err == nil && len(entries) > 0 {
		return context.Canceled
	}
	return nil
}

// Done is closed once Err reports.
func (c stoppedOnceWritten) Done() <-chan struct{} {
	if c.Err() == nil {
		return nil
	}
	ch := make(chan struct{})
	close(ch)
	return ch
}

// TestDeidentifyAtTheSourceSaysWhatItWroteWhenStopped guards that a run cut
// short after writing files lists them before it fails.
func TestDeidentifyAtTheSourceSaysWhatItWroteWhenStopped(t *testing.T) {
	dir := t.TempDir()
	doc := filepath.Join(dir, "p.json")
	if err := os.WriteFile(doc, []byte(`{"bases": ["annex-e/basic:2026d"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out")
	var stdout bytes.Buffer
	a := &app{env: Env{Stdout: &stdout, Stderr: &stdout, Getenv: func(string) string { return "" }}}
	inputs := []string{filepath.Join("..", "receive", "testdata", "ct5n-2062.dcm"), filepath.Join("..", "receive", "testdata", "ct5n-2392.dcm")}
	err := a.deidentifyLocal(stoppedOnceWritten{context.Background(), out}, &trialProfileFlags{document: doc}, &localFlags{out: out}, "", inputs)
	if err == nil {
		t.Fatalf("a stopped run succeeded:\n%s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "1 written, 0 not written") || !strings.Contains(stdout.String(), ".dcm") {
		t.Errorf("what was written is not said: %v\n%s", err, stdout.String())
	}
}
