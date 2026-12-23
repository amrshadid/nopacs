// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// STOWReceiver is the configuration of a receiver that takes instances
// stored over HTTP (PS3.18 10.5). It is closed by default: a request is
// taken only from a key it lists, and that key must also hold writer or
// more on the tenant, which the request's check asks before anything else.
type STOWReceiver struct {
	// Keys are the ids of the keys whose requests it takes; an empty list
	// takes none. A key is listed by at most one stow receiver of a
	// tenant, so which receiver a request comes to is never a choice. The
	// route also takes a key rotated from one listed (the master holds the
	// line of rotations, master.FindRotatedFrom); Accepts asks only the
	// list.
	Keys []string
	// MaxRequestBytes is the largest request body it reads, from 1024 to
	// 2^40; each part is also bounded by the receiver's MaxFileBytes.
	MaxRequestBytes int64
	// Rejections is the rule for rejection notes stored through it, as
	// DIMSEReceiver.Rejections; its callers are key ids or "@CIDR".
	Rejections *RejectionPolicy
}

// Accepts reports whether the receiver takes a request made with the key
// whose id is keyID. An empty id, the local operator's, is never listed.
func (s STOWReceiver) Accepts(keyID string) bool {
	return keyID != "" && slices.Contains(s.Keys, keyID)
}

// isZero reports whether s holds nothing, as a receiver of another type
// keeps it.
func (s STOWReceiver) isZero() bool {
	return len(s.Keys) == 0 && s.MaxRequestBytes == 0 && s.Rejections == nil
}

func (s STOWReceiver) validate() error {
	if len(s.Keys) > MaxSTOWKeys {
		return invalid("a stow receiver lists at most 256 keys")
	}
	seen := make(map[string]bool, len(s.Keys))
	for _, k := range s.Keys {
		if err := validateKeyID(k); err != nil {
			return err
		}
		if seen[k] {
			return invalid("a stow receiver lists each key once")
		}
		seen[k] = true
	}
	if s.MaxRequestBytes < MinMaxRequestBytes || s.MaxRequestBytes > MaxMaxRequestBytes {
		return invalid("a largest request is 1024 to 2^40 bytes")
	}
	if s.Rejections != nil {
		return s.Rejections.validate(ReceiverSTOW)
	}
	return nil
}

// validateKeyID refuses what cannot be a key's id (master.ValidateKeyRef),
// a whole key included, so a key pasted in place of its id is never kept
// in a receiver's configuration and never repeated in the error.
func validateKeyID(id string) error {
	if err := master.ValidateKeyRef("key id", id); err != nil {
		return invalid(fault.Message(err))
	}
	return nil
}
