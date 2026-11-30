package fakeserver

import (
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// AddProfileVersion puts the next version of a tenant's profile in the fake
// directly, without the profile language's checks, for a test that needs a
// profile to choose and not one to read; it returns the version's number.
func (s *Server) AddProfileVersion(tenant, name string) int32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prof.ensure()
	k := key(tenant, name)
	n := int32(len(s.prof.versions[k]) + 1) //nolint:gosec // G115: a fake's few versions.
	s.prof.versions[k] = append(s.prof.versions[k], &v1.ProfileVersion{Name: name, Version: n, Checksum: "seeded", CreateTime: timestamppb.New(s.now())})
	return n
}
