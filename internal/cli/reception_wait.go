// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// receptionEnded reports a step a reception does not leave.
func receptionEnded(s v1.ReceptionStep) bool {
	switch s {
	case v1.ReceptionStep_RECEPTION_STEP_DONE, v1.ReceptionStep_RECEPTION_STEP_QUARANTINED, v1.ReceptionStep_RECEPTION_STEP_FAILED:
		return true
	}
	return false
}

// followReception follows a reception of the tenant from the feed position
// cursor until it reaches a step it does not leave, as followJob follows a
// job: a line for each step it reaches, then the reception as it finally
// stands. It exits 0 when every file was archived (done) and 1 when the
// reception ended quarantined or failed, so a script sees it.
func (a *app) followReception(ctx context.Context, c *client.Client, cmd *cobra.Command, tenant, id, cursor string) error {
	fetch := func() (*v1.Reception, error) {
		res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetReceptionResponse, error) {
			return c.Receptions.GetReception(ctx, &v1.GetReceptionRequest{Tenant: tenant, Id: id})
		})
		return res.GetReception(), err
	}
	line := func(step v1.ReceptionStep, when string) error {
		if a.opts.json {
			return nil
		}
		return a.write(func(w io.Writer) error {
			_, err := fmt.Fprintf(w, "%s  reception %s is %s\n", when, output.Clean(id), output.ReceptionStep(step))
			return err
		})
	}
	r, err := fetch()
	if err != nil {
		return err
	}
	if err := line(r.GetStep(), a.when(r.GetStepTime())); err != nil {
		return err
	}
	step := r.GetStep()
	for !receptionEnded(step) {
		var writeErr error
		werr := c.Watch(ctx, &v1.WatchRequest{Scope: optionalScope(tenant), Cursor: cursor, Types: []v1.EventType{v1.EventType_EVENT_TYPE_RECEPTION_STEP}},
			func(m *v1.WatchResponse) bool {
				if k := m.GetKeepAlive(); k != nil {
					if k.GetCursor() != "" {
						cursor = k.GetCursor()
					}
					return true
				}
				e := m.GetEvent()
				cursor = e.GetCursor()
				p := e.GetReceptionStep()
				if p.GetReception() != id {
					return true
				}
				step = p.GetStep()
				if err := line(step, a.when(e.GetTime())); err != nil {
					writeErr = err
					return false
				}
				return !receptionEnded(step)
			})
		if writeErr != nil {
			return writeErr
		}
		if ctx.Err() != nil {
			return fault.New(fault.Internal, "stopped watching; the reception goes on")
		}
		if !streamEnded(werr) {
			return werr
		}
		if !receptionEnded(step) {
			// The stream ended or dropped: read the reception again, so an
			// end the stream did not carry is not waited for.
			if r, err = fetch(); err != nil {
				return err
			}
			if step = r.GetStep(); !receptionEnded(step) {
				a.pause(ctx)
			}
		}
	}
	final, err := fetch()
	if err != nil {
		return err
	}
	if a.opts.json {
		if err := a.write(func(w io.Writer) error { return output.JSONMessage(w, final) }); err != nil {
			return err
		}
	} else if err := a.write(func(w io.Writer) error {
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
		return output.Details(w, a.style(), a.receptionDetails(final))
	}); err != nil {
		return err
	}
	// The end the stream carried decides when the read after it lags
	// behind (a read from a replica of the database, or a server that
	// answers the reception from a cache).
	end := final.GetStep()
	if !receptionEnded(end) {
		end = step
	}
	if end != v1.ReceptionStep_RECEPTION_STEP_DONE {
		return fault.New(fault.Internal, fmt.Sprintf("reception %s ended %s", output.Clean(id), output.ReceptionStep(end)))
	}
	return nil
}
