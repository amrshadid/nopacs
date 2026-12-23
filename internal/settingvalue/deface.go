// SPDX-License-Identifier: Apache-2.0

package settingvalue

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// DefaceMaskedPictures returns deface.masked-pictures as it applies on the
// tenant: whether a masked key may be given the pictures and pixels of
// heads not recorded as defaced.
func (t Tenant) DefaceMaskedPictures(ctx context.Context) (bool, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.DefaceMaskedPictures)
	return typed(settings.DefaceMaskedPictures, v, err, settings.ParseBool)
}
