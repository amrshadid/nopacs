// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// eventSeenMsg is the answer of a stream that saw an event of its tenant:
// the event's cursor, which the next stream starts after, and the event, for
// a screen that says what happened.
type eventSeenMsg struct {
	cursor string
	ev     *v1.Event
}

// streamEndedMsg is the answer of a stream that ended without an event: the
// server stopped it, or it failed. The screen follows again after a wait.
type streamEndedMsg struct{ err error }

// getStatus asks for one tenant's status.
func getStatus(c *ctx, owner int, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "status", func(ctx context.Context) (*v1.GetStatusResponse, error) {
			return cl.Monitor.GetStatus(ctx, &v1.GetStatusRequest{Scope: tenantScope(tenant)})
		})
		return answer(res, err, func(r *v1.GetStatusResponse) tea.Msg {
			if len(r.GetTenants()) == 0 {
				return detailMsg{ref: &v1.TenantStatus{Tenant: tenant}}
			}
			return detailMsg{ref: r.GetTenants()[0]}
		})
	})
}

// followEvents follows a tenant's events after cursor until one comes, in a
// call the screen does not wait for (ctx.follow): leaving the screen stops
// it. Keep-alives are passed over.
func followEvents(c *ctx, owner int, tenant, cursor string, types ...v1.EventType) tea.Cmd {
	cl := c.client
	return c.follow(owner, func(ctx context.Context) tea.Msg {
		var seen *v1.Event
		err := cl.Watch(ctx, &v1.WatchRequest{Scope: tenantScope(tenant), Cursor: cursor, Types: types}, func(m *v1.WatchResponse) bool {
			if e := m.GetEvent(); e != nil {
				seen = e
				return false
			}
			return true
		})
		if seen.GetCursor() != "" {
			return eventSeenMsg{cursor: seen.GetCursor(), ev: seen}
		}
		return streamEndedMsg{err: err}
	})
}

// followAgainAfter is how long a status waits before it follows its
// tenant's events again after a stream ended.
const followAgainAfter = 5 * time.Second

// storagesPage asks for one page of a tenant's storages.
func storagesPage(c *ctx, owner, gen int, token, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "storage list", func(ctx context.Context) (*v1.ListStoragesResponse, error) {
			return cl.Storages.ListStorages(ctx, &v1.ListStoragesRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		if err != nil {
			return failMsg{err}
		}
		// The use of each storage comes from the tenant's status; a caller who
		// may not read it, or a status that does not answer, leaves the column
		// without a bar and the list is still the list.
		use := map[string]*v1.StorageStatus{}
		if st, err := client.Call(ctx, cl, "status", func(ctx context.Context) (*v1.GetStatusResponse, error) {
			return cl.Monitor.GetStatus(ctx, &v1.GetStatusRequest{Scope: tenantScope(tenant)})
		}); err == nil && len(st.GetTenants()) > 0 {
			for _, s := range st.GetTenants()[0].GetStorages() {
				use[s.GetStorage()] = s
			}
		}
		rows := make([]row, 0, len(res.GetStorages()))
		for _, s := range res.GetStorages() {
			capacity := "no limit"
			if s.GetCapacityBytes() > 0 {
				capacity = output.Bytes(s.GetCapacityBytes())
			}
			rows = append(rows, row{cells: []string{s.GetName(), output.StorageType(s), output.StorageWhere(s), capacity, storageBar(use[s.GetName()])},
				ref: storageRef{storage: s, use: use[s.GetName()]}})
		}
		return pageMsg{gen: gen, rows: rows, next: res.GetNextPageToken()}
	})
}

