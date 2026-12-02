package tui

import (
	"slices"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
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

// newBlockFlow reads the tenant's DICOM senders, which a C-MOVE and a
// commitment's report go to, then opens the block's short form.
func newBlockFlow(c *ctx, tenant string, rc *v1.Receiver, b receiverBlock) tea.Cmd {
	heading := "Change " + blockWords[b].name + " of " + clean(rc.GetName())
	return withChoices(c, tenant, heading, blockCommand(tenant, rc, b), choiceWant{dimseSenders: b != blockWorklist}, func(c *ctx, set choiceSet) screen {
		return newBlockForm(c, tenant, rc, b, set)
	})
}

// blockCommand is the command that sets the same block.
func blockCommand(tenant string, rc *v1.Receiver, b receiverBlock) string {
	return "nopacs receiver update " + clean(tenant) + " " + clean(rc.GetName()) + " " + blockWords[b].flags
}

// newBlockForm is the short form of one block, filled from what the
// receiver holds; it sends the block's path alone, and only when the block
// changed.
func newBlockForm(c *ctx, tenant string, rc *v1.Receiver, b receiverBlock, set choiceSet) screen {
	dm := rc.GetDimse()
	var fields []formField
	var intro string
	switch b {
	case blockQR:
		fields = qrFields(c, set, dm.GetQueryRetrieve())
		intro = "Who may query and retrieve the tenant's archive through this receiver, and where a C-MOVE may send. None marked removes the service."
	case blockWorklist:
		fields = wlFields(dm.GetWorklist())
		intro = "Which modalities may ask for their scheduled steps and report what they performed (MPPS), and whose stations' steps each sees. None marked removes the service."
	case blockCommitment:
		fields = commitFields(set, dm.GetCommitment())
		intro = "Who may ask the archive to take responsibility for what it sent, and where the report goes. Off removes the service."
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Change " + blockWords[b].name + " of " + clean(rc.GetName()),
		intro:   []string{intro, "The block is sent whole; nothing else of the receiver changes."},
		fields:  fields,
		verb:    "save",
		refusal: true,
		cmd:     blockCommand(tenant, rc, b),
		topic:   topicReceivers,
	}
	start := f
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		next, paths, err := receiverChanges(f, start, rc)
		if err != nil {
			return nil, err
		}
		if len(paths) == 0 {
			return nil, fault.New(fault.Invalid, "nothing changed: change a field, or esc to leave it as it is")
		}
		// A commitment block whose callers' reports could go nowhere is said
		// once; enter again saves it as it is.
		if slices.Contains(paths, "dimse.commitment") {
			if warn := commitWarning(next.GetDimse().GetCommitment(), set.senderAETs); warn != "" && f.msg != warn {
				return nil, fault.New(fault.Invalid, warn)
			}
		}
		return updateReceiver(c, f.id, tenant, next, paths, ""), nil
	}
	return f
}
