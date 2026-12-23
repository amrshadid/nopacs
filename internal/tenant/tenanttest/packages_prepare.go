// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// preparedSyntax is the transfer syntax the suite's prepared packages are
// served in (JPEG 2000 lossless).
const preparedSyntax = "1.2.840.10008.1.2.4.90"

// newPreparing returns a package served in another transfer syntax, still
// preparing, named id and linked by the token made from n.
func newPreparing(id string, n int) tenant.NewPackage {
	p := newPackage(id, n)
	p.State, p.ETag, p.TransferSyntax, p.PreparedStorage = tenant.PackagePreparing, "", preparedSyntax, "store"
	return p
}

// makePreparing stores a preparing package of the files at second 50.
func (e *cenv) makePreparing(id string, n int, files ...tenant.ReceivedFile) tenant.Package {
	e.Helper()
	p, err := e.p.CreatePackage(e.ctx, newPreparing(id, n), e.membersOf(files...), nil, at(50), e.audit())
	e.ok("CreatePackage "+id, err)
	return p
}

// downloadEvents returns the download events of the type, in the order the
// feed holds them.
func (e *cenv) downloadEvents(typ tenant.EventType) []*tenant.DownloadChanged {
	e.Helper()
	all, _ := e.readAll("", 1000, typ)
	var out []*tenant.DownloadChanged
	for _, ev := range all {
		if p, ok := ev.Payload.(*tenant.DownloadChanged); ok {
			out = append(out, p)
		}
	}
	return out
}

// wantDownloadEvents fails unless the feed holds exactly the events of the
// type for the packages, in order.
func (e *cenv) wantDownloadEvents(typ tenant.EventType, ids ...string) []*tenant.DownloadChanged {
	e.Helper()
	got := e.downloadEvents(typ)
	var names []string
	for _, p := range got {
		names = append(names, p.Package)
	}
	if strings.Join(names, ",") != strings.Join(ids, ",") {
		e.Errorf("the feed holds %s events of %v, want %v", typ, names, ids)
	}
	return got
}

