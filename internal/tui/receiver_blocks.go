// SPDX-License-Identifier: Apache-2.0

package tui

import (
	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// This file holds the short forms that change one block of a DICOM
// receiver, each opened by its own key on the receiver's screen: the
// Query/Retrieve block (PS3.4 Annex C), the worklist and MPPS (Annexes K and
// F) and the storage commitment (Annex J). Each sends its own path alone
// (dimse.query_retrieve, dimse.worklist, dimse.commitment), so a change of
// one never touches another or the receiver's other fields. None is offered
// to a masked key, which the server refuses a block.

// receiverBlock is one block a short form changes.
type receiverBlock int

// The blocks of a DICOM receiver.
const (
	blockQR receiverBlock = iota
	blockWorklist
	blockCommitment
)

// blockWords name each block in a heading and its command's flags.
var blockWords = map[receiverBlock]struct{ name, flags string }{
	blockQR:         {"Query/Retrieve", "--qr-find --qr-move --qr-caller TITLE@CIDR --qr-destination SENDER (--no-qr removes it)"},
	blockWorklist:   {"worklist and MPPS", "--wl-find --wl-mpps --wl-caller TITLE@CIDR=STATIONS (--no-wl removes it)"},
	blockCommitment: {"storage commitment", "--commit-caller TITLE@CIDR --commit-destination SENDER --commit-wait 10s (--no-commit removes it)"},
}

// blockActionsOf are a receiver screen's keys of its blocks: Q, W and M, an
// admin's on the tenant, never a masked key's.
func blockActionsOf(tenant string) []action {
	act := func(key, help string, b receiverBlock) action {
		return action{key: key, help: help, group: "Answers", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			rc, _ := ref.(*v1.Receiver)
			if rc.GetDimse() == nil {
				return say("only a DICOM receiver answers " + blockWords[b].name)
			}
			return newBlockFlow(c, tenant, rc, b)
		}}
	}
	return []action{act("Q", "Query/Retrieve", blockQR), act("W", "worklist", blockWorklist), act("M", "commitment", blockCommitment)}
}

// blockCommand is the command that sets the same block.
func blockCommand(tenant string, rc *v1.Receiver, b receiverBlock) string {
	return "nopacs receiver update " + shellArg(tenant) + " " + shellArg(rc.GetName()) + " " + blockWords[b].flags
}
