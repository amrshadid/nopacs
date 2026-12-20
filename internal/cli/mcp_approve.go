// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/mcp"
	"github.com/amrshadid/nopacs/internal/upload"
)

// redeemApproved spends a confirm token for change once the person behind
// the client approved it, where the client can ask them (mcp.Approver), and
// returns what the token keeps. The token is only looked at until then, so a
// question not yet answered (a 2026-07-28 client is answered the question
// and calls again with the answer) leaves the same token good for that
// call. check reads what the token keeps, refuses a change that is no longer
// what the preview showed, and gives the message the person is asked about:
// the preview in words, which must hold no secret and no value the mask
// withholds, since the client shows it outside the archive. A decline or a
// cancel spends the token, so the same preview cannot be confirmed without
// the person, and changes nothing. word starts the refusal of a token, as
// the calling tool words it.
func (t *mcpTools) redeemApproved(ctx context.Context, token, change, word string, check func(kept string) (string, error)) (string, error) {
	kept, err := t.confirms.Peek(token, change)
	if err != nil {
		return "", errors.New(word + ": " + err.Error())
	}
	message, err := check(kept)
	if err != nil {
		return "", err
	}
	answer, err := mcp.ApproverFrom(ctx).Approve(ctx, message)
	if err != nil {
		return "", err
	}
	if answer == mcp.Declined || answer == mcp.Canceled {
		_, _ = t.confirms.Redeem(token, change)
		return "", fmt.Errorf("FAILED_PRECONDITION: %w: the person %s it in the client's window; nothing was changed or sent. Preview it again only if they ask", mcp.ErrNotApproved, answer)
	}
	if kept, err = t.confirms.Redeem(token, change); err != nil {
		return "", errors.New(word + ": " + err.Error())
	}
	return kept, nil
}

// approveMessage is what the person is asked about for a change whose
// preview holds nothing to count: the tool's action in words and the
// arguments' count, never an argument's value (a path, a key's id or a
// secret could be one).
func (cc *mcpCommandCall) approveMessage() string {
	flags := make([]string, 0, len(cc.flags))
	for n := range cc.flags {
		flags = append(flags, "--"+n)
	}
	slices.Sort(flags)
	msg := fmt.Sprintf("The assistant asks to run \"nopacs %s\" with %d arguments", cc.path, len(cc.args))
	if len(flags) > 0 {
		msg += " and the flags " + strings.Join(flags, ", ")
	}
	if cc.hasDocument {
		msg += fmt.Sprintf(" and a document of %d bytes", len(cc.document))
	}
	return msg + ", which changes the archive or this computer. Approve the change?"
}

// uploadMessage is what the person is asked about for an upload: the tenant,
// the receiver and the plan's counts, never a path or a label.
func uploadMessage(tenant, receiver string, plan *upload.Plan) string {
	return fmt.Sprintf("The assistant asks to upload, to tenant %s through its receiver %s, %d studies: %d files, %d bytes, from this computer. Approve the upload?",
		tenant, receiver, len(plan.Studies), plan.Files(), plan.Bytes())
}
