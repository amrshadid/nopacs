// SPDX-License-Identifier: Apache-2.0

package access

import (
	"context"
	"strconv"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// DetailClientRun is the detail that holds the run a caller said its
// request belongs to (the request header Nopacs-Client-Run): an assistant's
// session, a pipeline's run, a job of the platform that calls. It is the
// caller's claim, unchecked: it names nothing the server knows, and is never
// used to judge access, a grant, the mask or a refusal. It is in the log so
// an admin can find a run's entries, never as proof of who made them; the
// key is that.
const DetailClientRun = "client_run"

// MaxClientRunLength bounds a client run, in bytes.
const MaxClientRunLength = 128

// ValidateClientRun returns an Invalid error unless run is 1 to
// MaxClientRunLength bytes of printable ASCII (0x20 to 0x7E): a value the
// log and every export carry as it was sent, with nothing a terminal or a
// parser would act on.
func ValidateClientRun(run string) error {
	if run == "" || len(run) > MaxClientRunLength {
		return fault.New(fault.Invalid, "the header Nopacs-Client-Run is 1 to "+strconv.Itoa(MaxClientRunLength)+" bytes")
	}
	for i := 0; i < len(run); i++ {
		if c := run[i]; c < 0x20 || c > 0x7e {
			return fault.New(fault.Invalid, "the header Nopacs-Client-Run is printable ASCII")
		}
	}
	return nil
}

// clientRunKey is the context key of a request's client run.
type clientRunKey struct{}

// WithClientRun returns ctx carrying the client run a request gave, which
// the caller validated (ValidateClientRun); Check reads it into every entry
// of the request.
func WithClientRun(ctx context.Context, run string) context.Context {
	return context.WithValue(ctx, clientRunKey{}, run)
}

// clientRunFrom returns the client run ctx carries, "" for none.
func clientRunFrom(ctx context.Context) string {
	run, _ := ctx.Value(clientRunKey{}).(string)
	return run
}

// withClientRun returns details with the client run added, on a copy, when
// run is not empty and details hold fewer than MaxRequestDetails pairs: the
// run takes the place a handler's own detail could have had, so an entry
// never holds more details than it could before, and one whose handler
// filled every place is written without the run rather than refused.
func withClientRun(details map[string]string, run string) map[string]string {
	if run == "" || len(details) >= MaxRequestDetails {
		return details
	}
	out := make(map[string]string, len(details)+1)
	for k, v := range details {
		out[k] = v
	}
	out[DetailClientRun] = auditText(run, master.MaxAuditDetailValueLength)
	return out
}
