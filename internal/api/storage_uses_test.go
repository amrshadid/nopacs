// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"slices"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestGetStorageCountsWhatNamesIt guards GetStorage's uses: the receivers
// whose storage it is, the receivers with an archive rule that names it, its
// replicas, and the bytes and series the catalog holds on it, counted by the server (the
// bytes equal what the catalog reads for the patient archived on it), for a
// reader as for an admin, and each empty for a storage nothing names.
func TestGetStorageCountsWhatNamesIt(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	a := receiveArchive(t, f, [][]byte{corpusFile(t, "MR_small.dcm")})
	a.settle(t)
	mustCall[*v1.CreateStorageResponse](t, "add spare", createStorage("lab1", dirStorage("spare", "fast", "spare"))(f.as(local)))
	mustCall[*v1.CreateStorageResponse](t, "add mirror", createStorage("lab1", withStorage(dirStorage("mirror", "fast", "mirror"),
		func(s *v1.Storage) { s.ReplicaOf = "main" }))(f.as(local)))
	mustCall[*v1.CreateRuleSetResponse](t, "route to spare", createRuleSet("scanner1", &v1.RuleSet{
		ArchiveRules: []*v1.ArchiveRule{{Name: "rest", Storage: "spare"}}}, true)(f.as(local)))
	patients := mustCall[*v1.ListPatientsResponse](t, "patients", call(f.as(f.lab1Reader).catalog.ListPatients, &v1.ListPatientsRequest{Tenant: "lab1", PageSize: 10})).GetPatients()
	if len(patients) != 1 {
		t.Fatalf("%d patients archived, want 1", len(patients))
	}
	uses := func(name string) *v1.StorageUses {
		return mustCall[*v1.GetStorageResponse](t, "get "+name, call(f.as(f.lab1Reader).storages.GetStorage, &v1.GetStorageRequest{Tenant: "lab1", Name: name})).GetUses()
	}
	if u := uses("main"); !slices.Equal(u.GetReceivers(), []string{"scanner1"}) || len(u.GetRoutingReceivers()) != 0 || !slices.Equal(u.GetReplicas(), []string{"mirror"}) ||
		u.GetArchivedBytes() != patients[0].GetSizeBytes() || u.GetArchivedBytes() == 0 || u.GetArchivedSeries() != 1 {
		t.Errorf("main's uses %v; the patient archived on it holds %d bytes", u, patients[0].GetSizeBytes())
	}
	if u := uses("spare"); len(u.GetReceivers()) != 0 || !slices.Equal(u.GetRoutingReceivers(), []string{"scanner1"}) || len(u.GetReplicas()) != 0 || u.GetArchivedBytes() != 0 || u.GetArchivedSeries() != 0 {
		t.Errorf("spare's uses %v, want a route of scanner1 only", u)
	}
	if u := uses("mirror"); len(u.GetReceivers()) != 0 || len(u.GetRoutingReceivers()) != 0 || len(u.GetReplicas()) != 0 {
		t.Errorf("mirror's uses %v, want none", u)
	}
}
