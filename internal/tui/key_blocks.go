// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
)

// This file is the panel of blocks: the addresses and keys the server
// refuses for a while because they kept failing, and the key that lifts one
// before its time, for a caller blocked by mistake (a client given a wrong
// key, fixed since) who would otherwise wait out the block or the server's
// restart.

// blockColumns are the columns of the blocks: what is blocked, since when
// and until when.
var blockColumns = []column{{"KIND", 7, 7}, {"BLOCKED", 12, 40}, {"SINCE", 10, 16}, {"UNTIL", 10, 16}}

// blocksEmpty says what a block is, for a panel with none.
const blocksEmpty = "no address or key is blocked on this server. An address that sends keys that are no good, or a key refused for its grants, twice access.failure-limit times within access.failure-window, is blocked for access.block-time; it would be listed here."

// maskedBlockRefusal is what a masked key is told when it would lift a
// block: the server refuses it too.
const maskedBlockRefusal = "a masked key may not lift a block: lifting one undoes a guard against guessing keys, a person's decision"

// blockRow is one block as a row.
func blockRow(b *v1.Block, c *ctx) row {
	kind, who := "address", b.GetAddress()
	if b.GetKind() == v1.BlockKind_BLOCK_KIND_KEY {
		kind, who = "key", b.GetKeyId()
	}
	return row{cells: []string{kind, clean(who), whenText(c, b.GetBlockedTime()), whenText(c, b.GetUntilTime())}, ref: b}
}

// blocksPage asks for the blocks running now: one answer, at most 1000.
func blocksPage(c *ctx, owner, gen int) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "key blocks", func(ctx context.Context) (*v1.ListBlocksResponse, error) {
			return cl.Access.ListBlocks(ctx, &v1.ListBlocksRequest{})
		})
		return answer(res, err, func(r *v1.ListBlocksResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetBlocks()))
			for _, b := range r.GetBlocks() {
				rows = append(rows, blockRow(b, c))
			}
			return pageMsg{gen: gen, rows: rows}
		})
	})
}

// newBlockList makes the panel of blocks, the one started last first, with
// what a block is and what lifting it does under the table, and the key
// that lifts the selected one.
func newBlockList(c *ctx) (screen, tea.Cmd) {
	l := newList(c, topicKeys, "Blocks of failed calls", blockColumns, blocksEmpty)
	l.cmd = "nopacs key blocks"
	l.openWhat = "lift"
	l.paneRows, l.pane = 7, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		b, _ := sel.ref.(*v1.Block)
		_, who := blockText(b)
		return paneCard(c, l.paneRoom(c), "Block of "+clean(who), []pair{
			{"Why", "it failed twice access.failure-limit times within access.failure-window"},
			{"Since", whenText(c, b.GetBlockedTime())},
			{"Ends", whenText(c, b.GetUntilTime()) + " by itself, or at the server's restart"},
			{"Lift", "enter: ends it now and forgets its failed calls; a revoked or expired key stays so"},
		})
	}
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd { return blocksPage(c, l.id, l.gen) }
	lift := func(c *ctx, self screen, ref any) tea.Cmd {
		if c.acc != nil && c.acc.maskedKey() {
			return say(maskedBlockRefusal)
		}
		b, _ := ref.(*v1.Block)
		return liftBlock(c, self.sid(), b)
	}
	l.open = func(c *ctx, self listScreen, r row) tea.Cmd { return lift(c, self, r.ref) }
	l.actions = []action{{key: "l", help: "lift the block", group: "Change", needsRow: true, do: lift}}
	nl, cmd := l.start(c)
	return nl, cmd
}

// blockText returns a block's kind and what it blocks.
func blockText(b *v1.Block) (kind, who string) {
	if b.GetKind() == v1.BlockKind_BLOCK_KIND_KEY {
		return "key", b.GetKeyId()
	}
	return "address", b.GetAddress()
}

// liftBlock lifts one block and says so; it asks nothing first, since a
// caller that fails again is blocked again.
func liftBlock(c *ctx, owner int, b *v1.Block) tea.Cmd {
	cl := c.client
	req := &v1.LiftBlockRequest{Address: b.GetAddress(), KeyId: b.GetKeyId()}
	kind, who := blockText(b)
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "key unblock", func(ctx context.Context) (*v1.LiftBlockResponse, error) {
			return cl.Access.LiftBlock(ctx, req)
		})
		return answer(res, err, func(*v1.LiftBlockResponse) tea.Msg {
			return actionDoneMsg{note: kind + " " + clean(who) + " unblocked; if it keeps failing, it is blocked again"}
		})
	})
}

// blocksAction is the action of the keys list that opens the panel of
// blocks, offered to a caller who may list them.
func blocksAction(c *ctx) []action {
	p, ok := placeByID("keys/blocks")
	if !ok || !p.need.allows(c.acc, "") {
		return nil
	}
	return []action{{key: "b", help: "blocked addresses and keys", do: func(c *ctx, _ screen, _ any) tea.Cmd {
		return openPlace(c, p, placeArgs{})
	}}}
}
