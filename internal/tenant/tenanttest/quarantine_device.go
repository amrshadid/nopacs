// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testQuarantineDevice guards a held file's cause and device: both read
// back as written; the list filters by the cause, by each field of the
// device (a value given in another case or with padding is folded first)
// and by both at once, alone and beside another filter, and by either of two
// causes; a device that is not folded, a cause not of its form, and a
// second cause without a first, are refused as invalid.
func testQuarantineDevice(e *penv) {
	e.createReceiver("a", "store", 11112)
	held := func(cause string, d tenant.Device) tenant.QuarantinedFile {
		q := e.heldFile("a", 10, 1)
		q.Reason, q.Details, q.Device = tenant.QuarantineDeidFailed, map[string]string{"cause": cause}, d
		_, err := e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{q}, nil)
		e.ok("HoldFiles", err)
		return q
	}
	one := held("no_pixel_template", tenant.DeviceOf("SonoSite, Inc.", "Turbo", "Room 1"))
	two := held("no_pixel_template", tenant.DeviceOf("SonoSite, Inc.", "Turbo", ""))
	three := held("pixels_too_large", tenant.DeviceOf("ACME", "Scan One", "Room 1"))
	got, err := e.p.QuarantinedFile(e.ctx, one.ID)
	e.ok("QuarantinedFile", err)
	if got.Device != one.Device || got.Cause() != "no_pixel_template" {
		e.Errorf("the record reads back with device %+v and cause %q", got.Device, got.Cause())
	}
	for _, c := range []struct {
		name   string
		filter tenant.QuarantineFilter
		want   []string
	}{
		{"cause", tenant.QuarantineFilter{Cause: "no_pixel_template"}, []string{one.ID, two.ID}},
		{"manufacturer and model folded", tenant.QuarantineFilter{Device: tenant.Device{Manufacturer: " SONOSITE, INC.", Model: "turbo\x00"}}, []string{one.ID, two.ID}},
		{"station", tenant.QuarantineFilter{Device: tenant.Device{Station: "room 1"}}, []string{one.ID, three.ID}},
		{"cause and station", tenant.QuarantineFilter{Cause: "pixels_too_large", Device: tenant.Device{Station: "Room 1"}}, []string{three.ID}},
		{"with a state", tenant.QuarantineFilter{State: tenant.QuarantineHeld, Device: tenant.Device{Model: "scan one"}}, []string{three.ID}},
		{"none", tenant.QuarantineFilter{Cause: "no_profile"}, nil},
		{"either of two causes", tenant.QuarantineFilter{Cause: "no_profile", OrCauses: []string{"pixels_too_large"}}, []string{three.ID}},
		{"any of three causes", tenant.QuarantineFilter{Cause: "no_profile", OrCauses: []string{"no_pixel_template", "pixels_too_large"}}, []string{one.ID, two.ID, three.ID}},
		{"either of two causes, beside a station", tenant.QuarantineFilter{Cause: "pixels_too_large", OrCauses: []string{"no_pixel_template"},
			Device: tenant.Device{Station: "room 1"}}, []string{one.ID, three.ID}},
	} {
		list, _, err := e.p.ListQuarantined(e.ctx, c.filter, master.Page{Limit: 10})
		e.ok("ListQuarantined "+c.name, err)
		ids := map[string]bool{}
		for _, q := range list {
			ids[q.ID] = true
		}
		if len(ids) != len(c.want) {
			e.Errorf("%s: %d records, want %d", c.name, len(ids), len(c.want))
		}
		for _, id := range c.want {
			if !ids[id] {
				e.Errorf("%s: %s not listed", c.name, id)
			}
		}
	}
	_, _, err = e.p.ListQuarantined(e.ctx, tenant.QuarantineFilter{Cause: "Not A Cause"}, master.Page{Limit: 10})
	e.wantKind("a cause not of its form", err, fault.Invalid)
	_, _, err = e.p.ListQuarantined(e.ctx, tenant.QuarantineFilter{OrCauses: []string{"no_profile"}}, master.Page{Limit: 10})
	e.wantKind("a second cause without a first", err, fault.Invalid)
	bad := e.heldFile("a", 10, 2)
	bad.Device = tenant.Device{Manufacturer: "Not Folded"}
	_, err = e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{bad}, nil)
	e.wantKind("a device not folded", err, fault.Invalid)
}
