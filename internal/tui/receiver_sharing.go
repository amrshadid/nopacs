// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file is what the program says of DICOM receivers that share a port,
// told apart by the AE title a caller calls.

// receiversMsg holds the tenant's receivers, read for a receiver's screen to
// name those that share its port.
type receiversMsg struct{ all []*v1.Receiver }

// readBeside reads the tenant's receivers for a receiver's screen. A read that
// fails says nothing: the screen shows the receiver all the same.
func readBeside(c *ctx, owner int, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		var out receiversMsg
		token := ""
		for range choicePages {
			res, err := client.Call(ctx, cl, "receiver list", func(ctx context.Context) (*v1.ListReceiversResponse, error) {
				return cl.Receivers.ListReceivers(ctx, &v1.ListReceiversRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
			})
			if err != nil {
				return receiversMsg{}
			}
			out.all = append(out.all, res.GetReceivers()...)
			if token = res.GetNextPageToken(); token == "" {
				break
			}
		}
		return out
	})
}

// sharedPorts are the ports a DICOM receiver may share, as the port's picker
// offers them: the allotted ones held by receivers with the address and TLS files of d,
// the receiver changed, or with none for a receiver being added, whose form
// asks for neither. The server refuses any other while both are enabled.
func sharedPorts(pc portChoice, d *v1.DimseReceiver) []pickItem {
	var out []pickItem
	differs := map[int32]bool{}
	seen := map[int32]bool{}
	for _, r := range pc.receivers {
		if o := r.GetDimse(); o != nil && o.GetPort() != d.GetPort() && (o.GetBindAddress() != d.GetBindAddress() || !proto.Equal(o.GetTls(), d.GetTls())) {
			differs[o.GetPort()] = true
		}
	}
	for _, r := range pc.receivers {
		o := r.GetDimse()
		if o == nil || !pc.ranges.Contains(int(o.GetPort())) || o.GetPort() == d.GetPort() || differs[o.GetPort()] || seen[o.GetPort()] {
			continue
		}
		seen[o.GetPort()] = true
		at := &v1.Receiver{Type: &v1.Receiver_Dimse{Dimse: o}}
		out = append(out, pickItem{word: itoa(int64(o.GetPort())), desc: "shared with " + output.PortSharers(at, pc.receivers) + ": the AE title must differ"})
	}
	return out
}
