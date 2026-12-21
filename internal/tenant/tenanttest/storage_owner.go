// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testStorageOwnerSettled guards what adding a storage, and moving an empty
// one's files elsewhere, makes of the owner row its name left: nothing
// without a judgment of the new place; the row judged for, in the change's own
// transaction, a lower generation included; a refusal, and a row that is no
// longer the one judged, leave the storage and the row as they were; a change
// that moves no files applies none; and a name with no row is given none.
func testStorageOwnerSettled(e *cenv) {
	rs := e.p.(tenant.Restoring)
	dirAt := func(name, path string, settle *tenant.OwnerSettle) tenant.Storage {
		return tenant.Storage{Name: name, Type: tenant.StorageDirectory, Directory: tenant.DirectoryStorage{Root: "owned", Path: path}, Settle: settle}
	}
	row := func() tenant.StorageOwner {
		e.Helper()
		rows, err := rs.StorageOwners(e.ctx)
		e.ok("StorageOwners", err)
		var out tenant.StorageOwner
		for _, o := range rows {
			if o.Storage == "named" {
				out = o
			}
			if o.Storage == "fresh" {
				e.Errorf("a name that had no row holds %+v", o)
			}
		}
		return out
	}
	is := func(when string, want tenant.StorageOwner) {
		e.Helper()
		if got := row(); got.Generation != want.Generation || got.Pending != want.Pending || !got.Written.Equal(want.Written) || !got.Previous.Equal(want.Previous) {
			e.Errorf("%s the row is %+v, want %+v", when, got, want)
		}
	}
	add := func(s tenant.Storage) error {
		_, err := e.p.CreateStorage(e.ctx, s, at(50), e.audit(), nil)
		return err
	}
	point := func(s tenant.Storage, fields ...tenant.StorageField) error {
		_, err := e.p.UpdateStorage(e.ctx, s, fields, at(60), e.audit(), nil)
		return err
	}
	if err := add(dirAt("fresh", "fresh", &tenant.OwnerSettle{Refused: "not this place"})); fault.KindOf(err) != fault.Precondition {
		e.Errorf("a name with no row at a place refused: %v, want a precondition", err)
	}
	if _, err := e.p.Storage(e.ctx, "fresh"); fault.KindOf(err) != fault.NotFound {
		e.Errorf("the storage refused reads %v, want none", err)
	}
	e.ok("a name with no row", add(dirAt("fresh", "fresh", &tenant.OwnerSettle{})))
	e.ok("add", add(dirAt("named", "a", nil)))
	e.ok("SetStorageOwner", rs.SetStorageOwner(e.ctx, "named", 4, at(5)))
	first := tenant.StorageOwner{Storage: "named", Generation: 4, Written: at(5)}
	fresh := tenant.StorageOwner{Storage: "named", Generation: 5, Written: at(5), Pending: true}
	_, err := e.p.DeleteStorage(e.ctx, "named", e.audit(), nil)
	e.ok("DeleteStorage", err)
	is("once its storage is removed", first)

	for what, s := range map[string]*tenant.OwnerSettle{
		"not this place": {Held: first, Next: fresh, Refused: "not this place"},
		"ask again":      {Held: fresh, Next: first},
	} {
		if err := add(dirAt("named", "b", s)); fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), what) {
			e.Errorf("a storage added: %v, want a precondition saying %q", err, what)
		}
		if _, err := e.p.Storage(e.ctx, "named"); fault.KindOf(err) != fault.NotFound {
			e.Errorf("the storage refused reads %v, want none", err)
		}
		is("after a refusal", first)
	}
	e.ok("add judged", add(dirAt("named", "b", &tenant.OwnerSettle{Held: first, Next: fresh})))
	is("added at its new place", fresh)

	back := &tenant.OwnerSettle{Held: fresh, Next: first}
	refused := *back
	refused.Refused = "not this place"
	if err := point(dirAt("named", "a", &refused), tenant.FieldDirectoryPath); fault.KindOf(err) != fault.Precondition {
		e.Errorf("a storage pointed at a place refused: %v, want a precondition", err)
	}
	if s, err := e.p.Storage(e.ctx, "named"); err != nil || s.Directory.Path != "b" || s.Settle != nil {
		e.Errorf("the storage refused a place reads %+v (%v), want it at b", s, err)
	}
	e.ok("point at the same place", point(dirAt("named", "b", back), tenant.FieldDirectoryPath))
	is("with its files not moved", fresh)
	e.ok("point unjudged", point(dirAt("named", "c", nil), tenant.FieldDirectoryPath))
	is("with no judgment", fresh)
	e.ok("point judged", point(dirAt("named", "a", back), tenant.FieldDirectoryPath))
	is("pointed back", first)
	e.ok("SetStorageOwnerPending", rs.SetStorageOwnerPending(e.ctx, "named", 5, at(70), time.Time{}))
}

