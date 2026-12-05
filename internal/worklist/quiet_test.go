// SPDX-License-Identifier: Apache-2.0

package worklist_test

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/amrshadid/go-dicom/config"

	"github.com/amrshadid/nopacs/internal/worklist"
)

// recordingHandler keeps every message logged to it.
type recordingHandler struct {
	mu   sync.Mutex
	msgs []string
}

func (h *recordingHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *recordingHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	var b strings.Builder
	b.WriteString(r.Message)
	r.Attrs(func(a slog.Attr) bool {
		b.WriteString(" " + a.String())
		return true
	})
	h.msgs = append(h.msgs, b.String())
	return nil
}

func (h *recordingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h *recordingHandler) WithGroup(string) slog.Handler { return h }

// TestAStepWithARetiredAttributeLogsNothing guards the server's log against
// the library's warnings on a step: a step holding a retired attribute
// (Other Patient IDs, (0010,1000)) is read without a word reaching the
// library's package logger, since a step is read on every worklist query
// and a warning per read would fill the log.
func TestAStepWithARetiredAttributeLogsNothing(t *testing.T) {
	trap := &recordingHandler{}
	previous := config.Logger
	config.Logger = slog.New(trap)
	t.Cleanup(func() { config.Logger = previous })

	text := strings.Replace(stepJSON(""), `"00100020":`, `"00101000":{"vr":"LO","Value":["OTHER-1"]},"00100020":`, 1)
	if _, err := worklist.ParseStep(text); err != nil {
		t.Fatalf("a step with a retired attribute: %v", err)
	}
	trap.mu.Lock()
	defer trap.mu.Unlock()
	if len(trap.msgs) != 0 {
		t.Fatalf("reading a step logged %d messages to the library's logger: %q", len(trap.msgs), trap.msgs)
	}
}