// testPackagesPrepared guards a package served in another transfer syntax
// from its creation to its readiness: it is made preparing, is found as work
// to do while it is neither revoked nor expired, lists the members not yet
// prepared with the archived size and checksum they are converted from, takes
// what each prepared member came to once (a second record changes nothing),
// refuses to become ready while a member is not prepared, and when ready
// holds the prepared sizes and checksums and writes its download_ready event
// once with its counts.
func testPackagesPrepared(e *cenv) {
	a, _ := e.setupTwo()
	made := e.makePreparing("prep-1", 1, a.files[0], a.files[1], a.files[2])
	if made.State != tenant.PackagePreparing || made.PreparedStorage != "store" || made.TransferSyntax != preparedSyntax || made.Usable(at(51)) {
		e.Errorf("a preparing package is %+v", made)
	}
	ids, err := e.p.PackagesPreparing(e.ctx, at(60), 10)
	e.ok("PackagesPreparing", err)
	if strings.Join(ids, ",") != "prep-1" {
		e.Errorf("the packages preparing are %v, want prep-1", ids)
	}
	if ids, err := e.p.PackagesPreparing(e.ctx, at(100000), 10); err != nil || len(ids) != 0 {
		e.Errorf("the packages preparing at their expiry are %v (%v), want none", ids, err)
	}
	_, err = e.p.PackagesPreparing(e.ctx, at(60), 0)
	e.wantKind("PackagesPreparing of no packages", err, fault.Invalid)
	todo, err := e.p.PackageMembersToPrepare(e.ctx, "prep-1", 10)
	e.ok("PackageMembersToPrepare", err)
	archived := e.membersOf(a.files[0], a.files[1], a.files[2])
	if len(todo) != 3 {
		e.Fatalf("%d members to prepare, want 3", len(todo))
	}
	for i, m := range todo {
		if m != archived[i] || m.Prepared {
			e.Errorf("member %d to prepare is %+v, want the archived %+v, not prepared", i, m, archived[i])
		}
	}
	if two, err := e.p.PackageMembersToPrepare(e.ctx, "prep-1", 2); err != nil || len(two) != 2 {
		e.Errorf("two members to prepare listed %d (%v)", len(two), err)
	}
	_, err = e.p.PackageMembersToPrepare(e.ctx, "no-such", 10)
	e.wantKind("PackageMembersToPrepare of no such package", err, fault.NotFound)

	// The record of a member replaces its size and checksums, and is kept.
	first := tenant.PreparedMember{Size: 9001, SHA256: sum(9001), CRC32: 0xCAFEF00D}
	e.ok("RecordPreparedMember 1", e.p.RecordPreparedMember(e.ctx, "prep-1", 1, first))
	e.ok("RecordPreparedMember 1 again", e.p.RecordPreparedMember(e.ctx, "prep-1", 1, tenant.PreparedMember{Size: 5, SHA256: sum(5), CRC32: 5}))
	members, _, err := e.p.PackageMembers(e.ctx, "prep-1", -1, master.Page{Limit: 10})
	e.ok("PackageMembers", err)
	if got := members[1]; !got.Prepared || got.Size != 9001 || got.SHA256 != sum(9001) || got.CRC32 != tenant.KnownCRC32(0xCAFEF00D) || got.Path != archived[1].Path {
		e.Errorf("the prepared member reads back as %+v, want size 9001, its checksums and its path kept", got)
	}
	if members[0].Prepared || members[0] != archived[0] {
		e.Errorf("a member not prepared changed: %+v", members[0])
	}
	todo, err = e.p.PackageMembersToPrepare(e.ctx, "prep-1", 10)
	e.ok("PackageMembersToPrepare again", err)
	if len(todo) != 2 || todo[0].Ord != 0 || todo[1].Ord != 2 {
		e.Errorf("the members left to prepare are %+v, want 0 and 2", todo)
	}
	e.wantInvalid("a record with no checksum", e.p.RecordPreparedMember(e.ctx, "prep-1", 0, tenant.PreparedMember{Size: 1}), "SHA-256")
	e.wantInvalid("a record of a negative size", e.p.RecordPreparedMember(e.ctx, "prep-1", 0, tenant.PreparedMember{Size: -1, SHA256: sum(1)}), "size")
	e.wantKind("a record of bytes written to another storage than the package's", e.p.RecordPreparedMember(e.ctx, "prep-1", 0, tenant.PreparedMember{Size: 1, SHA256: sum(1), Storage: "elsewhere"}), fault.Precondition)
	e.wantKind("a record of no such member", e.p.RecordPreparedMember(e.ctx, "prep-1", 7, first), fault.NotFound)
	e.wantKind("a record of no such package", e.p.RecordPreparedMember(e.ctx, "no-such", 0, first), fault.NotFound)

	// Ready only when every member is prepared.
	_, err = e.p.SetPackageState(e.ctx, "prep-1", tenant.PackageStateChange{State: tenant.PackageReady, ETag: "tag", Bytes: 1})
	e.wantKind("ready with members not prepared", err, fault.Precondition)
	if err != nil && !strings.Contains(fault.Message(err), "2 of its members") {
		e.Errorf("the refusal says %q, want the count of members not prepared", fault.Message(err))
	}
	e.wantPackage("prep-1", tenant.PackagePreparing, "")
	e.wantDownloadEvents(tenant.EventDownloadReady)
	e.ok("RecordPreparedMember 0", e.p.RecordPreparedMember(e.ctx, "prep-1", 0, tenant.PreparedMember{Size: 100, SHA256: sum(100), CRC32: 1}))
	e.ok("RecordPreparedMember 2", e.p.RecordPreparedMember(e.ctx, "prep-1", 2, tenant.PreparedMember{Size: 200, SHA256: sum(200), CRC32: 2}))
	if todo, err := e.p.PackageMembersToPrepare(e.ctx, "prep-1", 10); err != nil || len(todo) != 0 {
		e.Errorf("members to prepare after all are: %+v (%v), want none", todo, err)
	}
	ready, err := e.p.SetPackageState(e.ctx, "prep-1", tenant.PackageStateChange{State: tenant.PackageReady, ETag: "tag", Bytes: 9301, At: at(70)})
	e.ok("SetPackageState ready", err)
	if ready.State != tenant.PackageReady || ready.ETag != "tag" || ready.Bytes != 9301 || ready.Files != 3 || !ready.Usable(at(71)) {
		e.Errorf("a package made ready is %+v", ready)
	}
	// Once ready, nothing of it is recorded again.
	e.ok("RecordPreparedMember of a member already prepared, after ready", e.p.RecordPreparedMember(e.ctx, "prep-1", 0, first))
	if _, err := e.p.SetPackageState(e.ctx, "prep-1", tenant.PackageStateChange{State: tenant.PackageReady, ETag: "tag", Bytes: 9301}); err != nil {
		e.Errorf("ready again: %v", err)
	}
	ev := e.wantDownloadEvents(tenant.EventDownloadReady, "prep-1")
	if len(ev) == 1 && (ev[0].Files != 3 || ev[0].Bytes != 9301 || ev[0].Parts != 1) {
		e.Errorf("the ready event is %+v, want 3 files, 9301 bytes, 1 part", ev[0])
	}
	if ids, _ := e.p.PackagesPreparing(e.ctx, at(60), 10); len(ids) != 0 {
		e.Errorf("a package made ready is still work to do: %v", ids)
	}
	// A package served as archived is never prepared.
	plain := e.makePackage("plain", 2, a.files[3])
	if todo, err := e.p.PackageMembersToPrepare(e.ctx, plain.ID, 10); err != nil || len(todo) != 0 {
		e.Errorf("a package served as archived has members to prepare: %+v (%v)", todo, err)
	}
	e.wantKind("a record of a member of a package served as archived",
		e.p.RecordPreparedMember(e.ctx, plain.ID, 0, first), fault.Precondition)
	// The rules of what a prepared package is.
	bad := newPreparing("bad", 3)
	bad.PreparedStorage = ""
	_, err = e.p.CreatePackage(e.ctx, bad, e.membersOf(a.files[0]), nil, at(50), e.audit())
	e.wantInvalid("a prepared package with no storage", err, "storage")
	bad = newPreparing("bad", 3)
	bad.State, bad.ETag = tenant.PackageReady, "e"
	_, err = e.p.CreatePackage(e.ctx, bad, e.membersOf(a.files[0]), nil, at(50), e.audit())
	e.wantInvalid("a package in another syntax made ready", err, "preparing")
	bad = newPreparing("bad", 3)
	bad.PartBytes = 5000
	_, err = e.p.CreatePackage(e.ctx, bad, e.membersOf(a.files[0]), nil, at(50), e.audit())
	e.wantInvalid("a prepared package cut by a part size", err, "part size")
	bad = newPackage("bad", 3)
	bad.PreparedStorage = "store"
	_, err = e.p.CreatePackage(e.ctx, bad, e.membersOf(a.files[0]), nil, at(50), e.audit())
	e.wantInvalid("a package as archived with a prepared storage", err, "no prepared storage")
}