// testRelocateStorages guards the write a reconcile of databases restored
// in place points S3 storages at copies with (tenant.InPlaceRelocating): it
// moves a primary with a replica and the replica itself, which a change of
// a storage refuses, keeping what it does not name and the replica's
// primary; it judges only the end state, so two storages that swap places
// go through; and it refuses the whole set, changing nothing, when the end
// state overlaps two storages, or a move names a directory storage, a
// storage the tenant does not have, an endpoint that is not one, nothing,
// or a storage named twice.
func testRelocateStorages(e *cenv) {
	ri, ok := e.p.(tenant.InPlaceRelocating)
	if !ok {
		e.Fatal("the store does not point storages at copies (tenant.InPlaceRelocating)")
	}
	bucket := func(s tenant.Storage, b string) tenant.Storage { s.S3.Bucket = b; return s }
	for _, s := range []tenant.Storage{s3Storage("cloud", "a/"), s3Storage("near", "b/"), bucket(s3Storage("over", "a/x/"), "lab-other"),
		bucket(s3Storage("left", "s/"), "lab-left"), bucket(s3Storage("right", "s/"), "lab-right")} {
		_, err := e.p.CreateStorage(e.ctx, s, at(10), e.audit(), nil)
		e.ok("CreateStorage "+s.Name, err)
	}
	_, err := e.p.CreateStorage(e.ctx, tenant.Storage{Name: "disk", Type: tenant.StorageDirectory, Directory: tenant.DirectoryStorage{Root: "owned", Path: "d"}},
		at(10), e.audit(), nil)
	e.ok("CreateStorage disk", err)
	_, _, _, err = e.p.AttachReplica(e.ctx, "near", "cloud", at(11), e.audit(), nil)
	e.ok("AttachReplica", err)
	if _, err := e.p.UpdateStorage(e.ctx, tenant.Storage{Name: "cloud", S3: tenant.S3Storage{Endpoint: "https://copy.example.org"}},
		[]tenant.StorageField{tenant.FieldS3Endpoint}, at(12), e.audit(), nil); fault.KindOf(err) != fault.Precondition {
		e.Errorf("a change of a primary's endpoint: %v, want it refused", err)
	}
	is := func(name, endpoint, bucket, replicaOf string) {
		e.Helper()
		s, err := e.p.Storage(e.ctx, name)
		e.ok("Storage "+name, err)
		if s.S3.Endpoint != endpoint || s.S3.Bucket != bucket || s.ReplicaOf != replicaOf || s.S3.Region != "us-east-1" || !s.S3.SecretSet {
			e.Errorf("the storage %s is %+v, want it at %s %s, a replica of %q", name, s, endpoint, bucket, replicaOf)
		}
	}
	e.ok("the primary and its replica pointed at their copies", ri.RelocateStorages(e.ctx, []tenant.StorageMove{
		{Storage: "cloud", Endpoint: "https://COPY.example.org/"}, {Storage: "near", Endpoint: "https://copy.example.org", Bucket: "lab-copy"}}, at(13)))
	is("cloud", "https://copy.example.org", "lab-archive", "")
	is("near", "https://copy.example.org", "lab-copy", "cloud")
	e.ok("two storages that swap buckets", ri.RelocateStorages(e.ctx, []tenant.StorageMove{
		{Storage: "left", Bucket: "lab-right"}, {Storage: "right", Bucket: "lab-left"}}, at(14)))
	is("left", "https://s3.example.org", "lab-right", "")
	is("right", "https://s3.example.org", "lab-left", "")
	if err := ri.RelocateStorages(e.ctx, []tenant.StorageMove{{Storage: "left", Bucket: "lab-moved"},
		{Storage: "over", Endpoint: "https://copy.example.org", Bucket: "lab-archive"}}, at(15)); fault.KindOf(err) != fault.Precondition ||
		!strings.Contains(fault.Message(err), "overlap") {
		e.Errorf("a move onto another storage's objects: %v, want a precondition naming the overlap", err)
	}
	for what, moves := range map[string]struct {
		moves []tenant.StorageMove
		kind  fault.Kind
	}{
		"a directory storage":         {[]tenant.StorageMove{{Storage: "disk", Endpoint: "https://copy.example.org"}}, fault.Invalid},
		"no such storage":             {[]tenant.StorageMove{{Storage: "none", Endpoint: "https://copy.example.org"}}, fault.NotFound},
		"an endpoint that is not one": {[]tenant.StorageMove{{Storage: "over", Endpoint: "ftp://copy.example.org"}}, fault.Invalid},
		"nothing named":               {[]tenant.StorageMove{{Storage: "over"}}, fault.Invalid},
		"a storage named twice":       {[]tenant.StorageMove{{Storage: "over", Bucket: "lab-a"}, {Storage: "over", Bucket: "lab-b"}}, fault.Invalid},
	} {
		all := append([]tenant.StorageMove{{Storage: "left", Bucket: "lab-moved"}}, moves.moves...)
		if err := ri.RelocateStorages(e.ctx, all, at(16)); fault.KindOf(err) != moves.kind {
			e.Errorf("%s: %v, want %v", what, err, moves.kind)
		}
	}
	is("over", "https://s3.example.org", "lab-other", "")
	is("left", "https://s3.example.org", "lab-right", "")
}

