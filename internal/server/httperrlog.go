// SPDX-License-Identifier: Apache-2.0

package server

import (
	"log/slog"
	"strings"
)

// httpErrorMessage is the one message of every line net/http writes about a
// connection or a handler it could not serve; the text is a field, so the
// log keeps its schema and a search for the event finds them all.
const httpErrorMessage = "server: http error"

// httpErrorLog adapts net/http's own logger, which writes free text, to the
// server's log: one constant message at warn level with the text as the
// error field.
type httpErrorLog struct{ log *slog.Logger }

// Write logs one line of net/http's text.
func (h httpErrorLog) Write(p []byte) (int, error) {
	h.log.Warn(httpErrorMessage, "error", strings.TrimRight(string(p), "\r\n"))
	return len(p), nil
}
