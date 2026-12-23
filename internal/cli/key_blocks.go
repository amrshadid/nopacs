// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// blocksExplained is what the two commands of blocks say a block is, why
// it starts and what lifting it does, so each command's help stands alone.
const blocksExplained = `A block is how the server stops a caller that keeps failing. An address that
sends keys that are no good, twice access.failure-limit times within
access.failure-window, is blocked for access.block-time (15 minutes by
default): anything from it but a value of a key's exact form is refused at
once, so a good key behind a shared address (NAT, a proxy, an assistant's
gateway) still works. A good key refused for its grants as often is blocked
the same way, and every request with it is refused. An IPv6 address is
counted, and blocked, by its /64 network. Blocks are held in the memory of
the server that answers: a restart ends them all, and each server of an
installation holds its own.`

// newKeyBlocks builds "key blocks".
func (a *app) newKeyBlocks() *cobra.Command {
	return &cobra.Command{
		Use:   "blocks",
		Short: "List the addresses and keys blocked for failed calls",
		Long: `List the addresses and keys the server blocks now for failed calls, the one
blocked last first: what is blocked, since when and until when. At most 1000
are listed; the count of all is printed after them.

` + blocksExplained + `

"nopacs key unblock" lifts one block before its time; "nopacs audit list
--outcome refused" says why the calls were refused. Needs admin on the
installation. With --json the whole answer is written to standard output.`,
		Example: `  nopacs key blocks
  nopacs key blocks --json`,
		Args: exactArgs(0),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListBlocksResponse, error) {
				return c.Access.ListBlocks(ctx, &v1.ListBlocksRequest{})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				if len(res.GetBlocks()) == 0 {
					_, err := fmt.Fprintln(w, "no address or key is blocked on this server")
					return err
				}
				rows := make([][]string, 0, len(res.GetBlocks()))
				for _, b := range res.GetBlocks() {
					kind, who := blockText(b)
					rows = append(rows, []string{kind, who, a.when(b.GetBlockedTime()), a.when(b.GetUntilTime())})
				}
				if err := output.Table(w, a.style(), []string{"KIND", "BLOCKED", "SINCE", "UNTIL"}, rows); err != nil {
					return err
				}
				if more := res.GetTotal() - int64(len(res.GetBlocks())); more > 0 {
					_, err := fmt.Fprintf(w, "%s blocks in all; %s more not listed\n", strconv.FormatInt(res.GetTotal(), 10), strconv.FormatInt(more, 10))
					return err
				}
				return nil
			})
		}),
	}
}

// newKeyUnblock builds "key unblock".
func (a *app) newKeyUnblock() *cobra.Command {
	return &cobra.Command{
		Use:   "unblock <address | key-id>",
		Short: "Lift the block of an address or a key before its time",
		Long: `Lift one block before access.block-time has passed: the block of an address
(an IPv4 address, an IPv6 address or its /64 network), or of a key by its
id. An argument with a "." or a ":" is an address; any other is a key id.

` + blocksExplained + `

Lifting ends the block and forgets the failed calls counted against the
address or key, so its next refusal starts a new count. It changes nothing
else: a key that is revoked, expired or suspended stays so, and one refused by
its network rules is still refused. If the caller keeps failing it is blocked
again. Lift a block when the cause is fixed, such as a client that was given
a wrong key; "nopacs key blocks" lists them.

Needs admin on the installation, and a person's key: a masked key may not
lift a block. The lift is audited, with the key that made it, what was
blocked and the block's times, before it is lifted: if the audit log cannot
be written, nothing is lifted.`,
		Example: `  nopacs key unblock 203.0.113.7
  nopacs key unblock 2001:db8:1:2::/64
  nopacs key unblock k8Zp2QvXn5Rt`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			req := &v1.LiftBlockRequest{}
			if strings.ContainsAny(args[0], ".:") {
				req.Address = args[0]
			} else {
				if err := checkKeyID(args[0]); err != nil {
					return err
				}
				req.KeyId = args[0]
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.LiftBlockResponse, error) {
				return c.Access.LiftBlock(ctx, req)
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				kind, who := blockText(res.GetBlock())
				_, err := fmt.Fprintf(w, "%s %s unblocked (blocked since %s, until %s)\n", kind, output.Clean(who),
					a.when(res.GetBlock().GetBlockedTime()), a.when(res.GetBlock().GetUntilTime()))
				return err
			})
		}),
	}
}

// blockText returns a block's kind and what it blocks, as the commands
// print them.
func blockText(b *v1.Block) (kind, who string) {
	switch b.GetKind() {
	case v1.BlockKind_BLOCK_KIND_ADDRESS:
		return "address", b.GetAddress()
	case v1.BlockKind_BLOCK_KIND_KEY:
		return "key", b.GetKeyId()
	}
	return "unknown", ""
}