// testPackagesLeaveOut guards a member that cannot be converted: it leaves a
// preparing package, which numbers the members after it again and keeps their
// order, changes the files and bytes, and names it as left out after those
// already named; the last member of a package cannot leave it, nor can one
// leave a package that is ready or gone.
func testPackagesLeaveOut(e *cenv) {
	a, _ := e.setupTwo()
	p := newPreparing("leave", 1)
	_, err := e.p.CreatePackage(e.ctx, p, e.membersOf(a.files[0], a.files[1], a.files[2], a.files[3]),
		[]tenant.PackageLeftOut{{Ref: "first", Reason: "deleted"}}, at(50), e.audit())
	e.ok("CreatePackage", err)
	before := e.membersOf(a.files[0], a.files[1], a.files[2], a.files[3])
	var total int64
	for _, m := range before {
		total += m.Size
	}
	got, err := e.p.LeavePreparedMemberOut(e.ctx, "leave", 1, tenant.PackageLeftOut{Ref: a.files[1].SOPInstanceUID, Reason: "no coder"})
	e.ok("LeavePreparedMemberOut", err)
	if got.Files != 3 || got.Bytes != total-before[1].Size || got.Parts != 1 || got.State != tenant.PackagePreparing {
		e.Errorf("the package after a member left is %+v, want 3 files, %d bytes, 1 part, preparing", got, total-before[1].Size)
	}
	members, _, err := e.p.PackageMembers(e.ctx, "leave", -1, master.Page{Limit: 10})
	e.ok("PackageMembers", err)
	want := []tenant.PackageMember{before[0], before[2], before[3]}
	if len(members) != 3 {
		e.Fatalf("%d members after one left, want 3", len(members))
	}
	for i := range want {
		want[i].Ord = i
		if members[i] != want[i] {
			e.Errorf("member %d is %+v, want %+v", i, members[i], want[i])
		}
	}
	out, err := e.p.PackageLeftOut(e.ctx, "leave")
	e.ok("PackageLeftOut", err)
	if len(out) != 2 || out[0].Ref != "first" || out[1].Ref != a.files[1].SOPInstanceUID || out[1].Reason != "no coder" {
		e.Errorf("the left-out rows are %+v, want the first and the one that left, in order", out)
	}
	e.ok("RecordPreparedMember after a renumber", e.p.RecordPreparedMember(e.ctx, "leave", 1, tenant.PreparedMember{Size: 3, SHA256: sum(3), CRC32: 3}))
	todo, err := e.p.PackageMembersToPrepare(e.ctx, "leave", 10)
	e.ok("PackageMembersToPrepare", err)
	if len(todo) != 2 || todo[0].SOPInstanceUID != a.files[0].SOPInstanceUID || todo[1].SOPInstanceUID != a.files[3].SOPInstanceUID {
		e.Errorf("the members left to prepare are %+v, want the first and the last instance", todo)
	}
	_, err = e.p.LeavePreparedMemberOut(e.ctx, "leave", 9, tenant.PackageLeftOut{Ref: "x", Reason: "y"})
	e.wantKind("a member that is not there leaving", err, fault.NotFound)
	_, err = e.p.LeavePreparedMemberOut(e.ctx, "leave", 0, tenant.PackageLeftOut{Ref: "", Reason: "y"})
	e.wantInvalid("a member left out with no reference", err, "left-out reference")

	// The last member stays: the package ends instead.
	e.makePreparing("one", 2, a.files[0])
	_, err = e.p.LeavePreparedMemberOut(e.ctx, "one", 0, tenant.PackageLeftOut{Ref: "x", Reason: "y"})
	e.wantKind("the last member leaving", err, fault.Precondition)
	// A package that is ready or gone loses none.
	ok := e.makePreparing("done", 3, a.files[0])
	e.ok("RecordPreparedMember", e.p.RecordPreparedMember(e.ctx, ok.ID, 0, tenant.PreparedMember{Size: 1, SHA256: sum(1)}))
	_, err = e.p.SetPackageState(e.ctx, "done", tenant.PackageStateChange{State: tenant.PackageReady, ETag: "t"})
	e.ok("SetPackageState ready", err)
	_, err = e.p.LeavePreparedMemberOut(e.ctx, "done", 0, tenant.PackageLeftOut{Ref: "x", Reason: "y"})
	e.wantKind("a member leaving a ready package", err, fault.Precondition)
}

