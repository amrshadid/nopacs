// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/version"
)

// This file is the only place the program reaches the API. Each function
// returns a command (or, for whoami, what a command runs); a screen only ever
// holds the command, so what a screen does is decided by messages, and no
// screen can wait on the network inside its update function.
//
// The names given to client.Call are the commands' own ("tenant list", "key
// revoke"), so the line at the bottom of the screen for a failure reads as the
// line the command prints for the same failure.

// pageSize is how many rows a list asks for at a time. The contract's default
// is the same; the interactive program never asks for everything.
const pageSize = 100

// answer turns the result of client.Call into the message of a command: the
// failure as a failMsg, or what ok makes of the response.
func answer[T any](res *T, err error, ok func(*T) tea.Msg) tea.Msg {
	if err != nil {
		return failMsg{err}
	}
	return ok(res)
}

// whoami asks who is connected.
func whoami(ctx context.Context, cl *client.Client) tea.Msg {
	res, err := client.Call(ctx, cl, "whoami", func(ctx context.Context) (*v1.WhoAmIResponse, error) {
		return cl.Access.WhoAmI(ctx, &v1.WhoAmIRequest{})
	})
	return answer(res, err, func(r *v1.WhoAmIResponse) tea.Msg {
		return whoamiMsg{principal: r.GetPrincipal(), server: version.Info{Version: r.GetServerVersion(), Commit: r.GetServerCommit()}}
	})
}

// tenantRow is a tenant as the cells of a row. A tenant that is not ready
// shows why in the state cell, so an unreachable database is never a bare word.
func tenantRow(t *v1.Tenant, loc *time.Location) row {
	state := output.State(t.GetState())
	if t.GetState() != v1.TenantState_TENANT_STATE_READY && t.GetStateReason() != "" {
		state += ": " + t.GetStateReason()
	}
	return row{
		cells: []string{t.GetName(), output.Database(t.GetDatabaseType()), state, listTime(t.GetCreateTime(), loc)},
		ref:   t,
	}
}

