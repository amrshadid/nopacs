// SPDX-License-Identifier: Apache-2.0

package obs

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestOutputsWriteEveryLineToEveryDestination guards the fan-out: the same
// line reaches standard error and the file, in JSON, with the guard applied
// to each, and the dropped-lines counter of the file is exported.
func TestOutputsWriteEveryLineToEveryDestination(t *testing.T) {
	var errBuf bytes.Buffer
	path := filepath.Join(t.TempDir(), "logs", "server.log")
	o, err := NewOutputs(OutputConfig{
		Format: JSON, Level: slog.LevelInfo, Stderr: &errBuf,
		File: &FileConfig{Path: path, MaxBytes: 1 << 20, Keep: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	o.Logger.Debug("never: shown")
	o.Logger.Info("server: up", "authorization", plantedBearer, "tenant", "lab")
	o.Logger.With("job", "j1").Warn("server: slow")
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	fileText, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"stderr": errBuf.String(), "file": string(fileText)} {
		lines := strings.Split(strings.TrimSpace(text), "\n")
		if len(lines) != 2 {
			t.Fatalf("%s: %d lines, want 2 (debug is below the level): %q", name, len(lines), text)
		}
		var first, second map[string]any
		if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if first["msg"] != "server: up" || first["authorization"] != HiddenValue || first["tenant"] != "lab" {
			t.Errorf("%s: first line = %v", name, first)
		}
		if second["msg"] != "server: slow" || second["job"] != "j1" || second["level"] != "WARN" {
			t.Errorf("%s: second line = %v", name, second)
		}
		if strings.Contains(text, "HEADERKEY") {
			t.Errorf("%s: the planted header leaked: %q", name, text)
		}
	}
	cs := o.Counters()
	if len(cs) != 2 || cs[0].Name != "nopacs_log_lines_dropped_total" || cs[0].Value != 0 || strings.Join(cs[0].Labels, "=") != "destination=file" || strings.Join(cs[1].Labels, "=") != "destination=syslog" {
		t.Errorf("counters = %+v, want the dropped counters of file and syslog at 0", cs)
	}
}

// TestOutputsWithOnlyStderrHasNoQueue guards the default: standard error
// alone is written synchronously, and the counters of the other
// destinations stay at zero.
func TestOutputsWithOnlyStderrHasNoQueue(t *testing.T) {
	var buf bytes.Buffer
	o, err := NewOutputs(OutputConfig{Format: Text, Stderr: &buf})
	if err != nil {
		t.Fatal(err)
	}
	o.Logger.Info("server: up")
	if !strings.Contains(buf.String(), "msg=\"server: up\"") {
		t.Errorf("text line = %q", buf.String())
	}
	for _, c := range o.Counters() {
		if c.Value != 0 {
			t.Errorf("counter %v = %d with no queue", c.Labels, c.Value)
		}
	}
	if len(o.queues) != 0 || o.Close() != nil {
		t.Error("a queue exists for standard error alone")
	}
	if _, err := NewOutputs(OutputConfig{}); err == nil {
		t.Error("no destination was accepted")
	}
}

// TestDroppedLinesShowInTheMetrics guards the drop counter end to end: a
// destination that cannot write loses the line, the counter reads one, and the
// metrics text carries it with its destination label.
func TestDroppedLinesShowInTheMetrics(t *testing.T) {
	s := &recordSink{}
	s.fail.Store(true)
	o, err := NewOutputs(OutputConfig{Format: JSON, Stderr: &bytes.Buffer{}, seams: outputSeams{fileSink: s}, File: &FileConfig{}})
	if err != nil {
		t.Fatal(err)
	}
	o.Logger.Info("server: up")
	deadline := time.Now().Add(5 * time.Second)
	for o.queues[0].Dropped() < 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	m := NewMetrics(Sources{Counters: o.Counters})
	var out bytes.Buffer
	if err := m.WriteText(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `nopacs_log_lines_dropped_total{destination="file"} 1`) {
		t.Errorf("metrics lack the dropped line:\n%s", out.String())
	}
	_ = o.Close()
}

// TestOutputsCloseReportsWhatItCouldNotWrite guards the stop's report.
func TestOutputsCloseReportsWhatItCouldNotWrite(t *testing.T) {
	s := &recordSink{block: make(chan struct{}), started: make(chan struct{})}
	defer close(s.block)
	o, err := NewOutputs(OutputConfig{Format: JSON, Stderr: &bytes.Buffer{}, seams: outputSeams{fileSink: s}, File: &FileConfig{}})
	if err != nil {
		t.Fatal(err)
	}
	o.Logger.Info("a: first")
	<-s.started
	o.Logger.Info("a: second")
	o.Logger.Info("a: third")
	start := time.Now()
	err = o.closeWithin(100 * time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "file: 3 lines were not written") {
		t.Errorf("error = %v, want the two queued lines and the stuck one named", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("the stop took %v", d)
	}
}
