// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"encoding/json"
	"log"
	"log/slog"
	"testing"
)

// TestHTTPErrorsKeepTheLogSchema guards the lines net/http writes itself: each
// is the one constant message with the text in the error field.
func TestHTTPErrorsKeepTheLogSchema(t *testing.T) {
	var buf bytes.Buffer
	l := log.New(httpErrorLog{slog.New(slog.NewJSONHandler(&buf, nil))}, "", 0)
	l.Printf("http: TLS handshake error from %s: EOF", "192.0.2.1:1")
	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatal(err)
	}
	if line["msg"] != httpErrorMessage || line["level"] != "WARN" || line["error"] != "http: TLS handshake error from 192.0.2.1:1: EOF" {
		t.Errorf("line = %v", line)
	}
}
