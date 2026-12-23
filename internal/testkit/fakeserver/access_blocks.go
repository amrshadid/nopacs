// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"net/netip"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// AddBlock puts a block of failed calls, as the real server holds one after
// twice the limit of refusals, so a test can list and lift it. The block
// added last is listed first.
func (s *Server) AddBlock(b *v1.Block) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blocks = slices.Insert(s.blocks, 0, proto.CloneOf(b))
}

// ListBlocks answers the blocks AddBlock put, the one added last first.
func (h accessHandler) ListBlocks(_ context.Context, _ *v1.ListBlocksRequest) (*v1.ListBlocksResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	out := &v1.ListBlocksResponse{Total: int64(len(s.blocks))}
	for _, b := range s.blocks {
		out.Blocks = append(out.Blocks, proto.CloneOf(b))
	}
	return out, nil
}

// LiftBlock removes the block of an address or a key, as the real server
// does: one of the two named, an address that is an IP address or an IPv6
// /64, a block that is not held not found.
func (h accessHandler) LiftBlock(_ context.Context, req *v1.LiftBlockRequest) (*v1.LiftBlockResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	addr, id := req.GetAddress(), req.GetKeyId()
	switch {
	case (addr == "") == (id == ""):
		return nil, fault.New(fault.Invalid, "name the block by address or by key id, one of the two")
	case addr != "":
		if _, err := netip.ParseAddr(addr); err != nil {
			if p, perr := netip.ParsePrefix(addr); perr != nil || p.Bits() != 64 {
				return nil, fault.New(fault.Invalid, "address is an IPv4 address, an IPv6 address or its /64 network")
			}
		}
	}
	for i, b := range s.blocks {
		if (addr != "" && b.GetAddress() == addr) || (id != "" && b.GetKeyId() == id) {
			s.blocks = slices.Delete(s.blocks, i, i+1)
			return &v1.LiftBlockResponse{Block: b}, nil
		}
	}
	return nil, fault.New(fault.NotFound, "no block of this address or key runs on this server now")
}
