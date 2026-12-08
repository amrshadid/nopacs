// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// rejectionULID is an id of the rejections' form that no rejection has.
const rejectionULID = "01kc0000000000000000000000"

// testListRejections guards ListRejections: the refusals of every catalog
// method, an empty tenant answered with an empty list in its log, a page
// token another list made refused, and a masked key answered NotFound, as
// for a tenant with no rejection it may see.
func testListRejections(t *testing.T) {
	d := newCatalogData(t)
	d.refusals(t, "ListRejections", func(c clients, tenant string) outcome {
		return call(c.rejections.ListRejections, &v1.ListRejectionsRequest{Tenant: tenant})
	})
	masked, _ := d.f.maskedKey(d.f.onTenant("lab1", master.RoleReader))
	d.f.run(t, []tcase{
		{name: "none", as: d.f.lab1Reader, call: func(c clients) outcome {
			return call(c.rejections.ListRejections, &v1.ListRejectionsRequest{Tenant: "lab1"})
		}, audit: inTenant("lab1", master.OutcomeDone), check: func(t *testing.T, o outcome) {
			if r := o.res.(*v1.ListRejectionsResponse); len(r.GetRejections()) != 0 || r.GetNextPageToken() != "" {
				t.Errorf("an empty tenant answered %v", r)
			}
		}},
		{name: "a token another list made", as: d.f.lab1Reader, code: connect.CodeInvalidArgument, call: func(c clients) outcome {
			return call(c.rejections.ListRejections, &v1.ListRejectionsRequest{Tenant: "lab1", PageToken: "bm90LWEtY3Vyc29y"}) // #nosec G101 -- a page token of another list, not a credential.
		}},
		{name: "a masked key", as: masked, code: connect.CodeNotFound, msg: "no rejection", call: func(c clients) outcome {
			return call(c.rejections.ListRejections, &v1.ListRejectionsRequest{Tenant: "lab1"})
		}},
	})
}

// testGetRejection guards GetRejection: the refusals of every catalog
// method, an id of another form or one no rejection has answered NotFound,
// a page token that is not a place refused, and a masked key answered
// NotFound.
func testGetRejection(t *testing.T) {
	d := newCatalogData(t)
	d.refusals(t, "GetRejection", func(c clients, tenant string) outcome {
		return call(c.rejections.GetRejection, &v1.GetRejectionRequest{Tenant: tenant, Id: rejectionULID})
	})
	masked, _ := d.f.maskedKey(d.f.onTenant("lab1", master.RoleReader))
	get := func(id, token string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.rejections.GetRejection, &v1.GetRejectionRequest{Tenant: "lab1", Id: id, PageToken: token})
		}
	}
	d.f.run(t, []tcase{
		{name: "an id of another form", as: d.f.lab1Reader, call: get("nope", ""), code: connect.CodeNotFound, msg: "no rejection"},
		{name: "an id no rejection has", as: d.f.lab1Reader, call: get(rejectionULID, ""), code: connect.CodeNotFound, msg: "no rejection"},
		{name: "a token that is no place", as: d.f.lab1Reader, call: get(rejectionULID, "x"), code: connect.CodeInvalidArgument, msg: "page_token"},
		{name: "a masked key", as: masked, call: get(rejectionULID, ""), code: connect.CodeNotFound, msg: "no rejection"},
	})
}

// testUndoRejection guards UndoRejection: a reader refused, a reason
// required, an id no rejection has answered NotFound, and a masked writer
// answered NotFound.
func testUndoRejection(t *testing.T) {
	d := newCatalogData(t)
	d.refusals(t, "UndoRejection", func(c clients, tenant string) outcome {
		return call(c.rejections.UndoRejection, &v1.UndoRejectionRequest{Tenant: tenant, Id: rejectionULID, Reason: "x"})
	})
	writer, _ := d.f.key(d.f.onTenant("lab1", master.RoleWriter))
	masked, _ := d.f.maskedKey(d.f.onTenant("lab1", master.RoleWriter))
	undo := func(id, reason string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.rejections.UndoRejection, &v1.UndoRejectionRequest{Tenant: "lab1", Id: id, Reason: reason})
		}
	}
	d.f.run(t, []tcase{
		{name: "a reader", as: d.f.lab1Reader, call: undo(rejectionULID, "x"), code: connect.CodePermissionDenied},
		{name: "no reason", as: writer, call: undo(rejectionULID, ""), code: connect.CodeInvalidArgument, msg: "reason"},
		{name: "an id no rejection has", as: writer, call: undo(rejectionULID, "x"), code: connect.CodeNotFound, msg: "no rejection"},
		{name: "a masked writer", as: masked, call: undo(rejectionULID, "x"), code: connect.CodeNotFound, msg: "no rejection"},
	})
}
