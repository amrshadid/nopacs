// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// eventTypePrefix is what every name of an event type starts with.
const eventTypePrefix = "EVENT_TYPE_"

// newWatch builds "tenant watch".
func (a *app) newWatch() *cobra.Command {
	var types []string
	var cursor string
	var count int
	var installation bool
	cmd := &cobra.Command{
		Use:   "watch {<tenant> | --installation} [--type TYPE]... [--cursor CURSOR] [--count N]",
		Short: "Follow a tenant's events, or the installation's, as they happen",
		Long: `Follow a tenant's event feed: a line for each event as it happens, such as a
reception reaching a step or reporting its counts (at most every 5 seconds while
it receives or archives), a file quarantined, a receiver's or a sender's health
changing, a job reaching a state or reporting its progress. It starts from now,
or from --cursor, the position an earlier event or "tenant status --json" gave,
so nothing between the two is missed. The server ends a stream at the latest
when its deadline passes, and the connection may drop: the command follows on
from the last event it showed, for as long as it runs. It ends when interrupted
(exit 0), or after --count events.

A TYPE is one of: ` + strings.Join(enumNames(v1.EventType_name, eventTypePrefix), ", ") + `.
Repeat --type to follow more than one; without it every type is followed.

With --json each event is one JSON document, with its cursor. An event names
the archive's own identifiers and labels, never a name or an identifier from a
file. It needs the reader role on the tenant.

With --installation, and no tenant, it follows the installation's own feed
instead: a key created, revoked, rotated, its rules changed, extended,
suspended, reinstated, expiring, expired or blocked; a grant set or removed; a
tenant created, removed or its state changed; an installation setting,
webhook or the backup bucket changed; a backup of the server's own ended; and
every tenant's changes of configuration (receivers, senders, storages, nodes,
webhooks, routes, retention rules, profiles, settings), each naming its tenant.
Each names ids, the acting key and the audit entry, never a key's value. It needs the admin role on the installation.`,
		Example: `  nopacs tenant watch lab1
  nopacs tenant watch lab1 --type job-step --type sender-health
  nopacs tenant watch lab1 --type reception-step --type reception-progress
  nopacs tenant watch lab1 --cursor "$(nopacs tenant status lab1 --json | jq -r '.tenants[0].eventCursor')" --json
  nopacs tenant watch --installation --type key-changed --json`,
		Args: rangeArgs(0, 1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if count < 0 {
				return fault.New(fault.Invalid, "--count is zero (no bound) or a number of events")
			}
			if installation == (len(args) == 1) {
				return fault.New(fault.Invalid, "name a tenant, or give --installation for the installation's own feed; usage: "+cmd.UseLine())
			}
			req := &v1.WatchRequest{Scope: optionalScope(""), InstallationFeed: true}
			if !installation {
				req = &v1.WatchRequest{Scope: optionalScope(args[0])}
			}
			for _, t := range types {
				et, err := parseEnum[v1.EventType]("type", t, v1.EventType_name, eventTypePrefix)
				if err != nil {
					return err
				}
				req.Types = append(req.Types, et)
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			// The installation's feed has no status to start from: its
			// stream starts from now, and its first keep-alive gives the
			// place it follows on from.
			if cursor == "" && !installation {
				if cursor, err = a.feedCursor(ctx, c, cmd, args[0]); err != nil {
					return err
				}
			}
			shown := 0
			for {
				req.Cursor = cursor
				var writeErr error
				werr := c.Watch(ctx, req, func(m *v1.WatchResponse) bool {
					if k := m.GetKeepAlive(); k != nil {
						if k.GetCursor() != "" {
							cursor = k.GetCursor()
						}
						return true
					}
					e := m.GetEvent()
					cursor = e.GetCursor()
					if writeErr = a.eventLine(e); writeErr != nil {
						return false
					}
					shown++
					return count == 0 || shown < count
				})
				switch {
				case writeErr != nil:
					return writeErr
				case ctx.Err() != nil, count > 0 && shown >= count:
					return nil
				case !streamEnded(werr):
					return werr
				}
				a.pause(ctx)
			}
		}),
	}
	cmd.Flags().StringArrayVar(&types, "type", nil, "follow only events of this type; repeat to follow more types")
	cmd.Flags().StringVar(&cursor, "cursor", "", "start after this position of the feed, as an event or a status gave it, instead of now")
	cmd.Flags().IntVar(&count, "count", 0, "end after this many events; zero follows until interrupted")
	cmd.Flags().BoolVar(&installation, "installation", false, "follow the installation's own feed (keys, grants, tenants, configuration) instead of a tenant's")
	enumCompletion(cmd, "type", v1.EventType_name, eventTypePrefix)
	return cmd
}

// eventLine writes one event of the feed: a line, or with --json one
// document.
func (a *app) eventLine(e *v1.Event) error {
	if a.opts.json {
		return a.write(func(w io.Writer) error { return output.JSONMessage(w, e) })
	}
	return a.write(func(w io.Writer) error {
		_, err := fmt.Fprintf(w, "%s  %-19s %s\n", a.when(e.GetTime()), strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(e.GetType().String(), eventTypePrefix)), "_", "-"),
			output.Clean(a.eventSummary(e)))
		return err
	})
}

// eventSummary says in words what an event reports, in the words the
// interactive program shows it in too.
func (a *app) eventSummary(e *v1.Event) string {
	if line := output.EventSummaryIn(e, a.env.Location); line != "" {
		return line
	}
	return "an event this command does not describe; see --json"
}
