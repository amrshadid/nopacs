// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"errors"
	"strings"

	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// refusalLine words an error the server answered as a form shows it: the
// reason code the server gave, when it is one of the contract's own (HELD,
// RETENTION_MINIMUM) and not only the code's name, then its message and, when it
// said so, how long to wait. An error with no answer behind it (a connection,
// a deadline of this program) is its text alone.
func refusalLine(err error) string {
	msg := fault.Message(err)
	var ce *client.CallError
	if errors.As(err, &ce) {
		msg = fault.Message(errors.Unwrap(ce))
	}
	text := clean(msg)
	d, ok := client.DetailOf(err)
	if !ok {
		return text
	}
	// A general reason is the code's own name, which says no more than the
	// message does; a reason of the contract's own already begins the message.
	if d.Reason != "" && !codes.IsGeneral(d.Reason) && !strings.HasPrefix(text, d.Reason) {
		text = d.Reason + ": " + text
	}
	if d.Retry > 0 {
		text += " (try again in " + output.Span(d.Retry) + ")"
	}
	return text
}

// withRequestID adds the request id of a refused call to its line, so the id a
// person reports is still on the screen when the form shows the refusal beside
// the field and the bottom line does not.
func withRequestID(line string, err error) string {
	var ce *client.CallError
	if errors.As(err, &ce) && ce.RequestID != "" {
		return line + " (request id " + clean(ce.RequestID) + ")"
	}
	return line
}

// inField words an error as being about the field with a label, so a form
// puts the cursor there: "Port: the port is a number from 1 to 65535".
func inField(label string, err error) error {
	return fault.New(fault.KindOf(err), label+": "+fault.Message(err))
}

// fieldOfRefusal is the index of the field of the form a refusal names by its
// path ("receiver.name: ...", "dimse.ae_title: ..."): the last part of the
// path, with underscores as spaces, compared with the labels without regard to
// case. It is -1 when the line names no field.
func fieldOfRefusal(fields []formField, line string) int {
	path, _, ok := strings.Cut(line, ": ")
	if !ok {
		return -1
	}
	// A line a form wrote itself begins with the label of the field it is
	// about.
	for i, f := range fields {
		if strings.EqualFold(path, f.label) {
			return i
		}
	}
	if strings.ContainsAny(path, " ()") {
		return -1
	}
	path = path[strings.LastIndex(path, ".")+1:]
	word := strings.ReplaceAll(strings.ToLower(path), "_", " ")
	for i, f := range fields {
		if strings.ToLower(f.label) == word {
			return i
		}
	}
	return -1
}
