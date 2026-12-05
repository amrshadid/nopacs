// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"encoding/json"
	"time"

	"github.com/amrshadid/nopacs/internal/auditseal"
	"github.com/amrshadid/nopacs/internal/fault"
)

// statement is what an export's signature covers: the export's format, the
// installation that made it, the tenant, when, the SHA-256 of the tenant's
// section (every row of its database, every count and its recovery point,
// from its "section" line to its "end" line), that recovery point again,
// and what the exporting installation found of the audit log (the header's
// account, outside the section). Each row the file carries is bound by the
// section's digest, so no row (a hold, a correction, a hidden mark, a
// secret) can be dropped, added or edited, and no header field changed,
// without the signature failing.
type statement struct {
	Format        string            `json:"format"`
	Installation  string            `json:"installation"`
	Tenant        string            `json:"tenant"`
	TenantID      string            `json:"tenant_id"`
	Time          time.Time         `json:"time"`
	SectionSHA256 string            `json:"section_sha256"`
	Tables        int               `json:"tables"`
	Rows          int64             `json:"rows"`
	Point         Point             `json:"point"`
	Audit         auditseal.HandOff `json:"audit"`
}

// exportStatement returns the text an export's signature covers, from its
// header, its section's first line, its footer's line for it and its
// recovery point: the writer and the importer build it from the same
// values, each as the file holds it, and Go encodes a struct's fields in
// one order, so both get the same bytes.
func exportStatement(h Header, start SectionStart, sum FooterSection, point Point) ([]byte, error) {
	if h.Audit == nil {
		return nil, fault.New(fault.Invalid, "backup: the export carries no account of its audit log")
	}
	b, err := json.Marshal(statement{Format: h.Format, Installation: h.Installation, Tenant: start.Tenant, TenantID: start.TenantID,
		Time: h.Time.UTC(), SectionSHA256: sum.SHA256, Tables: sum.Tables, Rows: sum.Rows, Point: point, Audit: *h.Audit})
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "backup: the export's statement cannot be encoded")
	}
	return b, nil
}