// testStorageOwnerTried guards the times a pending owner write keeps of its
// earlier tries (tenant.StorageOwner.Tried): a write whose answer was lost may
// land after the write tried again, and the storage then holds the earlier
// one's record, which must still be known as this database's. A pending
// write over a row pending at the same generation keeps the row's time,
// oldest first, the last tenant.MaxOwnerTried only, with the time of the
// record found kept as it was given; one at another generation, and a write
// recorded done, keep none.
func testStorageOwnerTried(e *cenv) {
	rs := e.p.(tenant.Restoring)
	is := func(when string, written time.Time, pending bool, tried ...time.Time) {
		e.Helper()
		rows, err := rs.StorageOwners(e.ctx)
		e.ok("StorageOwners", err)
		var want [tenant.MaxOwnerTried]time.Time
		copy(want[:], tried)
		for _, o := range rows {
			if o.Storage != "tries" {
				continue
			}
			for i := range want {
				if !o.Tried[i].Equal(want[i]) {
					e.Errorf("%s the row keeps the tries %v, want %v", when, o.Tried, want)
					break
				}
			}
			if !o.Written.Equal(written) || o.Pending != pending || (pending && !o.Previous.Equal(at(1))) {
				e.Errorf("%s the row is %+v, want written at %v, pending %v, after the record of %v", when, o, written, pending, at(1))
			}
			return
		}
		e.Errorf("%s no row for the storage", when)
	}
	e.ok("the first try", rs.SetStorageOwnerPending(e.ctx, "tries", 3, at(10), at(1)))
	is("after the first try", at(10), true)
	e.ok("the second try", rs.SetStorageOwnerPending(e.ctx, "tries", 3, at(20), at(1)))
	is("after the second try", at(20), true, at(10))
	for _, s := range []int{30, 40, 50, 60} {
		e.ok("another try", rs.SetStorageOwnerPending(e.ctx, "tries", 3, at(s), at(1)))
	}
	is("after six tries", at(60), true, at(20), at(30), at(40), at(50))
	e.ok("a try of the next generation", rs.SetStorageOwnerPending(e.ctx, "tries", 4, at(70), at(1)))
	is("at the next generation", at(70), true)
	e.ok("its second try", rs.SetStorageOwnerPending(e.ctx, "tries", 4, at(80), at(1)))
	is("after its second try", at(80), true, at(70))
	e.ok("the write recorded done", rs.SetStorageOwner(e.ctx, "tries", 4, at(90)))
	is("once the write is done", at(90), false)
	e.ok("a try after it", rs.SetStorageOwnerPending(e.ctx, "tries", 4, at(95), at(1)))
	is("a try over a write done", at(95), true)
}
