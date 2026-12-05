// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"

	"connectrpc.com/grpchealth/v2"
	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/cli/output"
)

// exitNotServing is the exit status of "health" when the server answered and
// is not serving: 1, the status of a failure. A server that cannot be reached
// is 9, unavailable, as for every command; a probe reads only zero or not.
const exitNotServing = 1

// healthDoc is the JSON form of "health".
type healthDoc struct {
	Service string `json:"service,omitempty"`
	Status  string `json:"status"`
	Serving bool   `json:"serving"`
	Target  string `json:"target"`
}

// newHealth builds "nopacs health".
func (a *app) newHealth() *cobra.Command {
	var service string
	cmd := &cobra.Command{
		Use:   "health [--service NAME]",
		Short: "Ask the server's health service whether it serves; sends no key",
		Long: `Ask the standard health service (grpc.health.v1.Health) whether the server
serves, and print "serving" or "not serving". It asks nothing else: it reads no
key (no --key-file, no NOPACS_KEY, no key of a context) and presents no TLS
client certificate, so it works from a container or a monitor that holds no
credential, and sends none to a server not yet known to be the right one. The
server is named as for every command: --server, --data-dir (the local socket), a
context, NOPACS_SERVER or NOPACS_DATA_DIR; --ca-file and --timeout apply.

The exit code is 0 only when the server is serving. It is 1 when the server
answered that it is not serving (a stop signal came and it is draining), 9 when
it cannot be reached or is not a NoPACs server, and 5 when its certificate is
not trusted, with one line on standard error saying why. A service name the server does not know is not found, exit 4. The
empty name, the default, is the whole server.

With --json the answer is one document: "status" ("serving" or "not_serving"),
"serving", "target" and, when --service is given, "service".`,
		Example: `  nopacs health --data-dir /var/lib/nopacs
  nopacs health --server https://nopacs.example.org:8443 --ca-file ca.pem`,
		Args: exactArgs(0),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			c, err := a.keylessClient(cmd)
			if err != nil {
				return err
			}
			defer c.Close()
			status, err := c.Health(ctx, service)
			if err != nil {
				return err
			}
			serving := status == grpchealth.StatusServing
			doc := healthDoc{Service: service, Status: "not_serving", Serving: serving, Target: c.Target()}
			if serving {
				doc.Status = "serving"
			}
			if err := a.healthOut(doc); err != nil {
				return err
			}
			if !serving {
				return &exitError{exitNotServing}
			}
			return nil
		}),
	}
	cmd.Flags().StringVar(&service, "service", "", "the service to ask about, default the whole server")
	return cmd
}

// healthOut writes the answer: the word, or the document with --json.
func (a *app) healthOut(doc healthDoc) error {
	if a.opts.json {
		return a.write(func(w io.Writer) error { return output.JSONValue(w, doc) })
	}
	return a.write(func(w io.Writer) error {
		word := "serving"
		if !doc.Serving {
			word = "not serving"
		}
		_, err := fmt.Fprintln(w, word)
		return err
	})
}
