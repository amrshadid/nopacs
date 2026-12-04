// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"net"
	"net/url"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
)

// readPublicURL reads the installation's server.public-url through the
// tenant's own answer, which any reader of the tenant may have, so a tenant
// admin without a role on the installation still gets it. A failed read gives
// empty: the panel then names the reached host and says so.
func readPublicURL(ctx context.Context, cl *client.Client, tenant string) string {
	res, err := client.Call(ctx, cl, "tenant get", func(ctx context.Context) (*v1.GetTenantResponse, error) {
		return cl.Tenants.GetTenant(ctx, &v1.GetTenantRequest{Name: tenant})
	})
	if err != nil {
		return ""
	}
	return res.GetServerPublicUrl()
}

// serverHost is the address a person gives a peer to reach the server: the
// host of the installation's server.public-url when it is set, which is the
// address built for peers elsewhere. When it is unset it is the host the
// program reaches the server at, with a note that this is a guess a peer on
// another network may not be able to use, and, for a loopback or private
// address, why; through the local socket it is this computer.
func serverHost(where, public string) string {
	if u, err := url.Parse(public); err == nil && public != "" && u.Hostname() != "" {
		return u.Hostname() + " (the installation's server.public-url)"
	}
	const unset = "; the installation's server.public-url is not set, so a peer elsewhere may need another address"
	u, err := url.Parse(where)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "this computer's address (the program reached the server by its local socket" + unset + ")"
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); (ip != nil && (ip.IsLoopback() || ip.IsPrivate())) || host == "localhost" {
		kind := "a private address, reachable inside your network only"
		if host == "localhost" || ip.IsLoopback() {
			kind = "a loopback address, reachable from this computer only: a peer elsewhere needs the server's own address"
		}
		return host + " (the host this program reaches the server at; " + kind + unset + ")"
	}
	return host + " (the host this program reaches the server at" + unset + ")"
}
