// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// tenantStore returns the store of the tenant named name, for this request,
// after making sure it is the tenant the check allowed: a tenant removed and
// created again under the same name between the check and now has another
// id, and the grant the check read was on the old one. Such a tenant, and one
// the registry or the master no longer holds, is answered as noTenant says;
// to the caller, the tenant it was allowed on is gone. A tenant that is not
// ready is Unavailable.
//
// The store is read before the master's row: a removal takes the row away
// before it unregisters the store, and a creation writes the row before it
// registers one, so a row that still has the checked id means the store read
// before it was that tenant's too.
//
// A request whose requirement was admin on the installation, though it names
// a tenant (a change of a setting the installation sets on each tenant), has
// no tenant in its Decision: its caller may act on every tenant, so the
// tenant that holds the name now is the one it acts on, and one that holds
// none is answered NotFound, as to any caller who may list every tenant.
func (c *core) tenantStore(ctx context.Context, d access.Decision, name string) (tenant.Store, error) {
	st, serr := c.reg.Store(name)
	if fault.KindOf(serr) == fault.Precondition && readsOnly(ctx, d) {
		// A moved tenant serves reads while its storages are still this
		// installation's; a fenced one serves no data (master.
		// FencedReadError). Every change is refused with the reason the
		// registry gave (master.ReadOnlyError).
		st, serr = c.reg.DataReader(name)
	}
	if fault.KindOf(serr) == fault.NotFound {
		return nil, noTenant(d)
	}
	ref, ok := d.Tenant()
	row, err := c.master.TenantByName(ctx, name)
	switch {
	case fault.KindOf(err) == fault.NotFound:
		return nil, noTenant(d)
	case err != nil:
		return nil, err
	case !ok && d.Principal().Role(master.Installation).Includes(master.RoleAdmin):
		return st, serr
	case !ok || row.ID != ref.ID:
		return nil, noTenant(d)
	}
	return st, serr
}

// readOnlyKey is the context key a plain HTTP route that only reads sets
// (readingOnly).
type readOnlyKey struct{}

// readingOnly returns ctx marked as a request that only reads, for a plain
// HTTP route (a download, a DICOMweb search or retrieval), which has no
// procedure whose contract says so.
func readingOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, readOnlyKey{}, true)
}

// readsOnly reports whether the request d decided changes nothing: a plain
// HTTP route marked by readingOnly, or a method whose contract marks it
// idempotency_level NO_SIDE_EFFECTS, as every read of the contract is. A
// method that is not marked so is held to be a change, so a read-only
// tenant refuses it.
func readsOnly(ctx context.Context, d access.Decision) bool {
	if v, _ := ctx.Value(readOnlyKey{}).(bool); v {
		return true
	}
	return noSideEffects(d.Method())
}

// noSideEffects reports whether procedure, a full procedure name such as
// "/nopacs.v1.CatalogService/ListPatients", is a method of the contract
// marked idempotency_level NO_SIDE_EFFECTS.
func noSideEffects(procedure string) bool {
	service, method, ok := strings.Cut(strings.TrimPrefix(procedure, "/"), "/")
	if !ok {
		return false
	}
	desc, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(service))
	if err != nil {
		return false
	}
	sd, ok := desc.(protoreflect.ServiceDescriptor)
	if !ok {
		return false
	}
	md := sd.Methods().ByName(protoreflect.Name(method))
	if md == nil {
		return false
	}
	opts, ok := md.Options().(*descriptorpb.MethodOptions)
	return ok && opts.GetIdempotencyLevel() == descriptorpb.MethodOptions_NO_SIDE_EFFECTS
}

// sinkFor returns the log every later record of a request on scope goes to,
// chosen once, as soon as the scope is known to be valid: nil for the
// installation, and for a tenant its store (an allowed request that concerns
// a tenant is recorded in its log, whatever its outcome). When the tenant's
// store cannot be had, the request is recorded here and its error returned:
// in the installation's log, with the tenant's name and, when the tenant is
// not ready, access.DetailRerouted. details are the request's audit details,
// which the rerouted entry keeps.
func (c *core) sinkFor(ctx context.Context, d access.Decision, scope access.Scope, details map[string]string) (tenant.Store, error) {
	if scope.IsInstallation() {
		return nil, nil
	}
	st, err := c.tenantStore(ctx, d, scope.Tenant)
	if err == nil {
		return st, nil
	}
	facts := access.Facts{TenantName: scope.Tenant}
	if fault.KindOf(err) == fault.Unavailable {
		facts.Details = make(map[string]string, len(details)+1)
		for k, v := range details {
			facts.Details[k] = v
		}
		facts.Details[access.DetailRerouted] = reroutedValue
	}
	return nil, c.failWith(d, nil, facts, err)
}
