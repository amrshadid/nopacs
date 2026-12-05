// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// AddProfileVersion puts the next version of a tenant's profile in the fake
// directly, for a test that needs a profile to choose rather than one to
// write: a version on the Basic Profile alone, with no rule of its own,
// expanded and checksummed by the real language, so a screen that reads it
// whole, describes it or starts an edit from it reads what a server answers.
// It returns the version's number.
func (s *Server) AddProfileVersion(tenant, name string) int32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prof.ensure()
	k := key(tenant, name)
	n := int32(len(s.prof.versions[k]) + 1) //nolint:gosec // G115: a fake's few versions.
	stored := &v1.ProfileVersion{Name: name, Version: n, Checksum: "seeded", Note: "seeded", CreateTime: timestamppb.New(s.now())}
	doc := &v1.ProfileDocument{Bases: []string{profile.AnnexE("basic")}}
	if v, err := profile.New(name, n, doc, profile.Shipped()); err == nil {
		stored.Checksum, stored.Document, stored.Expanded = v.Checksum(), v.Document(), v.Expanded()
	}
	s.prof.versions[k] = append(s.prof.versions[k], stored)
	return n
}
