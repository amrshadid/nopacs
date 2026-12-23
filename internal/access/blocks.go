// SPDX-License-Identifier: Apache-2.0

package access

import "time"

// BlockKind is what a block of failed calls holds back: an address that
// sent keys that were no good (RuleAddressBlocked), or a good key that kept
// being refused for its grants (RuleKeyBlocked).
type BlockKind int

// The kinds of block.
const (
	// BlockAddress is a block of an address, counted as AddressKey counts
	// it: an IPv4 address, or the /64 network of an IPv6 address.
	BlockAddress BlockKind = iota + 1
	// BlockKey is a block of a key, by its id.
	BlockKey
)

// String returns the kind as an audit entry's detail and the command line
// name it: "address" or "key".
func (k BlockKind) String() string {
	switch k {
	case BlockAddress:
		return "address"
	case BlockKey:
		return "key"
	}
	return "unknown"
}

// Block is one block of failed calls running on the server. It holds no
// secret: Who is an address as AddressKey writes it, or a key's id.
type Block struct {
	// Kind is what is blocked.
	Kind BlockKind
	// Who is the address or the key id.
	Who string
	// Since is when the block started; Until is when it ends by itself.
	Since, Until time.Time
}

// MaxListedBlocks bounds the blocks one listing answers, so an answer
// stays small while a flood holds the tables of blocks full; the count of
// them all is answered beside it.
const MaxListedBlocks = 1000
