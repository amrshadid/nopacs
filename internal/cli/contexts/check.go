// SPDX-License-Identifier: Apache-2.0

package contexts

import (
	"context"

	"connectrpc.com/grpchealth/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// State is what a check of one context found, told apart so a person knows
// what to fix: the server, or the key.
type State string

const (
	// StateUp means the server serves and answered who the key is.
	StateUp State = "up"
	// StateNotServing means the server answered the health service with
	// NOT_SERVING: a stop signal came and it is draining, so it takes no
	// new request.
	StateNotServing State = "not_serving"
	// StateDown means the server did not answer the health service: nothing
	// listens, the connection or its TLS failed, or the answer was not a
	// NoPACs server's. The reason is kept.
	StateDown State = "down"
	// StateKeyRefused means the server serves but did not take the context's
	// key: the key is unknown, expired, revoked, outside its network rules,
	// or the key file cannot be used. The reason is kept.
	StateKeyRefused State = "key_refused"
	// StatePending means the context holds a key that was asked for and not
	// yet approved. The server is not asked, and the key is not sent: a key the
	// server does not know counts as a failed call of this computer's address.
	StatePending State = "pending"
)

// Text is the state in words for a table: "up", "not serving", "down", "key
// refused", "waiting for approval".
func (s State) Text() string {
	switch s {
	case StateNotServing:
		return "not serving"
	case StateKeyRefused:
		return "key refused"
	case StatePending:
		return "waiting for approval"
	}
	return string(s)
}

// Result is the answer of Check for one context. WhoAmI is set only when the
// state is StateUp. Reason is set for StateDown and StateKeyRefused, in words
// that never hold a key, an address with a user name, or a file's contents.
type Result struct {
	State  State
	Reason string
	WhoAmI *v1.WhoAmIResponse
}

// Check finds out the state of the server a context reaches. First it asks
// the health service with a client that holds no key and no client
// certificate, so a server that is down or not serving is never confused with
// a key that does not work, and the key goes only to a server that said it
// serves. (The server asks for a client certificate on a connection but
// requires none, tls.RequestClientCert, so the health call needs none.) Then
// it asks who the key is, with the whole configuration: a key file or a client
// certificate that cannot be read is the key's failure, not the server's.
// dial makes a client (client.New outside a test); cfg is the context's own
// configuration, whose key comes from its file only. cfg.Timeout is the time
// of the whole check, both calls together (client.DefaultTimeout when zero).
// Whatever goes wrong is the answer for this context alone.
func Check(ctx context.Context, dial func(client.Config) (*client.Client, error), cfg client.Config, what string) Result {
	limit := cfg.Timeout
	if limit == 0 {
		limit = client.DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	probe := cfg
	probe.WithoutKey = true
	probe.ClientCert, probe.ClientKey = "", ""
	hc, err := dial(probe)
	if err != nil {
		return Result{State: StateDown, Reason: output.Clean(fault.Message(err))}
	}
	status, err := hc.Health(ctx, "")
	hc.Close()
	if err != nil {
		return Result{State: StateDown, Reason: healthReason(err)}
	}
	if status != grpchealth.StatusServing {
		return Result{State: StateNotServing}
	}
	cl, err := dial(cfg)
	if err != nil {
		// Reading the key file or the client certificate failed: the server
		// is fine, the key is what cannot be used.
		return Result{State: StateKeyRefused, Reason: output.Clean(fault.Message(err))}
	}
	defer cl.Close()
	res, err := client.Call(ctx, cl, what, func(ctx context.Context) (*v1.WhoAmIResponse, error) {
		return cl.Access.WhoAmI(ctx, &v1.WhoAmIRequest{})
	})
	if err != nil {
		reason := output.Clean(fault.Message(err))
		switch fault.KindOf(err) {
		case fault.Unauthenticated, fault.Denied:
			return Result{State: StateKeyRefused, Reason: reason}
		}
		// The server said it serves and then did not answer: for the person
		// the server is what to look at.
		return Result{State: StateDown, Reason: reason}
	}
	return Result{State: StateUp, WhoAmI: res}
}

// healthReason words the failure of the health call. A server without the
// health service (UNIMPLEMENTED, or 404 on a path) or one that refuses the
// call (a proxy in front asking for a key) is said plainly; any other failure
// is told as the call told it.
func healthReason(err error) string {
	switch {
	case client.IsNotServed(err):
		return "the server has no health service (is this a NoPACs server?)"
	case fault.KindOf(err) == fault.Unauthenticated, fault.KindOf(err) == fault.Denied:
		return "the server refused the health call: " + output.Clean(fault.Message(err))
	}
	return output.Clean(fault.Message(err))
}
