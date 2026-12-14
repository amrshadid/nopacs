// SPDX-License-Identifier: Apache-2.0

package packaging_test

import (
	"strconv"
	"testing"

	"github.com/amrshadid/nopacs/internal/pack"
	"github.com/amrshadid/nopacs/internal/packaging"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// BenchmarkCutByBytes measures the cut of a large package into parts of the
// least bound: 200,000 small members of a bag into 64 MiB parts, the work one
// request for a plan or a package does before it answers. Laying out every
// candidate part while bisecting took about 6.6 s on an Apple M-series
// laptop; adding up each member's bytes and laying out each part once takes
// about a tenth of that.
func BenchmarkCutByBytes(b *testing.B) {
	s := packaging.Shape{ID: "pkgid", Format: tenant.PackageTar, Layout: tenant.PackageBagIt, PartBytes: packaging.MinPartBytes, FixedTime: fixedTime}
	payload := make([]pack.Member, 200_000)
	for i := range payload {
		payload[i] = pack.Member{Path: "pat-aaaaaaaaaaaaaaaa/stu-bbbbbbbbbbbbbbbb/ser-cccccccccccccccc/1.2.840.113619.2.55.3." + strconv.Itoa(i) + ".dcm", Size: 600}
	}
	b.ReportAllocs()
	for b.Loop() {
		parts, err := s.Cut(payload)
		if err != nil || len(parts) == 0 {
			b.Fatal(err)
		}
	}
}