// receiversPage asks for one page of a tenant's receivers.
func receiversPage(c *ctx, owner, gen int, token, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "receiver list", func(ctx context.Context) (*v1.ListReceiversResponse, error) {
			return cl.Receivers.ListReceivers(ctx, &v1.ListReceiversRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListReceiversResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetReceivers()))
			for _, rc := range r.GetReceivers() {
				port, aet := "-", "-"
				if d := rc.GetDimse(); d != nil {
					port, aet = itoa(int64(d.GetPort())), d.GetAeTitle()
				}
				rows = append(rows, row{cells: []string{rc.GetName(), port, aet, rc.GetStorage(), output.ReceiverHealth(rc.GetHealth())}, ref: rc})
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// receptionsPage asks for one page of a tenant's receptions, newest first.
func receptionsPage(c *ctx, owner, gen int, token, tenant, receiver string) tea.Cmd {
	cl, loc := c.client, c.loc
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "reception list", func(ctx context.Context) (*v1.ListReceptionsResponse, error) {
			return cl.Receptions.ListReceptions(ctx, &v1.ListReceptionsRequest{Tenant: tenant, Receiver: receiver, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListReceptionsResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetReceptions()))
			for _, rc := range r.GetReceptions() {
				n := rc.GetCounts()
				rows = append(rows, row{cells: []string{rc.GetId(), rc.GetReceiver(), output.ReceptionStep(rc.GetStep()),
					itoa(n.GetFilesReceived()), itoa(n.GetFilesArchived()), itoa(n.GetFilesQuarantined()), listTime(rc.GetStartTime(), loc)}, ref: rc})
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// quarantineFilter is what the quarantine list shows: the tenant's files
// held now. A decision on every file shown sends it, so the server decides
// what the list shows and nothing else.
func quarantineFilter(tenant string) *v1.ListQuarantinedFilesRequest {
	return &v1.ListQuarantinedFilesRequest{Tenant: tenant, State: v1.QuarantineState_QUARANTINE_STATE_HELD}
}

// quarantinePage asks for one page of a tenant's quarantined files held
// now, newest first.
func quarantinePage(c *ctx, owner, gen int, token, tenant string, st heldFilters) tea.Cmd {
	cl, loc := c.client, c.loc
	return c.call(owner, func(ctx context.Context) tea.Msg {
		req := st.request(tenant)
		req.PageSize, req.PageToken = pageSize, token
		res, err := client.Call(ctx, cl, "quarantine list", func(ctx context.Context) (*v1.ListQuarantinedFilesResponse, error) {
			return cl.Quarantine.ListQuarantinedFiles(ctx, req)
		})
		return answer(res, err, func(r *v1.ListQuarantinedFilesResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetFiles()))
			for _, f := range r.GetFiles() {
				rows = append(rows, row{cells: []string{f.GetId(), output.QuarantineReason(f.GetReason()), f.GetReceiver(),
					output.Bytes(f.GetSizeBytes()), listTime(f.GetQuarantineTime(), loc), deviceWords(f)}, ref: f})
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// releaseFile releases a quarantined file as it is, with what the request
// names besides: its reason, and the storage, profile version or receiver
// chosen in place of the routing's.
func releaseFile(c *ctx, owner int, req *v1.ReleaseQuarantinedFileRequest) tea.Cmd {
	cl := c.client
	req.Mode, req.Reason = v1.ReleaseMode_RELEASE_MODE_AS_IS, strings.TrimSpace(req.GetReason())
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "quarantine release", func(ctx context.Context) (*v1.ReleaseQuarantinedFileResponse, error) {
			return cl.Quarantine.ReleaseQuarantinedFile(ctx, req)
		})
		return answer(res, err, func(r *v1.ReleaseQuarantinedFileResponse) tea.Msg {
			return actionDoneMsg{note: "released " + req.GetId() + " into reception " + r.GetFile().GetReleaseReception()}
		})
	})
}

// rejectFile rejects a quarantined file, removing its bytes for good, with
// the reason given.
func rejectFile(c *ctx, owner int, tenant, id, reason string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "quarantine reject", func(ctx context.Context) (*v1.RejectQuarantinedFileResponse, error) {
			return cl.Quarantine.RejectQuarantinedFile(ctx, &v1.RejectQuarantinedFileRequest{Tenant: tenant, Id: id, Reason: strings.TrimSpace(reason)})
		})
		return answer(res, err, func(*v1.RejectQuarantinedFileResponse) tea.Msg { return actionDoneMsg{note: "rejected " + id} })
	})
}