// tenantsPage asks for one page of tenants.
func tenantsPage(c *ctx, owner, gen int, token string) tea.Cmd {
	cl, loc := c.client, c.loc
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "tenant list", func(ctx context.Context) (*v1.ListTenantsResponse, error) {
			return cl.Tenants.ListTenants(ctx, &v1.ListTenantsRequest{PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListTenantsResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetTenants()))
			for _, t := range r.GetTenants() {
				rows = append(rows, tenantRow(t, loc))
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// keyRow is a key as the cells of a row.
func keyRow(k *v1.Key, now time.Time, loc *time.Location) row {
	return row{
		cells: []string{k.GetId(), k.GetHolder(), keyStatusWord(k, now), rolesCell(k.GetGrants()), expiryText(k, now, loc), lastUseText(k, now, loc), listDate(k.GetCreateTime(), loc, "-")},
		ref:   k,
	}
}

// keysPage asks for one page of keys.
func keysPage(c *ctx, owner, gen int, token string) tea.Cmd {
	cl, loc, now := c.client, c.loc, c.now()
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "key list", func(ctx context.Context) (*v1.ListKeysResponse, error) {
			return cl.Access.ListKeys(ctx, &v1.ListKeysRequest{PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListKeysResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetKeys()))
			for _, k := range r.GetKeys() {
				rows = append(rows, keyRow(k, now, loc))
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// grantFilter says whose grants a list shows: those of one key, or those on
// one scope.
type grantFilter struct {
	keyID string
	scope *v1.Scope
	// targetMasked says the key of a key's list is known to be a masked key,
	// whose grants a masked caller may change.
	targetMasked bool
}

// grantsPage asks for one page of grants.
func grantsPage(c *ctx, owner, gen int, token string, f grantFilter) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		req := &v1.ListGrantsRequest{PageSize: pageSize, PageToken: token}
		if f.scope != nil {
			req.Filter = &v1.ListGrantsRequest_Scope{Scope: f.scope}
		} else {
			req.Filter = &v1.ListGrantsRequest_KeyId{KeyId: f.keyID}
		}
		res, err := client.Call(ctx, cl, "grant list", func(ctx context.Context) (*v1.ListGrantsResponse, error) {
			return cl.Access.ListGrants(ctx, req)
		})
		var holders map[string]string
		beyond := false
		if err == nil && f.scope != nil {
			holders, beyond = readHolders(ctx, cl, f.scope.GetTenant())
		}
		return answer(res, err, func(r *v1.ListGrantsResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetGrants()))
			for _, g := range r.GetGrants() {
				cells := []string{g.GetKeyId(), output.Scope(g.GetScope()), output.Role(g.GetRole())}
				if f.scope != nil {
					cells = []string{g.GetKeyId(), holderCell(holders, beyond, g.GetKeyId()), output.Scope(g.GetScope()), output.Role(g.GetRole())}
				}
				rows = append(rows, row{cells: cells, ref: g})
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// holderCell is the holder of a key in the grants list: its name; or, when
// the pages read stopped short of the last and the key is not among them,
// that more keys exist than were read, so a dash is never taken for a key
// with no holder; or a dash when the caller may not list keys.
func holderCell(holders map[string]string, beyond bool, id string) string {
	if h, ok := holders[id]; ok {
		return orWords(clean(h), "-")
	}
	if beyond {
		return "more keys than shown"
	}
	return "-"
}

// maxHolderPages bounds how many pages of keys are read to name the holders of
// a list of grants.
const maxHolderPages = 5

// readHolders names the holder of each key that may hold a grant on a tenant
// (every key of the installation when the tenant is empty), as the grants list
// shows them beside the key ids. A caller who may not list keys gets none and
// the list shows a dash: the server's refusal is not an error of the grants.
// beyond says the last page read still had a next one, so a key missing from
// the map may be on a page that was not read.
func readHolders(ctx context.Context, cl *client.Client, tenant string) (out map[string]string, beyond bool) {
	out = map[string]string{}
	token := ""
	for range maxHolderPages {
		res, err := client.Call(ctx, cl, "key list", func(ctx context.Context) (*v1.ListKeysResponse, error) {
			return cl.Access.ListKeys(ctx, &v1.ListKeysRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		if err != nil {
			// A later page that failed leaves keys unread, as a page limit does.
			return out, token != ""
		}
		for _, k := range res.GetKeys() {
			out[k.GetId()] = k.GetHolder()
		}
		if token = res.GetNextPageToken(); token == "" {
			return out, false
		}
	}
	return out, true
}

// settingsPage asks for one page of the settings set on a scope.
func settingsPage(c *ctx, owner, gen int, token string, scope *v1.Scope) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "setting list", func(ctx context.Context) (*v1.ListSettingsResponse, error) {
			return cl.Settings.ListSettings(ctx, &v1.ListSettingsRequest{Scope: scope, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListSettingsResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetSettings()))
			for _, s := range r.GetSettings() {
				rows = append(rows, row{cells: []string{s.GetName(), s.GetValue(), output.SettingFrom(s)}, ref: s})
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// getTenant fetches one tenant again.
func getTenant(c *ctx, owner int, name string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "tenant show", func(ctx context.Context) (*v1.GetTenantResponse, error) {
			return cl.Tenants.GetTenant(ctx, &v1.GetTenantRequest{Name: name})
		})
		return answer(res, err, func(r *v1.GetTenantResponse) tea.Msg { return detailMsg{ref: r.GetTenant()} })
	})
}

// getKey fetches one key again.
func getKey(c *ctx, owner int, id string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "key show", func(ctx context.Context) (*v1.GetKeyResponse, error) {
			return cl.Access.GetKey(ctx, &v1.GetKeyRequest{Id: id})
		})
		return answer(res, err, func(r *v1.GetKeyResponse) tea.Msg { return detailMsg{ref: r.GetKey()} })
	})
}

// createKey makes the key a request describes: its holder, its expiry (none
// for the server's default), its networks, client certificate and mask.
func createKey(c *ctx, owner int, req *v1.CreateKeyRequest) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "key create", func(ctx context.Context) (*v1.CreateKeyResponse, error) {
			return cl.Access.CreateKey(ctx, req)
		})
		return answer(res, err, func(r *v1.CreateKeyResponse) tea.Msg {
			return keyCreatedMsg{key: r.GetKey(), secret: newSecret(r.GetSecret())}
		})
	})
}

// maxSuccessorChain bounds how many keys made from one another by renewing a
// revoke follows, far more than a key's life makes.
const maxSuccessorChain = 1000

// revokeKey ends a key and, with chain, every key made from it by renewing,
// in turn. A failure further along says how many were revoked before it, so it
// does not read as if nothing had happened.
func revokeKey(c *ctx, owner int, id string, chain bool) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		var labels []string
		seen := map[string]bool{}
		for next := id; next != "" && !seen[next] && len(seen) < maxSuccessorChain; {
			seen[next] = true
			res, err := client.Call(ctx, cl, "key revoke", func(ctx context.Context) (*v1.RevokeKeyResponse, error) {
				return cl.Access.RevokeKey(ctx, &v1.RevokeKeyRequest{Id: next})
			})
			if err != nil && len(labels) > 0 {
				return actionDoneMsg{note: "revoked " + strings.Join(labels, ", ") + ", but not key " + clean(next) + ": " + refusalLine(err)}
			}
			if err != nil {
				return failMsg{err}
			}
			labels = append(labels, output.KeyLabel(res.GetKey()))
			if !chain {
				break
			}
			next = res.GetKey().GetSuccessorId()
		}
		if len(labels) == 1 {
			return actionDoneMsg{note: "key " + labels[0] + " revoked"}
		}
		return actionDoneMsg{note: plural(len(labels), "key") + " revoked: " + strings.Join(labels, ", ")}
	})
}

