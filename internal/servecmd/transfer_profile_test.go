// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestAMoveKeepsTheSourceWhenTheTargetHeldItFromAnotherReceiver guards the
// confirmation of a move as serve wires it, through the commands. The target
// gives a de-identified instance the same keyed UID and checksum through any
// of its receivers, so once a copy through a second receiver (lax, under its
// own profile lax@1) put the instances in the target, a move through xfer
// (research@1) finds them already there: the target holds them under lax's
// profile, not the one xfer would have applied (PS3.15 Annex E: a
// de-identified copy is the one its profile version made). The move ends
// partial with nothing confirmed and no delete, and the source keeps every
// instance.
func TestAMoveKeepsTheSourceWhenTheTargetHeldItFromAnotherReceiver(t *testing.T) {
	x := newTransferServe(t)
	cli, from, to := x.cli, x.from, x.to
	doc := filepath.Join(t.TempDir(), "lax.json")
	if err := os.WriteFile(doc, []byte(`{"bases":["annex-e/basic:2026d"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cli("profile", "create", to, "lax", "--document", doc, "--note", "another profile")
	cli("receiver", "add", to, "lax", "--type", "job", "--storage", "main", "--profile", "lax@1", "--quiet-period", "5s", "--enabled")

	cli("transfer", "create", from, x.patient, "--to", to, "--via", "lax", "--reason", "a copy through the other receiver")
	if tr := x.waitTransfer(t, x.lastTransfer(t)); tr.Transfer.Job.State != "JOB_STATE_DONE" || tr.Transfer.Items.Confirmed != x.count {
		t.Fatalf("the copy through lax ended %+v, want done with %s confirmed\n%s", tr.Transfer, x.count, x.child.logText())
	}

	cli("transfer", "create", from, x.patient, "--to", to, "--via", "xfer", "--move", "--reason", "study belongs to the trial in dstb", "--yes")
	tr := x.waitTransfer(t, x.lastTransfer(t))
	if tr.Transfer.Job.State != "JOB_STATE_PARTIAL" || tr.Transfer.Items.Confirmed != "" && tr.Transfer.Items.Confirmed != "0" ||
		tr.Transfer.Items.Failed != x.count || tr.Transfer.Delete != "" {
		t.Fatalf("the move through xfer ended %+v, want partial with nothing confirmed, %s failed and no delete\n%s", tr.Transfer, x.count, x.child.logText())
	}
	var src struct {
		Patients []struct {
			Instances string `json:"instanceCount"`
		} `json:"patients"`
	}
	if err := json.Unmarshal([]byte(cli("catalog", "patients", from, "--json")), &src); err != nil || len(src.Patients) != 1 || src.Patients[0].Instances != x.count {
		t.Fatalf("the source's patients after the move: %v %+v, want the patient with its %s instances", err, src, x.count)
	}
}
