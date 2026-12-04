// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/hex"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
)

// This file is the list of an audit log's signed checkpoints, newest first:
// the range of entries each seals, when, the version of the installation key
// that signed it, whether retention pruned its entries, and its digest, which
// the next checkpoint names and which can be kept outside the installation to
// check the log against later. It sits under the seal's verdict.

// checkpointsPage reads a page of a log's checkpoints.
func checkpointsPage(c *ctx, owner, gen int, token string, scope *v1.Scope) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "audit checkpoints", func(ctx context.Context) (*v1.ListAuditCheckpointsResponse, error) {
			return cl.AuditSeal.ListAuditCheckpoints(ctx, &v1.ListAuditCheckpointsRequest{Scope: scope, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListAuditCheckpointsResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetCheckpoints()))
			for _, cp := range r.GetCheckpoints() {
				pruned := "no"
				if cp.GetPruned() {
					pruned = "yes"
				}
				rows = append(rows, row{cells: []string{itoa(cp.GetFromSeq()), itoa(cp.GetToSeq()), itoa(cp.GetEntries()), whenText(c, cp.GetTime()),
					itoa(int64(cp.GetKeyVersion())), pruned, hex.EncodeToString(cp.GetDigest())}, ref: cp})
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// newCheckpointList makes the list of a scope's audit checkpoints.
func newCheckpointList(c *ctx, scope *v1.Scope) (screen, tea.Cmd) {
	l := newList(c, topicAudit, "Audit checkpoints of "+scopeName(scope),
		[]column{{"FROM", 4, 10}, {"TO", 4, 10}, {"ENTRIES", 7, 8}, {"TIME", 10, 19}, {"KEY", 3, 5}, {"PRUNED", 6, 6}, {"DIGEST", 16, 64}},
		"no checkpoint yet: the log is sealed in checkpoints as entries are written")
	l.crumbText = "checkpoints"
	l.cmd = "nopacs audit checkpoints" + auditScopeFlag(scope) + "     (newest first; the digest can be kept outside to check the log later)"
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return checkpointsPage(c, l.id, l.gen, token, scope) }
	nl, cmd := l.start(c)
	return nl, cmd
}
