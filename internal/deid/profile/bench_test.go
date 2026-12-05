// SPDX-License-Identifier: Apache-2.0

package profile_test

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// BenchmarkStackOverBasic measures stacking a receiver's version over a
// tenant base, both built on the Annex E basic profile (PS3.15 E.1), as a
// reception and a profile re-run stack every file's version: each rule of
// the upper layer is compared with each rule below, a few hundred by a few
// hundred.
func BenchmarkStackOverBasic(b *testing.B) {
	var bases []profile.Base
	for _, n := range profile.Shipped().Names() {
		base, unavailable, _ := profile.Shipped().Lookup(n)
		if strings.HasPrefix(n, "annex-e/") && unavailable != "" {
			base = profile.Base{Name: n, Document: &v1.ProfileDocument{}}
		}
		bases = append(bases, base)
	}
	cat, err := profile.NewCatalog(bases...)
	if err != nil {
		b.Fatal(err)
	}
	expand := func(doc *v1.ProfileDocument) *v1.ExpandedProfile {
		e, problems := profile.Expand(doc, cat)
		if len(problems) > 0 {
			b.Fatalf("problems: %v", problems)
		}
		return e
	}
	basic := []string{profile.AnnexE("basic")}
	tenant := profile.Layer{Kind: profile.LayerTenant, Name: "floor@1", Expanded: expand(&v1.ProfileDocument{Bases: basic})}
	receiver := profile.Layer{Kind: profile.LayerReceiver, Name: "research@2", Expanded: expand(&v1.ProfileDocument{
		Bases: basic,
		Rules: []*v1.ProfileRule{rl("kvp", kw("KVP"), remove())},
	})}
	b.ReportAllocs()
	for b.Loop() {
		if _, problems := profile.Stack(tenant, receiver); len(problems) > 0 {
			b.Fatalf("problems: %v", problems)
		}
	}
}
