// SPDX-License-Identifier: Apache-2.0

package mastertest

import (
	"bytes"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// backupBucketAt returns a valid bucket changed at at.
func backupBucketAt(at time.Time) master.BackupBucket {
	return master.BackupBucket{Endpoint: "https://s3.example.org", Region: "eu-central-1", Bucket: "backups", Prefix: "nopacs/", PathStyle: true,
		AccessKeyID: "AKIDEXAMPLE", SealedSecret: []byte("sealed one"), Updated: at}
}

// isBackupBucketSet reports whether ev tells of the backup bucket set.
func isBackupBucketSet(ev tenant.Event) bool {
	p, ok := ev.Payload.(*tenant.ConfigChanged)
	return ok && p.Kind == tenant.ConfigBackupBucket && p.Change == tenant.ConfigUpdated
}

// testConcurrentBackupBucket guards that a change of the backup bucket that
// keeps its secret and its removal, made at one moment, are ordered: whichever
// the feed tells last is what is set after, and a change that found no bucket
// to change is refused and tells nothing.
func testConcurrentBackupBucket(e *env) {
	for round := range 15 {
		e.ok("SetBackupBucket", e.s.SetBackupBucket(e.ctx, backupBucketAt(T0), e.audit(), master.Server()))
		start, err := e.feed().EventCursor(e.ctx)
		e.ok("EventCursor", err)
		kept := backupBucketAt(T0)
		kept.Prefix, kept.SealedSecret = "other/", nil
		a, b := e.audit(), e.audit()
		a.Method, a.Object = "/nopacs.v1.BackupService/SetBackupBucket", master.BackupBucketName
		b.Method, b.Object = "/nopacs.v1.BackupService/DeleteBackupBucket", master.BackupBucketName
		var set, removed error
		race(func() { set = e.s.SetBackupBucket(e.ctx, kept, a, master.Server()) },
			func() { removed = e.s.DeleteBackupBucket(e.ctx, b, master.Server()) })
		if removed != nil || set != nil && fault.KindOf(set) != fault.Precondition {
			e.Fatalf("round %d: the change: %v, the removal: %v", round, set, removed)
		}
		told := e.readAll(start)
		if want := map[bool]int{true: 2, false: 1}[set == nil]; len(told) != want {
			e.Fatalf("round %d: %d changes told, want %d", round, len(told), want)
		}
		_, err = e.s.BackupBucket(e.ctx)
		if there := err == nil; there || isBackupBucketSet(told[len(told)-1]) {
			e.Errorf("round %d: a bucket is set after: %v; the feed tells last of a change: %v; want the removal last", round, there, isBackupBucketSet(told[len(told)-1]))
		}
	}
}

// testBackupBucket guards the one backup bucket: read back exactly without
// its secret, which only its own call answers; the secret kept by a change
// that gives none, and only at the endpoint and for the access key it was
// given with; every change written with its audit entry, or neither, and told
// in the installation's feed; and nothing left after it is removed.
func testBackupBucket(e *env) {
	none := func(when string) {
		e.Helper()
		_, err := e.s.BackupBucket(e.ctx)
		e.wantKind("BackupBucket "+when, err, fault.NotFound)
		_, err = e.s.BackupBucketSecret(e.ctx)
		e.wantKind("BackupBucketSecret "+when, err, fault.NotFound)
		e.wantKind("DeleteBackupBucket "+when, e.s.DeleteBackupBucket(e.ctx, e.audit(), master.Server()), fault.NotFound)
	}
	secret := func(want string) {
		e.Helper()
		got, err := e.s.BackupBucketSecret(e.ctx)
		e.ok("BackupBucketSecret", err)
		if !bytes.Equal(got, []byte(want)) {
			e.Errorf("the secret reads %q, want %q", got, want)
		}
	}
	none("before one is set")
	b := backupBucketAt(T0)
	b.SealedSecret = nil
	e.wantKind("SetBackupBucket with no secret", e.s.SetBackupBucket(e.ctx, b, e.audit(), master.Server()), fault.Precondition)
	b = backupBucketAt(T0)
	start, err := e.feed().EventCursor(e.ctx)
	e.ok("EventCursor", err)
	set := e.audit()
	set.Method, set.Object = "/nopacs.v1.BackupService/SetBackupBucket", master.BackupBucketName
	e.ok("SetBackupBucket", e.s.SetBackupBucket(e.ctx, b, set, master.Server()))
	if !e.auditIDs()[set.ID] {
		e.Error("the change wrote no audit entry")
	}
	if told := e.readAll(start); len(told) != 1 || !isBackupBucketSet(told[0]) {
		e.Errorf("the installation's feed tells %+v, want the bucket set", told)
	}
	got, err := e.s.BackupBucket(e.ctx)
	e.ok("BackupBucket", err)
	if got.Endpoint != b.Endpoint || got.Region != b.Region || got.Bucket != b.Bucket || got.Prefix != b.Prefix || !got.PathStyle ||
		got.AccessKeyID != b.AccessKeyID || !got.SecretSet || got.SealedSecret != nil || !SameTime(got.Created, T0) || !SameTime(got.Updated, T0) {
		e.Errorf("the bucket reads %+v", got)
	}
	secret("sealed one")

	moved := backupBucketAt(T0.Add(time.Hour))
	moved.SealedSecret, moved.Prefix, moved.PathStyle = nil, "other/", false
	e.ok("SetBackupBucket keeping the secret", e.s.SetBackupBucket(e.ctx, moved, e.audit(), master.Server()))
	if got, err = e.s.BackupBucket(e.ctx); err != nil || got.Prefix != "other/" || got.PathStyle || !SameTime(got.Created, T0) || !SameTime(got.Updated, moved.Updated) {
		e.Errorf("the bucket changed reads %+v, %v", got, err)
	}
	secret("sealed one")
	for what, change := range map[string]func(*master.BackupBucket){
		"another endpoint":   func(b *master.BackupBucket) { b.Endpoint = "https://elsewhere.example.org" },
		"another access key": func(b *master.BackupBucket) { b.AccessKeyID = "AKIDOTHER" },
	} {
		b, refused := moved, e.audit()
		change(&b)
		e.wantKind("SetBackupBucket keeping the secret for "+what, e.s.SetBackupBucket(e.ctx, b, refused, master.Server()), fault.Precondition)
		if e.auditIDs()[refused.ID] {
			e.Error("a refused change wrote its audit entry")
		}
		b.SealedSecret = []byte("sealed for " + what)
		e.ok("SetBackupBucket for "+what, e.s.SetBackupBucket(e.ctx, b, e.audit(), master.Server()))
		secret("sealed for " + what)
		moved.SealedSecret = []byte("sealed one")
		e.ok("SetBackupBucket back", e.s.SetBackupBucket(e.ctx, moved, e.audit(), master.Server()))
		moved.SealedSecret = nil
	}
	bad := backupBucketAt(T0)
	bad.Endpoint = ""
	e.wantKind("SetBackupBucket with no endpoint", e.s.SetBackupBucket(e.ctx, bad, e.audit(), master.Server()), fault.Invalid)

	gone := e.audit()
	e.ok("DeleteBackupBucket", e.s.DeleteBackupBucket(e.ctx, gone, master.Server()))
	if !e.auditIDs()[gone.ID] {
		e.Error("the change wrote no audit entry")
	}
	none("after it is removed")
}
