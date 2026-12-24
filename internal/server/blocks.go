// SPDX-License-Identifier: Apache-2.0

package server

import (
	"cmp"
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
)

// Blocks is the server's tables of failed calls: by address and by key. The
// front step counts and blocks through it, and an installation's admin
// lists and lifts its blocks through the API, which is why it is made
// apart from the server and handed to both (Config.Blocks). Its methods
// are safe for concurrent use.
type Blocks struct {
	addresses *failureTable
	keys      *failureTable
	now       func() time.Time
}

// NewBlocks returns empty tables, each bounded as the front step bounds
// them, read against the clock now (time.Now when nil).
func NewBlocks(now func() time.Time) *Blocks {
	if now == nil {
		now = time.Now
	}
	return &Blocks{addresses: newFailureTable(maxTrackedAddresses), keys: newFailureTable(maxTrackedKeys), now: now}
}

// table returns the table of kind, or nil for a kind that is not one.
func (b *Blocks) table(kind access.BlockKind) *failureTable {
	switch kind {
	case access.BlockAddress:
		return b.addresses
	case access.BlockKey:
		return b.keys
	}
	return nil
}

// List returns the blocks running now, the one started last first, at most
// limit of them, and how many run in all.
func (b *Blocks) List(limit int) ([]access.Block, int) {
	now := b.now()
	var all []access.Block
	for _, kind := range []access.BlockKind{access.BlockAddress, access.BlockKey} {
		for _, l := range b.table(kind).list(now) {
			all = append(all, access.Block{Kind: kind, Who: l.who, Since: l.since, Until: l.until})
		}
	}
	slices.SortFunc(all, func(x, y access.Block) int {
		if c := y.Since.Compare(x.Since); c != 0 {
			return c
		}
		if c := cmp.Compare(x.Kind, y.Kind); c != 0 {
			return c
		}
		return cmp.Compare(x.Who, y.Who)
	})
	total := len(all)
	if limit >= 0 && len(all) > limit {
		all = all[:limit]
	}
	return all, total
}

// Find returns the block of who, an address as access.AddressKey writes it
// or a key's id, running now, if one is.
func (b *Blocks) Find(kind access.BlockKind, who string) (access.Block, bool) {
	t := b.table(kind)
	if t == nil {
		return access.Block{}, false
	}
	s, ok := t.find(who, b.now())
	if !ok {
		return access.Block{}, false
	}
	return access.Block{Kind: kind, Who: who, Since: s.since, Until: s.until}, true
}

// Lift ends the block of who running now and forgets the failures counted
// against it (failureTable.lift), and reports the block it ended. Nothing
// else of a key changes: a key revoked, expired or suspended stays so, as
// the check judges that apart from any block.
func (b *Blocks) Lift(kind access.BlockKind, who string) (access.Block, bool) {
	t := b.table(kind)
	if t == nil {
		return access.Block{}, false
	}
	s, ok := t.lift(who, b.now())
	if !ok {
		return access.Block{}, false
	}
	return access.Block{Kind: kind, Who: who, Since: s.since, Until: s.until}, true
}