// setGrant gives a key a role on a scope.
func setGrant(c *ctx, owner int, keyID string, scope *v1.Scope, role v1.Role, undo string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "grant set", func(ctx context.Context) (*v1.SetGrantResponse, error) {
			return cl.Access.SetGrant(ctx, &v1.SetGrantRequest{KeyId: keyID, Scope: scope, Role: role})
		})
		return answer(res, err, func(r *v1.SetGrantResponse) tea.Msg {
			return actionDoneMsg{note: "key " + keyID + " now holds " + output.Role(r.GetGrant().GetRole()) + " on " + output.Scope(r.GetGrant().GetScope()) + "; undo: " + undo}
		})
	})
}

// unsetGrant takes a key's role on a scope back.
func unsetGrant(c *ctx, owner int, keyID string, scope *v1.Scope, undo string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		_, err := client.Call(ctx, cl, "grant unset", func(ctx context.Context) (*v1.UnsetGrantResponse, error) {
			return cl.Access.UnsetGrant(ctx, &v1.UnsetGrantRequest{KeyId: keyID, Scope: scope})
		})
		if err != nil {
			return failMsg{err}
		}
		return actionDoneMsg{note: "key " + keyID + " holds no grant on " + output.Scope(scope) + "; undo: " + undo}
	})
}

// deleteTenant unregisters a tenant. The name is sent twice, as the contract
// requires, so a name altered on the way refuses instead of removing another
// tenant.
func deleteTenant(c *ctx, owner int, name string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "tenant delete", func(ctx context.Context) (*v1.DeleteTenantResponse, error) {
			return cl.Tenants.DeleteTenant(ctx, &v1.DeleteTenantRequest{Name: name, ConfirmName: name})
		})
		return answer(res, err, func(r *v1.DeleteTenantResponse) tea.Msg {
			return actionDoneMsg{note: "tenant " + name + " unregistered; no data was deleted, it is at " + r.GetDataLocation()}
		})
	})
}

// rotateKey renews a key: the server makes its successor, which holds its
// grants, and the old key stops after the overlap. The successor's secret
// comes back once, as a new key's does.
func rotateKey(c *ctx, owner int, id string, overlap time.Duration) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "key rotate", func(ctx context.Context) (*v1.RotateKeyResponse, error) {
			return cl.Access.RotateKey(ctx, &v1.RotateKeyRequest{Id: id, Overlap: durationpb.New(overlap)})
		})
		return answer(res, err, func(r *v1.RotateKeyResponse) tea.Msg {
			return keyCreatedMsg{key: r.GetKey(), secret: newSecret(r.GetSecret())}
		})
	})
}

// keyGrants asks for the grants of one key, to show its roles. A failure shows
// as no roles known, not as an error: the key's screen is whole without them.
func keyGrants(c *ctx, owner int, id string) tea.Cmd {
	cl := c.client
	return c.follow(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "grant list", func(ctx context.Context) (*v1.ListGrantsResponse, error) {
			return cl.Access.ListGrants(ctx, &v1.ListGrantsRequest{Filter: &v1.ListGrantsRequest_KeyId{KeyId: id}, PageSize: pageSize})
		})
		if err != nil {
			return keyGrantsMsg{}
		}
		return keyGrantsMsg{grants: res.GetGrants()}
	})
}

// extendKey moves a key's end to a later time.
func extendKey(c *ctx, owner int, id string, ends time.Time) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "key extend", func(ctx context.Context) (*v1.ExtendKeyResponse, error) {
			return cl.Access.ExtendKey(ctx, &v1.ExtendKeyRequest{Id: id, ExpireTime: timestamppb.New(ends)})
		})
		return answer(res, err, func(r *v1.ExtendKeyResponse) tea.Msg {
			return actionDoneMsg{note: "key " + output.KeyLabel(r.GetKey()) + " now stops " + output.Time(r.GetKey().GetExpireTime(), c.loc)}
		})
	})
}
