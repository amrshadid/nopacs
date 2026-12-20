// SPDX-License-Identifier: Apache-2.0

package search_test

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
)

// BenchmarkCompile measures what a search costs before any row is read:
// resolving and compiling a condition against the registry, and compiling
// its order, for a condition on the series' own row, one that reaches the
// study through "has", one naming an alias kept to a level, and an order of
// two fields. Every field is looked up by its level, so this is the path a
// change to the registry's keys makes faster or slower.
func BenchmarkCompile(b *testing.B) {
	reg := search.Registry()
	comp := query.Compiler{Registry: reg, Dialect: query.Postgres, Now: time.Now()}
	for _, c := range []struct {
		name, cond, order string
		level             query.Level
	}{
		{"series leaf", `Modality == "MR" and SliceThickness < 1.5`, "", query.LevelSeries},
		{"has study", `Modality == "MR" and has study (study.date >= 2024-01-01 and StudyInstanceUID == "1.2.3")`, "", query.LevelSeries},
		{"study alias at", `ModalitiesInStudy == "MR" and study.receiver == "a"`, "", query.LevelStudy},
		{"order", `Modality == "MR"`, "SeriesNumber, AcquisitionDateTime desc", query.LevelSeries},
	} {
		n, err := query.Parse(c.cond)
		if err != nil {
			b.Fatal(err)
		}
		o, err := query.ParseOrder(c.order)
		if err != nil {
			b.Fatal(err)
		}
		b.Run(c.name, func(b *testing.B) {
			for b.Loop() {
				r, err := reg.Resolve(n, c.level)
				if err != nil {
					b.Fatal(err)
				}
				sq, err := comp.Compile(r, c.level)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := reg.Sort(o, c.level, sq.Alias); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
