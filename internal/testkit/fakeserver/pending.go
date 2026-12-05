// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// errNotServed answers the methods the contract defines and the real
// server does not serve yet, as the real server does.
var errNotServed = connect.NewError(connect.CodeUnimplemented, "no such method")

// ReclaimTenant makes a moved tenant ready again, as the real server does for
// the local operator while no import took it over: a tenant that is not moved
// is refused as a precondition, one already ready is answered as it stands,
// and a name no tenant has is not found. The fake keeps no owner records, so
// the check against them is not made.
func (h tenantHandler) ReclaimTenant(_ context.Context, req *v1.ReclaimTenantRequest) (*v1.ReclaimTenantResponse, error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	t, ok := h.s.tenants[req.GetName()]
	if !ok {
		return nil, fault.New(fault.NotFound, "no tenant has that name")
	}
	switch t.GetState() {
	case v1.TenantState_TENANT_STATE_READY:
	case v1.TenantState_TENANT_STATE_MOVED:
		t.State = v1.TenantState_TENANT_STATE_READY
	default:
		return nil, fault.New(fault.Precondition, "the tenant is not moved")
	}
	return &v1.ReclaimTenantResponse{Tenant: proto.Clone(t).(*v1.Tenant)}, nil
}
