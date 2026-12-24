// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The settings retention reads. A server's list that does not hold one (a
// test's own list) is read as its built-in default.
const (
	settingShortenNotice = settings.RetentionShortenNotice
	settingMaxPerPass    = settings.RetentionMaxPerPass
)

// The messages of what a tenant does not have.
const (
	messageNoRule = "the tenant has no retention rule with this name"
	messageNoHold = "the tenant has no hold with this id"
)

// The keys of the details of RetentionService's entries.
const (
	detailRule        = "rule"
	detailIncludeHeld = "include_held"
	detailObserved    = "observed_time"
	detailServerTime  = "server_time"
	detailPatient     = "patient_label"
	detailChosen      = "studies_chosen"
	detailDueBefore   = "due_before"
)

// retentionService is RetentionService: a tenant's retention rules, the
// studies due under them, their disposal, the clock they are read
// against, and holds, kept in the tenant's store. A hold is placed and
// released through the tenant's hold writer (Config.Holds), which puts its
// record on every storage its target touches before its row commits, so it
// outlives a lost database.
type retentionService struct {
	nopacsv1connect.UnimplementedRetentionServiceHandler
	c *core
}

var _ nopacsv1connect.RetentionServiceHandler = retentionService{}

// retention returns st as retention's port.
func retention(st tenant.Store) (tenant.Retention, error) {
	r, ok := st.(tenant.Retention)
	if !ok {
		return nil, fault.New(fault.Internal, "api: the tenant's store keeps no retention rules")
	}
	return r, nil
}

// holdsOf returns st as the holds' port.
func holdsOf(st tenant.Store) (tenant.Holds, error) {
	h, ok := st.(tenant.Holds)
	if !ok {
		return nil, fault.New(fault.Internal, "api: the tenant's store keeps no holds")
	}
	return h, nil
}

// disposal returns st as disposal's port.
func disposal(st tenant.Store) (tenant.Disposal, error) {
	dp, ok := st.(tenant.Disposal)
	if !ok {
		return nil, fault.New(fault.Internal, "api: the tenant's store keeps no disposals")
	}
	return dp, nil
}

// ruleError gives a store's NotFound for a rule the contract's message.
func ruleError(err error) error {
	if fault.KindOf(err) == fault.NotFound {
		return fault.Wrap(fault.NotFound, err, messageNoRule)
	}
	return err
}

// tenantSetting returns the value of the setting named name on the tenant
// of st, and false when the server's list does not hold it.
func (c *core) tenantSetting(ctx context.Context, st tenant.Store, name string) (string, bool, error) {
	if _, known := c.settings.Lookup(name); !known {
		return "", false, nil
	}
	v, err := c.values().Tenant(ctx, st, name)
	return v, err == nil, err
}

// retentionNotice returns retention.shorten-notice on the tenant of st,
// tenant.DefaultShortenNotice when the server's list does not hold it.
func (c *core) retentionNotice(ctx context.Context, st tenant.Store) (time.Duration, error) {
	v, known, err := c.tenantSetting(ctx, st, settingShortenNotice)
	if err != nil || !known {
		return tenant.DefaultShortenNotice, err
	}
	d, err := settings.ParseDuration(v)
	if err != nil || d < tenant.MinShortenNotice || d > tenant.MaxShortenNotice {
		return 0, fault.New(fault.Internal, "api: the tenant's "+settingShortenNotice+" is not a notice of 1 to 365 days")
	}
	return d, nil
}

// maxPerPass returns retention.max-per-pass on the tenant of st, the most
// studies one dispose job deletes; tenant.MaxDisposeStudies when the
// server's list does not hold it.
func (c *core) maxPerPass(ctx context.Context, st tenant.Store) (int, error) {
	v, known, err := c.tenantSetting(ctx, st, settingMaxPerPass)
	if err != nil || !known {
		return tenant.MaxDisposeStudies, err
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > tenant.MaxPerPass {
		return 0, fault.New(fault.Internal, "api: the tenant's "+settingMaxPerPass+" is not a whole number of 1 to 100000")
	}
	return n, nil
}
