// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestQuarantineByCauseAndDevice guards ListQuarantinedFiles' cause and
// device filters: three held files, two of one device (different
// stations) held for no pixel template and one of another device held for
// another cause, are found by cause, by manufacturer and model in another
// case, and by station; the record answers its device to a reader; a
// masked key is answered no device and is refused a device filter, while
// a cause filter, a fixed word of the server's, stays open to it.
func TestQuarantineByCauseAndDevice(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	f.receiving(t)
	hold := func(cause string, d tenant.Device) string {
		id := f.newID()
		q := tenant.QuarantinedFile{ID: id, Reason: tenant.QuarantineDeidFailed, Receiver: "scanner1", Details: map[string]string{"cause": cause},
			Size: 10, SOPClassUID: "1.2.840.10008.5.1.4.1.1.3.1", Incoming: "q/" + id, ContentKept: true, Quarantined: f.now(), Device: d}
		if _, err := f.pipelineOf("lab1").HoldFiles(ctx, []tenant.QuarantinedFile{q}, nil); err != nil {
			t.Fatal(err)
		}
		return id
	}
	room1 := hold("no_pixel_template", tenant.DeviceOf("SonoSite, Inc.", "Turbo", "Room 1"))
	room2 := hold("no_pixel_template", tenant.DeviceOf("SonoSite, Inc.", "Turbo", "Room 2"))
	other := hold("pixels_too_large", tenant.DeviceOf("ACME", "Scan One", ""))
	list := func(c caller, r *v1.ListQuarantinedFilesRequest) outcome {
		r.Tenant = "lab1"
		return call(f.as(c).quarantine.ListQuarantinedFiles, r)
	}
	ids := func(o outcome) map[string]bool {
		out := map[string]bool{}
		for _, q := range o.res.(*v1.ListQuarantinedFilesResponse).GetFiles() {
			out[q.GetId()] = true
		}
		return out
	}
	for name, c := range map[string]struct {
		req  *v1.ListQuarantinedFilesRequest
		want []string
	}{
		"by cause":            {&v1.ListQuarantinedFilesRequest{Cause: "no_pixel_template"}, []string{room1, room2}},
		"by device, any case": {&v1.ListQuarantinedFilesRequest{DeviceManufacturer: "SONOSITE, INC. ", DeviceModel: "turbo"}, []string{room1, room2}},
		"by station":          {&v1.ListQuarantinedFilesRequest{DeviceStation: "room 2"}, []string{room2}},
		"by cause and device": {&v1.ListQuarantinedFilesRequest{Cause: "pixels_too_large", DeviceModel: "Scan One"}, []string{other}},
		"a cause none has":    {&v1.ListQuarantinedFilesRequest{Cause: "no_profile"}, nil},
		"a device none is":    {&v1.ListQuarantinedFilesRequest{DeviceManufacturer: "Zeta"}, nil},
	} {
		o := list(f.lab1Reader, c.req)
		if o.err != nil {
			t.Fatalf("%s: %v", name, o.err)
		}
		got := ids(o)
		if len(got) != len(c.want) {
			t.Errorf("%s: %d files, want %d", name, len(got), len(c.want))
		}
		for _, id := range c.want {
			if !got[id] {
				t.Errorf("%s: %s not listed", name, id)
			}
		}
	}
	if o := list(f.lab1Reader, &v1.ListQuarantinedFilesRequest{Cause: "No Such"}); o.code() != connect.CodeInvalidArgument {
		t.Errorf("a cause not of the form: %v", o.code())
	}
	read := mustCall[*v1.GetQuarantinedFileResponse](t, "get", call(f.as(f.lab1Reader).quarantine.GetQuarantinedFile,
		&v1.GetQuarantinedFileRequest{Tenant: "lab1", Id: room1})).GetFile()
	if read.GetDeviceManufacturer() != "sonosite, inc." || read.GetDeviceModel() != "turbo" || read.GetDeviceStation() != "room 1" {
		t.Errorf("the record's device to a reader: %v", read)
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	f.run(t, []tcase{
		{name: "a device filter from a masked key", as: masked, call: func(c clients) outcome {
			return call(c.quarantine.ListQuarantinedFiles, &v1.ListQuarantinedFilesRequest{Tenant: "lab1", DeviceStation: "room 1"})
		}, code: connect.CodePermissionDenied, audit: maskedRefusal()},
		{name: "a cause filter from a masked key", as: masked, call: func(c clients) outcome {
			return call(c.quarantine.ListQuarantinedFiles, &v1.ListQuarantinedFilesRequest{Tenant: "lab1", Cause: "no_pixel_template"})
		}, check: func(t *testing.T, o outcome) {
			files := o.res.(*v1.ListQuarantinedFilesResponse).GetFiles()
			if len(files) != 2 {
				t.Errorf("%d files", len(files))
			}
			for _, q := range files {
				if q.GetDeviceManufacturer() != "" || q.GetDeviceModel() != "" || q.GetDeviceStation() != "" {
					t.Errorf("a masked key was answered a device: %v", q)
				}
			}
		}},
	})
}
