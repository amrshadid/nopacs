// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"net/netip"
	"strings"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// Blocks is the server's blocks of failed calls, held in its memory, which
// ListBlocks and LiftBlock read and end. The server's own tables
// implement it (server.Blocks).
type Blocks interface {
	// List returns the blocks running now, the one started last first, at
	// most limit, and how many run in all.
	List(limit int) ([]access.Block, int)
	// Find returns the block of who running now, if one is.
	Find(kind access.BlockKind, who string) (access.Block, bool)
	// Lift ends the block of who running now, with the failures counted
	// against it, and reports the block it ended, if one ran.
	Lift(kind access.BlockKind, who string) (access.Block, bool)
}

// noBlocks is the Blocks of a server that counts no failed calls: none run.
type noBlocks struct{}

// List implements Blocks.
func (noBlocks) List(int) ([]access.Block, int) { return nil, 0 }

// Find implements Blocks.
func (noBlocks) Find(access.BlockKind, string) (access.Block, bool) { return access.Block{}, false }

// Lift implements Blocks.
func (noBlocks) Lift(access.BlockKind, string) (access.Block, bool) { return access.Block{}, false }

// The details of LiftBlock's audit entry: what kind of block was lifted,
// when it had started and when it would have ended by itself.
const (
	detailBlockKind  = "block_kind"
	detailBlockedAt  = "blocked_at"
	detailBlockUntil = "until"
)

// messageNoBlock answers a lift of a block that does not run now.
const messageNoBlock = "no block of this address or key runs on this server now; it may have ended by itself, or run on another server of the installation"

// ListBlocks answers the blocks of failed calls running on this server
// (access.proto, ListBlocks). It is a read: its entry is batched.
func (s accessService) ListBlocks(ctx context.Context, _ *v1.ListBlocksRequest) (*v1.ListBlocksResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.AccessServiceListBlocksProcedure)
	if err != nil {
		return nil, err
	}
	list, total := c.blocks.List(access.MaxListedBlocks)
	out := &v1.ListBlocksResponse{Blocks: make([]*v1.Block, 0, len(list)), Total: int64(total)}
	for _, b := range list {
		out.Blocks = append(out.Blocks, blockMessage(b))
	}
	c.done(d, nil)
	return out, nil
}

// LiftBlock ends one block before its time (access.proto, LiftBlock). Its
// audit entry is written to the installation's log before the block is
// lifted, as a change's entry is, never batched: a block, being in memory,
// cannot be lifted in the entry's transaction, so the entry comes first
// and a log that cannot be written lifts nothing. A block that ends by
// itself between the entry and the lift leaves an entry for a lift that
// changed nothing, the one order in which no lift goes unaudited.
func (s accessService) LiftBlock(ctx context.Context, req *v1.LiftBlockRequest) (*v1.LiftBlockResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.AccessServiceLiftBlockProcedure)
	if err != nil {
		return nil, err
	}
	if d.Masked() {
		// Lifting a block undoes a guard against guessing keys: a person's
		// decision, as a key request's is.
		return nil, c.failWith(d, nil, access.Facts{}, fault.New(fault.Denied, access.MessageMaskedDecision))
	}
	kind, who, err := blockOf(req)
	if err != nil {
		return nil, c.failWith(d, nil, access.Facts{}, err)
	}
	facts := access.Facts{Object: who, Details: map[string]string{detailBlockKind: kind.String()}}
	b, ok := c.blocks.Find(kind, who)
	if !ok {
		return nil, c.failWith(d, nil, facts, fault.New(fault.NotFound, messageNoBlock))
	}
	facts.Details[detailBlockedAt] = b.Since.UTC().Format(time.RFC3339Nano)
	facts.Details[detailBlockUntil] = b.Until.UTC().Format(time.RFC3339Nano)
	entry := d.Entry(master.OutcomeDone, "", facts)
	if err := c.master.AppendAudit(ctx, entry); err != nil {
		c.log.Error("api: the entry of a block's lift could not be written; the block was not lifted",
			"request_id", entry.RequestID, "method", entry.Method, "error", err.Error())
		return nil, c.toAPI(d, fault.New(fault.Unavailable, "the installation's audit log cannot be written now; the block was not lifted"))
	}
	if lifted, ok := c.blocks.Lift(kind, who); ok {
		b = lifted
	}
	// The line names the address lifted; a key's block is named by the
	// audit entry of the same request, since key_id here is the caller's.
	if kind == access.BlockAddress {
		c.log.Info("api: a block of failed calls was lifted", "request_id", entry.RequestID, "key_id", entry.KeyID,
			"kind", kind.String(), "address", who)
	} else {
		c.log.Info("api: a block of failed calls was lifted", "request_id", entry.RequestID, "key_id", entry.KeyID,
			"kind", kind.String())
	}
	return &v1.LiftBlockResponse{Block: blockMessage(b)}, nil
}

// blockOf reads which block a lift names: an address, written as
// access.AddressKey counts it (an IPv6 address standing for its /64
// network), or a key's id; one of the two.
func blockOf(req *v1.LiftBlockRequest) (access.BlockKind, string, error) {
	addr, id := req.GetAddress(), req.GetKeyId()
	switch {
	case addr != "" && id != "":
		return 0, "", invalid("address", "is empty with key_id: lift the block of an address or of a key")
	case id != "":
		if err := keyID("key_id", id); err != nil {
			return 0, "", err
		}
		return access.BlockKey, id, nil
	case addr == "":
		return 0, "", invalid("address", "is required, or key_id")
	}
	who, err := blockAddress(addr)
	if err != nil {
		return 0, "", err
	}
	return access.BlockAddress, who, nil
}

// maxBlockAddress bounds the address a lift is given: the longest IPv6
// network written with its bits is well under it.
const maxBlockAddress = 64

// blockAddress returns the name an address is counted under, from an IP
// address or the /64 network of an IPv6 address, or an Invalid error.
func blockAddress(s string) (string, error) {
	const rule = "is an IPv4 address, an IPv6 address or its /64 network, such as 203.0.113.7 or 2001:db8::/64, with no zone"
	if len(s) > maxBlockAddress || strings.Contains(s, "%") {
		return "", invalid("address", rule)
	}
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil || !p.Addr().Is6() || p.Addr().Is4In6() || p.Bits() != 64 {
			return "", invalid("address", rule+"; an IPv6 network is counted by its /64, so another length names no block")
		}
		return p.Masked().String(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return "", invalid("address", rule)
	}
	return access.AddressKey(a), nil
}

// blockMessage returns b as the contract answers it.
func blockMessage(b access.Block) *v1.Block {
	out := &v1.Block{BlockedTime: timestamp(b.Since), UntilTime: timestamp(b.Until)}
	switch b.Kind {
	case access.BlockAddress:
		out.Kind, out.Address = v1.BlockKind_BLOCK_KIND_ADDRESS, b.Who
	case access.BlockKey:
		out.Kind, out.KeyId = v1.BlockKind_BLOCK_KIND_KEY, b.Who
	}
	return out
}
