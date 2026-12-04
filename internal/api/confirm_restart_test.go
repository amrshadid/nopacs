// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestConfirmTokenAfterRestart guards a confirm token that made a delete or an
// edit: sent again after the server restarted over the same databases, it
// must never make a second correction. The process remembers which tokens it
// used only in memory, so what stops a reuse is the store's record of the
// correction: a repeat is answered with the correction the token made, or
// refused, and the catalog holds one correction either way.
func TestConfirmTokenAfterRestart(t *testing.T) {
	t.Parallel()
	c := newCorrectionArchive(t)
	list := func() int {
		res := mustCall[*v1.ListCorrectionsResponse](t, "list", call(c.as(c.lab1Admin).corrections.ListCorrections,
			&v1.ListCorrectionsRequest{Tenant: "lab1"}))
		return len(res.GetCorrections())
	}
	edit := func(confirm string, validate bool) outcome {
		return editCall(&v1.EditRequest{Target: patientTarget(c.other), Changes: nameChange("Anon^One"), Reason: "typed wrongly",
			Confirm: confirm, ValidateOnly: validate})(c.as(c.lab1Admin))
	}
	prev := mustCall[*v1.EditResponse](t, "edit preview", edit("", true))
	confirmEdit := prev.GetPreview().GetConfirm()
	made := mustCall[*v1.EditResponse](t, "edit", edit(confirmEdit, false)).GetCorrection().GetId()

	dprev := mustCall[*v1.DeleteResponse](t, "delete preview", deleteCall(patientTarget(c.patient), "consent withdrawn", "", true)(c.as(c.lab1Admin)))
	confirmDelete := dprev.GetPreview().GetConfirm()
	madeDelete := mustCall[*v1.DeleteResponse](t, "delete", deleteCall(patientTarget(c.patient), "consent withdrawn", confirmDelete, false)(c.as(c.lab1Admin))).GetCorrection().GetId()
	c.flush()
	before := list()

	c.serve()

	o := edit(confirmEdit, false)
	if o.err == nil {
		if got := o.res.(*v1.EditResponse).GetCorrection().GetId(); got != made {
			t.Errorf("an edit's token sent again after a restart made correction %s, the first %s", got, made)
		}
	} else if code := connect.CodeOf(o.err); code != connect.CodeFailedPrecondition && code != connect.CodeNotFound {
		t.Errorf("an edit's token sent again after a restart is answered %v", o.err)
	}
	o = deleteCall(patientTarget(c.patient), "consent withdrawn", confirmDelete, false)(c.as(c.lab1Admin))
	if o.err == nil {
		if got := o.res.(*v1.DeleteResponse).GetCorrection().GetId(); got != madeDelete {
			t.Errorf("a delete's token sent again after a restart made correction %s, the first %s", got, madeDelete)
		}
	} else if code := connect.CodeOf(o.err); code != connect.CodeFailedPrecondition && code != connect.CodeNotFound {
		t.Errorf("a delete's token sent again after a restart is answered %v", o.err)
	}
	c.flush()
	if after := list(); after != before {
		t.Errorf("the tenant holds %d corrections after the repeats, %d before: a token made a second one", after, before)
	}
}