// testPackageEvents guards the events of a package's life: a revoke writes
// download_revoked once (a second revoke none), a package that is made gone
// by SetPackageState or by a change to what it holds writes download_gone once
// with its counts, the expiry is told once for each package that expired
// without being revoked or gone, at the second it is reached and not before,
// and no event carries anything but the package's id and counts.
func testPackageEvents(e *cenv) {
	a, _ := e.setupTwo()
	mk := func(id string, n int, expires int, f tenant.ReceivedFile) {
		p := newPackage(id, n)
		p.Expires = at(expires)
		_, err := e.p.CreatePackage(e.ctx, p, e.membersOf(f), nil, at(50), e.audit())
		e.ok("CreatePackage "+id, err)
	}
	mk("revoked", 1, 100000, a.files[0])
	mk("gone", 2, 100000, a.files[1])
	mk("lapses", 3, 300, a.files[2])
	mk("lapsed-revoked", 4, 300, a.files[3])
	mk("lapsed-gone", 5, 300, a.files[4])
	mk("lives", 6, 100000, a.files[0])
	_, err := e.p.RevokePackage(e.ctx, "revoked", at(60), e.audit())
	e.ok("RevokePackage", err)
	_, err = e.p.RevokePackage(e.ctx, "revoked", at(61), e.audit())
	e.ok("RevokePackage again", err)
	rev := e.wantDownloadEvents(tenant.EventDownloadRevoked, "revoked")
	if len(rev) == 1 && (rev[0].Files != 1 || rev[0].Parts != 1 || rev[0].Bytes != a.files[0].Size) {
		e.Errorf("the revoke event is %+v, want 1 file of %d bytes in 1 part", rev[0], a.files[0].Size)
	}
	_, err = e.p.SetPackageState(e.ctx, "gone", tenant.PackageStateChange{State: tenant.PackageGone, Reason: "an instance it holds was deleted", At: at(62)})
	e.ok("SetPackageState gone", err)
	_, err = e.p.SetPackageState(e.ctx, "gone", tenant.PackageStateChange{State: tenant.PackageGone, Reason: "again"})
	e.ok("SetPackageState gone again", err)
	e.wantDownloadEvents(tenant.EventDownloadGone, "gone")
	_, err = e.p.RevokePackage(e.ctx, "lapsed-revoked", at(63), e.audit())
	e.ok("RevokePackage lapsed-revoked", err)
	_, err = e.p.SetPackageState(e.ctx, "lapsed-gone", tenant.PackageStateChange{State: tenant.PackageGone, Reason: "an instance it holds was deleted"})
	e.ok("SetPackageState lapsed-gone", err)

	// The expiry is told at the second it is reached, once.
	n, err := e.p.EndExpiredPackages(e.ctx, at(299), 10)
	if err != nil || n != 0 {
		e.Errorf("a notice of expiry before it told %d (%v), want 0", n, err)
	}
	n, err = e.p.EndExpiredPackages(e.ctx, at(300), 1)
	if err != nil || n != 1 {
		e.Errorf("the notice of expiry at its second told %d (%v), want the one package", n, err)
	}
	n, err = e.p.EndExpiredPackages(e.ctx, at(400), 10)
	if err != nil || n != 0 {
		e.Errorf("a second notice told %d (%v), want 0: a package is told once", n, err)
	}
	e.wantDownloadEvents(tenant.EventDownloadExpired, "lapses")
	_, err = e.p.EndExpiredPackages(e.ctx, at(400), 0)
	e.wantKind("a notice of no packages", err, fault.Invalid)
	e.wantDownloadEvents(tenant.EventDownloadRevoked, "revoked", "lapsed-revoked")
	e.wantDownloadEvents(tenant.EventDownloadGone, "gone", "lapsed-gone")
}

