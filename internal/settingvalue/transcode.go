// SPDX-License-Identifier: Apache-2.0

package settingvalue

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// TranscodeMaxBytes returns the installation's transcode.max-bytes: the
// largest instance decoded or re-encoded for a peer.
func (r Reader) TranscodeMaxBytes(ctx context.Context) (int64, error) {
	v, err := r.Installation(ctx, settings.TranscodeMaxBytes)
	return typed(settings.TranscodeMaxBytes, v, err, settings.ParseTranscodeMaxBytes)
}

// TranscodeMaxConcurrent returns the installation's
// transcode.max-concurrent: the most instances held decoded at once.
func (r Reader) TranscodeMaxConcurrent(ctx context.Context) (int, error) {
	v, err := r.Installation(ctx, settings.TranscodeMaxConcurrent)
	return typed(settings.TranscodeMaxConcurrent, v, err, settings.ParseTranscodeMaxConcurrent)
}
