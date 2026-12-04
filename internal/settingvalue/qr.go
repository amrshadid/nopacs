// SPDX-License-Identifier: Apache-2.0

package settingvalue

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// QRMaxMatches returns qr.max-matches as it applies on the tenant: the most
// matches a C-FIND answers, and the most instances a retrieve plans.
func (t Tenant) QRMaxMatches(ctx context.Context) (int, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.QRMaxMatches)
	return typed(settings.QRMaxMatches, v, err, settings.ParseQRMaxMatches)
}

// QRMaxRetrieves returns qr.max-retrieves as it applies on the tenant: the
// most C-MOVE and C-GET operations one receiver runs at once.
func (t Tenant) QRMaxRetrieves(ctx context.Context) (int, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.QRMaxRetrieves)
	return typed(settings.QRMaxRetrieves, v, err, settings.ParseQRMaxRetrieves)
}

// QRCallerAssociations returns qr.caller-associations as it applies on the
// tenant: the most Query/Retrieve associations one caller holds open on a
// receiver while it is served.
func (t Tenant) QRCallerAssociations(ctx context.Context) (int, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.QRCallerAssociations)
	return typed(settings.QRCallerAssociations, v, err, settings.ParseQRCallerAssociations)
}

// QRTranscodeMaxBytes returns the installation's qr.transcode-max-bytes:
// the largest instance a retrieve sends decoded or re-encoded.
func (r Reader) QRTranscodeMaxBytes(ctx context.Context) (int64, error) {
	v, err := r.Installation(ctx, settings.QRTranscodeMaxBytes)
	return typed(settings.QRTranscodeMaxBytes, v, err, settings.ParseQRTranscodeMaxBytes)
}

// QRCallerFindsPerMinute returns qr.caller-finds-per-minute as it applies
// on the tenant: the most C-FINDs one caller makes of a receiver a minute.
func (t Tenant) QRCallerFindsPerMinute(ctx context.Context) (int, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.QRCallerFindsPerMinute)
	return typed(settings.QRCallerFindsPerMinute, v, err, settings.ParseQRCallerFindsPerMinute)
}