// testPackagePreparedBytes guards the removal of a prepared package's bytes
// when it ends: a package revoked, gone or expired whose bytes are still on
// its storage is listed with why it ended, a package still live or served as
// archived is not, recording the removal writes its audit entry once and takes
// the package off the list, and the sweep keeps the row of an ended package
// until its bytes are recorded removed. The total the prepared copies hold
// counts the members written until their removal is recorded.
func testPackagePreparedBytes(e *cenv) {
	a, _ := e.setupTwo()
	mk := func(id string, n int, expires int, f tenant.ReceivedFile) {
		p := newPreparing(id, n)
		p.Expires = at(expires)
		_, err := e.p.CreatePackage(e.ctx, p, e.membersOf(f), nil, at(50), e.audit())
		e.ok("CreatePackage "+id, err)
	}
	mk("live", 1, 100000, a.files[0])
	mk("revoked", 2, 100000, a.files[1])
	mk("gone", 3, 100000, a.files[2])
	mk("expired", 4, 300, a.files[3])
	e.makePackage("as-archived", 5, a.files[4])
	// What the prepared copies hold counts the members written, of a package
	// that ended too, until their removal is recorded.
	e.ok("RecordPreparedMember live", e.p.RecordPreparedMember(e.ctx, "live", 0, tenant.PreparedMember{Size: 100, SHA256: sum(100), CRC32: 1}))
	e.ok("RecordPreparedMember revoked", e.p.RecordPreparedMember(e.ctx, "revoked", 0, tenant.PreparedMember{Size: 20, SHA256: sum(20), CRC32: 2}))
	held := func(want int64) {
		e.Helper()
		got, err := e.p.PreparedBytes(e.ctx)
		e.ok("PreparedBytes", err)
		if got != want {
			e.Errorf("the prepared copies hold %d bytes, want %d", got, want)
		}
	}
	held(120)
	// The converted copies count against the tenant's quota as the files
	// beside them do, until their removal is recorded.
	counted := func(want int64) {
		e.Helper()
		use, err := e.quotaOf().QuotaUse(e.ctx)
		e.ok("QuotaUse", err)
		if use.PreparedBytes != want || use.Bytes() != use.HeldBytes+use.PurgeBytes+use.ReceivingBytes+want {
			e.Errorf("the quota counts %d prepared bytes and %d in all, want %d prepared on the %d the files hold", use.PreparedBytes, use.Bytes(), want, use.HeldBytes)
		}
		if use.Instances() != use.HeldInstances+use.PurgeInstances+use.ReceivingInstances {
			e.Errorf("the quota counts %d instances: prepared copies are no instances", use.Instances())
		}
	}
	counted(120)
	_, err := e.p.RevokePackage(e.ctx, "revoked", at(60), e.audit())
	e.ok("RevokePackage", err)
	held(120)
	counted(120)
	_, err = e.p.SetPackageState(e.ctx, "gone", tenant.PackageStateChange{State: tenant.PackageGone, Reason: "an instance it holds was deleted"})
	e.ok("SetPackageState", err)
	_, err = e.p.RevokePackage(e.ctx, "as-archived", at(60), e.audit())
	e.ok("RevokePackage of one served as archived", err)

	why := func(now int) map[string]string {
		e.Helper()
		got, err := e.p.PackagesWithPreparedBytes(e.ctx, at(now), 10)
		e.ok("PackagesWithPreparedBytes", err)
		out := map[string]string{}
		for _, c := range got {
			if c.Storage != "store" || c.Files != 1 {
				e.Errorf("the prepared bytes of %s are %+v, want one file on store", c.ID, c)
			}
			out[c.ID] = c.Why
		}
		return out
	}
	got := why(200)
	if len(got) != 2 || got["revoked"] != tenant.PreparedEndRevoked || got["gone"] != tenant.PreparedEndGone {
		e.Errorf("at 200 s the packages with bytes to remove are %v, want revoked and gone", got)
	}
	got = why(300)
	if len(got) != 3 || got["expired"] != tenant.PreparedEndExpired {
		e.Errorf("at 300 s the packages with bytes to remove are %v, want the expired one too", got)
	}
	_, err = e.p.PackagesWithPreparedBytes(e.ctx, at(300), 0)
	e.wantKind("a list of no packages", err, fault.Invalid)

	// The sweep keeps what has bytes on a storage, and removes the rest.
	n, err := e.p.DeletePackagesEndedBefore(e.ctx, at(1000), 10)
	e.ok("DeletePackagesEndedBefore", err)
	if n != 1 {
		e.Errorf("the sweep removed %d packages, want only the revoked one served as archived", n)
	}
	e.wantKind("a removal recorded from another storage than the package's", e.p.RecordPreparedRemoved(e.ctx, "revoked", "elsewhere", e.audit()), fault.Precondition)
	first := e.audit()
	e.ok("RecordPreparedRemoved", e.p.RecordPreparedRemoved(e.ctx, "revoked", "store", first))
	if !e.auditIDs()[first.ID] {
		e.Errorf("recording the removal wrote no audit entry")
	}
	again := e.audit()
	e.ok("RecordPreparedRemoved again", e.p.RecordPreparedRemoved(e.ctx, "revoked", "store", again))
	if e.auditIDs()[again.ID] {
		e.Errorf("a second record of the removal wrote a second audit entry")
	}
	held(100)
	counted(100)
	got = why(300)
	if len(got) != 2 || got["revoked"] != "" {
		e.Errorf("after the record the packages with bytes to remove are %v, want gone and expired", got)
	}
	if n, err := e.p.DeletePackagesEndedBefore(e.ctx, at(1000), 10); err != nil || n != 1 {
		e.Errorf("the sweep after the record removed %d (%v), want only the revoked package, whose bytes are recorded removed", n, err)
	}
	e.wantKind("a record for no such package", e.p.RecordPreparedRemoved(e.ctx, "no-such", "store", e.audit()), fault.NotFound)
}
