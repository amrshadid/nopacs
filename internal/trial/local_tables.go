// SPDX-License-Identifier: Apache-2.0

package trial

import (
	"context"
	"slices"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// LookupCode is one chosen code of a lookup table, read by a local trial's
// caller from a file of its own.
type LookupCode struct {
	// Table is the table's name.
	Table string
	// Key is what the table is keyed by before hashing: a value, or for a
	// Patient ID with an issuer its patient identity's key.
	Key []byte
	// Code is the code.
	Code string
}

// localLookups answers a local trial's lookups from the codes its caller
// gave, hashed under the run's key as the engine hashes the value it looks
// up. A value with no code is answered as Lookups answers it, and its table
// is noted. It never assigns a code: a code made here would not be the one
// the tenant's table gives.
type localLookups struct {
	codes      map[engine.LookupKey]string
	unassigned *int
	// missed are the tables that had no code, since it was last cleared.
	missed []string
}

// newLocalLookups hashes the given codes under the run's hash key.
func newLocalLookups(keys engine.Keys, codes []LookupCode, unassigned *int) *localLookups {
	l := &localLookups{codes: make(map[engine.LookupKey]string, len(codes)), unassigned: unassigned}
	for _, c := range codes {
		l.codes[engine.LookupKey{Table: c.Table, Key: naming.HashText(keys.Hash, c.Key)}] = c.Code
	}
	return l
}

// miss notes a table that had no code.
func (l *localLookups) miss(table string) {
	if !slices.Contains(l.missed, table) {
		l.missed = append(l.missed, table)
	}
}

// Code implements engine.Lookups.
func (l *localLookups) Code(_ context.Context, table, key string) (string, bool, error) {
	code, ok := l.codes[engine.LookupKey{Table: table, Key: key}]
	if !ok {
		l.miss(table)
	}
	return code, ok, nil
}

// Assign implements engine.Lookups: the engine asks only for values Code
// had none for, each answered UnassignedCode and counted.
func (l *localLookups) Assign(_ context.Context, keys []engine.LookupKey) ([]string, error) {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = UnassignedCode
		l.miss(k.Table)
		*l.unassigned++
	}
	return out, nil
}

// candidateTemplates are pixel templates a caller read from a file, looked
// up as a reception looks up the tenant's (tenant.FindPixelTemplateIn).
type candidateTemplates []tenant.PixelTemplate

var _ engine.PixelTemplateMatches = candidateTemplates{}

// CandidateTemplates checks a batch of templates as an add of them is
// checked and returns the engine's reach of them; nil for none given.
func CandidateTemplates(given []*v1.PixelTemplate) (engine.PixelTemplates, error) {
	if len(given) == 0 {
		return nil, nil
	}
	in := make([]tenant.PixelTemplate, len(given))
	for i, t := range given {
		in[i] = tenant.PixelTemplate{Manufacturer: t.GetManufacturer(), Model: t.GetModel(), Station: t.GetStation(), Rows: t.GetRows(),
			Columns: t.GetColumns(), SOPClass: t.GetSopClass()}
		for _, r := range t.GetRectangles() {
			in[i].Rectangles = append(in[i].Rectangles, tenant.PixelRect{X: r.GetX(), Y: r.GetY(), Width: r.GetWidth(), Height: r.GetHeight(),
				FromRight: r.GetFromRight(), FromBottom: r.GetFromBottom()})
		}
	}
	checked, err := tenant.ValidatePixelTemplates(in)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "--template-file: "+fault.Message(err))
	}
	return candidateTemplates(checked), nil
}

// Template implements engine.PixelTemplates.
func (c candidateTemplates) Template(ctx context.Context, q engine.TemplateQuery) ([]*v1.PixelRectangle, bool, error) {
	m, found, err := c.Match(ctx, q)
	return m.Rectangles, found, err
}

// Match implements engine.PixelTemplateMatches.
func (c candidateTemplates) Match(_ context.Context, q engine.TemplateQuery) (engine.TemplateMatch, bool, error) {
	if q.Rows < 1 || q.Columns < 1 || q.Rows > tenant.MaxPixelSide || q.Columns > tenant.MaxPixelSide {
		return engine.TemplateMatch{}, false, nil
	}
	t, found := tenant.FindPixelTemplateIn(c, tenant.PixelTemplateQuery{Manufacturer: q.Manufacturer, Model: q.Model, Station: q.Station,
		Rows: int32(q.Rows), Columns: int32(q.Columns), SOPClass: q.SOPClass}) //nolint:gosec // G115: bounded above.
	if !found {
		return engine.TemplateMatch{}, false, nil
	}
	m := engine.TemplateMatch{Manufacturer: t.Manufacturer, Model: t.Model, Station: t.Station, Rows: int(t.Rows), Columns: int(t.Columns), SOPClass: t.SOPClass}
	for _, r := range t.Rectangles {
		m.Rectangles = append(m.Rectangles, &v1.PixelRectangle{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height, FromRight: r.FromRight, FromBottom: r.FromBottom})
	}
	return m, true, nil
}
