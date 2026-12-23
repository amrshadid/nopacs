// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// messageMaskedKeyAsReceived is the refusal of a stow receiver that would
// archive as received what a masked key uploads.
const messageMaskedKeyAsReceived = "stow.key_ids: a masked key may upload only through a receiver that de-identifies, " +
	"and this receiver archives as received; list the key on a receiver with a profile, or name a profile version here"

// checkMaskedKeysListed refuses a stow receiver that archives as received
// and lists a masked key, whoever asks: the key is held by a service outside
// the site, which is never answered an original value, and what it uploads
// through such a receiver would be archived with every original value, never
// de-identified. It is the rule the command line applies before an upload,
// held here where the receiver is set, in both directions: listing the key on
// a receiver that archives as received, and turning a receiver that lists one
// into one that archives as received. A key the installation does not hold
// is not one that is masked. A receiver of another type lists no key.
func (c *core) checkMaskedKeysListed(ctx context.Context, r tenant.Receiver) error {
	if r.Type != tenant.ReceiverSTOW || r.Deidentifies() {
		return nil
	}
	for _, id := range r.STOW.Keys {
		k, err := c.master.Key(ctx, id)
		if fault.KindOf(err) == fault.NotFound {
			continue
		}
		if err != nil {
			return err
		}
		if k.Masked {
			return fault.New(fault.Precondition, messageMaskedKeyAsReceived)
		}
	}
	return nil
}
