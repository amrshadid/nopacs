// SPDX-License-Identifier: Apache-2.0

package keyrotate

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/master"
)

// remedies say, by kind, what a person does about a value the key file does
// not open, with the server started: a value nobody can open is of no use to
// the server either, so it is given again or what holds it is removed, and
// no rotation waits for it longer than that takes.
var remedies = map[master.SealedKind]string{ //nolint:gosec // G101: command lines for a person to read, not credentials.
	master.SealedTenantAddress: "tenant address: nothing gives it again; bring back the key file that opens it, or restore a backup",
	master.SealedTenantSecret:  "tenant secret: nothing gives it again; bring back the key file that opens it, or restore a backup",
	master.SealedStorageSecret: "storage secret: nopacs storage update TENANT NAME --access-key-id ID --credential-file FILE",
	master.SealedSenderCredential: "sender credential: nopacs sender update TENANT NAME --credential-file FILE, " +
		"or nopacs sender delete TENANT NAME",
	master.SealedNodeCredential: "node credential: nopacs node update TENANT NAME --credential-file FILE, " +
		"or nopacs node delete TENANT NAME",
	master.SealedWebhookCredential: "webhook credential: nopacs webhook update TENANT NAME --credential-file FILE, " +
		"or nopacs webhook delete TENANT NAME",
	master.SealedWebhookSecret: "webhook secret: nopacs webhook rotate TENANT NAME --overlap 0s, and give its receiver the new secret, " +
		"or nopacs webhook delete TENANT NAME (@installation for TENANT when it is the installation's)",
	master.SealedBackupSecret: "backup secret: nopacs backup bucket set --access-key-id ID --credential-file FILE, " +
		"or nopacs backup bucket delete once backup.interval is 0",
	master.SealedRetrieveSelection: "retrieve selection: nopacs job cancel TENANT JOB; nothing to do when the server, once started, has ended the job by itself",
	master.SealedCommitmentRequest: "commitment request: nothing to do; the server ends it as undelivered when its report is due, or a day later when its receiver is disabled",
	master.SealedWorklistStep: "worklist step: nopacs worklist update TENANT STEP --file STEP.json, " +
		"or nopacs worklist cancel TENANT STEP, after which it is removed once worklist.keep has passed, as one that ended is",
}

// note takes a value the key file does not open into the report, of the
// tenant with the row given, or of the installation.
func (r *Report) note(where string, kind master.SealedKind, row master.Tenant) {
	r.Unopened = append(r.Unopened, where)
	if what := remedies[kind]; !slices.Contains(r.Remedies, what) {
		r.Remedies = append(r.Remedies, what)
	}
	if row.State.ReadOnly() && !slices.Contains(r.ReadOnly, row.Name) {
		r.ReadOnly = append(r.ReadOnly, row.Name)
	}
}

// WhatToDo says what a person does about the values that do not open, a
// line each, in order; none when every one opens. A change in a tenant that
// is read only is refused, so what makes it one that takes changes, or takes
// it out of the rotation, comes first.
func (r Report) WhatToDo() []string {
	if len(r.Remedies) == 0 {
		return nil
	}
	lines := []string{"Start the server."}
	for _, name := range r.ReadOnly {
		lines = append(lines,
			"First, tenant "+name+" is read only, moved to or fenced by another installation, and refuses every change below:",
			"  nopacs tenant reclaim "+name+", on the server's machine, when its storages are still this installation's",
			"  or nopacs tenant delete "+name+" --yes, when another installation has it now: its database and files stay, and no rotation waits for it")
	}
	lines = append(lines, "For each value named above, by its kind:")
	for _, what := range r.Remedies {
		lines = append(lines, "  "+what)
	}
	return append(lines, "Then stop the server and run nopacs-server key rotate.")
}
