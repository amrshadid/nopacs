// SPDX-License-Identifier: Apache-2.0

package api

import (
	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// downloadEventMessage sets m's payload when p is a download package's event;
// it leaves m as it is otherwise. The message carries the package's id and
// counts only.
func downloadEventMessage(m *v1.Event, p tenant.EventPayload) {
	d, ok := p.(*tenant.DownloadChanged)
	if !ok {
		return
	}
	c := &v1.DownloadChanged{PackageId: d.Package, Files: d.Files, Bytes: d.Bytes, Parts: d.Parts, CountsWithheld: d.CountsWithheld}
	switch d.EventType() {
	case tenant.EventDownloadExpired:
		m.Payload = &v1.Event_DownloadExpired{DownloadExpired: c}
	case tenant.EventDownloadRevoked:
		m.Payload = &v1.Event_DownloadRevoked{DownloadRevoked: c}
	case tenant.EventDownloadGone:
		m.Payload = &v1.Event_DownloadGone{DownloadGone: c}
	default:
		m.Payload = &v1.Event_DownloadReady{DownloadReady: c}
	}
}
