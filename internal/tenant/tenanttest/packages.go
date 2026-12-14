// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"fmt"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// packageOwner is the key the suite's packages are made by.
const packageOwner = "Alice1234567"

// membersOf returns the package members for the files, in order and in one
// part, with the checksums and sizes the catalog holds for them now.
func (e *cenv) membersOf(files ...tenant.ReceivedFile) []tenant.PackageMember {
	e.Helper()
	uids := make([]string, len(files))
	for i, f := range files {
		uids[i] = f.SOPInstanceUID
	}
	held, err := e.p.InstanceChecksums(e.ctx, uids)
	e.ok("InstanceChecksums", err)
	out := make([]tenant.PackageMember, len(files))
	for i, f := range files {
		c, ok := held[f.SOPInstanceUID]
		if !ok {
			e.Fatalf("instance %s is not held", f.SOPInstanceUID)
		}
		out[i] = tenant.PackageMember{Ord: i, SOPInstanceUID: f.SOPInstanceUID, Path: fmt.Sprintf("m%d/%s.dcm", i, f.SOPInstanceUID),
			Size: f.Size, SHA256: c.ArchivedSHA256, CRC32: c.CRC32}
	}
	return out
}

// newPackage returns a package that is valid but for its members, named id
// and linked by the token made from n.
func newPackage(id string, n int) tenant.NewPackage {
	return tenant.NewPackage{ID: id, OwnerKey: packageOwner, Expires: at(100000), State: tenant.PackageReady, Format: tenant.PackageTar,
		Layout: tenant.PackagePlain, PathTemplate: "{patient}/{study}/{series}/{sop}.dcm", PartBytes: 0, FixedTime: at(3),
		SafePathVersion: 1, TokenSHA256: sum(5000 + n), ETag: "e-" + id, Description: "lab export"}
}

// makePackage stores a package of the files at second 50 and returns it.
func (e *cenv) makePackage(id string, n int, files ...tenant.ReceivedFile) tenant.Package {
	e.Helper()
	p, err := e.p.CreatePackage(e.ctx, newPackage(id, n), e.membersOf(files...), nil, at(50), e.audit())
	e.ok("CreatePackage "+id, err)
	return p
}

// wantPackage fails unless the package of the id is in the state, with the
// reason (empty unless it is gone).
func (e *cenv) wantPackage(id string, state tenant.PackageState, reason string) tenant.Package {
	e.Helper()
	p, err := e.p.Package(e.ctx, id)
	e.ok("Package "+id, err)
	if p.State != state || p.GoneReason != reason {
		e.Errorf("package %s is %s (%q), want %s (%q)", id, p.State, p.GoneReason, state, reason)
	}
	return p
}

// wantInvalid fails unless err is an Invalid refusal whose message holds the
// text.
func (e *cenv) wantInvalid(what string, err error, text string) {
	e.Helper()
	e.wantKind(what, err, fault.Invalid)
	if err != nil && !strings.Contains(fault.Message(err), text) {
		e.Errorf("%s: message %q does not say %q", what, fault.Message(err), text)
	}
}

// testPackagesStored guards a package as stored: every field and every
// member reads back as written (members in order of Ord, in pages, by part;
// a CRC-32 known and unknown; the left-out rows in the order given), the
// totals are the members', the audit entry is written with it, the id and
// the link's token are each held once (Conflict, nothing stored), and a
// package is found by the SHA-256 of its token.
func testPackagesStored(e *cenv) {
	a, _ := e.setupTwo()
	members := e.membersOf(a.files...)
	// Three parts of two members each; one member's CRC-32 is unknown.
	for i := range members {
		members[i].Part = i / 2
	}
	members[4].CRC32 = tenant.CRC32{}
	p := newPackage("pkg-one", 1)
	p.PartBytes = 5000
	p.Layout = tenant.PackageBagIt
	p.Format = tenant.PackageZip
	p.TransferSyntax = ""
	p.Masked = true
	leftOut := []tenant.PackageLeftOut{{Ref: "2.25.9.9", Reason: "deleted"}, {Ref: "2.25.8.8 revision 1", Reason: "replaced by revision 2"}}
	audit := e.audit()
	made, err := e.p.CreatePackage(e.ctx, p, members, leftOut, at(50), audit)
	e.ok("CreatePackage", err)
	var total int64
	for _, m := range members {
		total += m.Size
	}
	if made.ID != "pkg-one" || made.OwnerKey != packageOwner || !made.Created.Equal(at(50)) || !made.Expires.Equal(at(100000)) ||
		!made.Revoked.IsZero() || made.State != tenant.PackageReady || made.GoneReason != "" || made.Format != tenant.PackageZip ||
		made.Layout != tenant.PackageBagIt || made.PathTemplate != p.PathTemplate || made.PartBytes != 5000 || !made.FixedTime.Equal(at(3)) ||
		made.SafePathVersion != 1 || made.TokenSHA256 != p.TokenSHA256 || made.ETag != "e-pkg-one" || made.Files != 6 || made.Bytes != total ||
		made.Parts != 3 || !made.Masked || made.Description != "lab export" {
		e.Errorf("CreatePackage answers %+v, want what was given and totals of 6 files, %d bytes, 3 parts", made, total)
	}
	got, err := e.p.Package(e.ctx, "pkg-one")
	e.ok("Package", err)
	if got != made {
		e.Errorf("the package reads back as %+v, want %+v", got, made)
	}
	byToken, err := e.p.PackageByToken(e.ctx, p.TokenSHA256)
	e.ok("PackageByToken", err)
	if byToken != made {
		e.Errorf("the package by its token reads back as %+v, want %+v", byToken, made)
	}
	if !e.auditIDs()[audit.ID] {
		e.Errorf("a stored package wrote no audit entry")
	}
	e.wantKind("Package of no such id", func() error { _, err := e.p.Package(e.ctx, "no-such"); return err }(), fault.NotFound)
	e.wantKind("PackageByToken of no such token", func() error { _, err := e.p.PackageByToken(e.ctx, sum(1)); return err }(), fault.NotFound)

	read := allPages(e.penv, 4, func(pg master.Page) ([]tenant.PackageMember, string, error) {
		return e.p.PackageMembers(e.ctx, "pkg-one", -1, pg)
	})
	if len(read) != len(members) {
		e.Fatalf("the members read back %d, want %d", len(read), len(members))
	}
	for i := range members {
		if read[i] != members[i] {
			e.Errorf("member %d reads back as %+v, want %+v", i, read[i], members[i])
		}
	}
	second := allPages(e.penv, 1, func(pg master.Page) ([]tenant.PackageMember, string, error) {
		return e.p.PackageMembers(e.ctx, "pkg-one", 1, pg)
	})
	if len(second) != 2 || second[0] != members[2] || second[1] != members[3] {
		e.Errorf("part 1 reads back as %+v, want members 2 and 3", second)
	}
	if none, next, err := e.p.PackageMembers(e.ctx, "pkg-one", 7, master.Page{Limit: 10}); err != nil || len(none) != 0 || next != "" {
		e.Errorf("a part the package lacks lists %+v, %q, %v; want nothing", none, next, err)
	}
	_, _, err = e.p.PackageMembers(e.ctx, "no-such", -1, master.Page{Limit: 10})
	e.wantKind("PackageMembers of no such package", err, fault.NotFound)
	_, _, err = e.p.PackageMembers(e.ctx, "pkg-one", -2, master.Page{Limit: 10})
	e.wantKind("PackageMembers of part -2", err, fault.Invalid)
	_, _, err = e.p.PackageMembers(e.ctx, "pkg-one", -1, master.Page{Limit: 0})
	e.wantKind("PackageMembers with no limit", err, fault.Invalid)
	_, _, err = e.p.PackageMembers(e.ctx, "pkg-one", 1, master.Page{Limit: 1, Cursor: "x"})
	e.wantKind("PackageMembers with a cursor not made here", err, fault.Invalid)
	_, cur, err := e.p.PackageMembers(e.ctx, "pkg-one", -1, master.Page{Limit: 1})
	e.ok("PackageMembers", err)
	_, _, err = e.p.PackageMembers(e.ctx, "pkg-one", 0, master.Page{Limit: 1, Cursor: cur})
	e.wantKind("PackageMembers with the cursor of another part", err, fault.Invalid)

	out, err := e.p.PackageLeftOut(e.ctx, "pkg-one")
	e.ok("PackageLeftOut", err)
	if len(out) != 2 || out[0] != leftOut[0] || out[1] != leftOut[1] {
		e.Errorf("the left-out rows read back as %+v, want %+v in order", out, leftOut)
	}
	_, err = e.p.PackageLeftOut(e.ctx, "no-such")
	e.wantKind("PackageLeftOut of no such package", err, fault.NotFound)

	// The id and the token are each held once; a refused create stores nothing.
	other := newPackage("pkg-two", 2)
	otherMembers := e.membersOf(a.files[0])
	same := newPackage("pkg-one", 3)
	_, err = e.p.CreatePackage(e.ctx, same, otherMembers, nil, at(51), e.audit())
	e.wantKind("a second package of the id", err, fault.Conflict)
	same = newPackage("pkg-two", 1)
	_, err = e.p.CreatePackage(e.ctx, same, otherMembers, nil, at(51), e.audit())
	e.wantKind("a second package of the token", err, fault.Conflict)
	if _, err := e.p.Package(e.ctx, "pkg-two"); fault.KindOf(err) != fault.NotFound {
		e.Errorf("a refused package was stored: %v", err)
	}
	if again, err := e.p.CreatePackage(e.ctx, other, otherMembers, nil, at(52), e.audit()); err != nil || again.ID != "pkg-two" {
		e.Errorf("a package of a new id and token after the refusals: %+v, %v", again, err)
	}
	if n, _ := e.packageMembersCount("pkg-one"); n != 6 {
		e.Errorf("the first package has %d members after the others, want 6", n)
	}
}

// testPackagesPerOwnerBound guards the bound the port counts inside the
// transaction that stores a package: with MaxPerOwner n, the owner's (n+1)th
// live package is a Precondition failure that stores nothing, a revoked
// package does not count, and a negative bound is refused.
func testPackagesPerOwnerBound(e *cenv) {
	a, _ := e.setupTwo()
	create := func(id string, n int, expires int) error {
		p := newPackage(id, n)
		p.MaxPerOwner = 2
		p.Expires = at(expires)
		_, err := e.p.CreatePackage(e.ctx, p, e.membersOf(a.files[0]), nil, at(50), e.audit())
		return err
	}
	e.ok("the first package", create("bound-1", 1, 100000))
	e.ok("the second package", create("bound-2", 2, 100000))
	err := create("bound-3", 3, 100000)
	e.wantKind("a third package past the bound", err, fault.Precondition)
	if err != nil && !strings.Contains(fault.Message(err), "download.packages-per-key") {
		e.Errorf("the refusal says %q", fault.Message(err))
	}
	if _, err := e.p.Package(e.ctx, "bound-3"); fault.KindOf(err) != fault.NotFound {
		e.Errorf("a package past the bound was stored: %v", err)
	}
	_, err = e.p.RevokePackage(e.ctx, "bound-2", at(60), e.audit())
	e.ok("RevokePackage", err)
	e.ok("a package after a revoke", create("bound-4", 4, 100000))
	e.wantKind("a package past the bound again", create("bound-5", 5, 100000), fault.Precondition)
	bad := newPackage("bound-neg", 6)
	bad.MaxPerOwner = -1
	_, err = e.p.CreatePackage(e.ctx, bad, e.membersOf(a.files[0]), nil, at(50), e.audit())
	e.wantInvalid("a negative bound", err, "bound")
}

// packageMembersCount counts the members a package lists.
func (e *cenv) packageMembersCount(id string) (int, error) {
	e.Helper()
	all := allPages(e.penv, 1000, func(pg master.Page) ([]tenant.PackageMember, string, error) {
		return e.p.PackageMembers(e.ctx, id, -1, pg)
	})
	return len(all), nil
}

// testPackageRefusals guards what a package refuses: each rule of the port
// is an Invalid refusal that says what is wrong, and a member that is not
// held, or held with another checksum than the package's, is a Precondition
// failure naming the first such member; nothing is stored for any.
func testPackageRefusals(e *cenv) {
	a, _ := e.setupTwo()
	good := func() (tenant.NewPackage, []tenant.PackageMember, []tenant.PackageLeftOut) {
		m := e.membersOf(a.files[0], a.files[1], a.files[2], a.files[3])
		m[2].Part, m[3].Part = 1, 1
		p := newPackage("pkg-bad", 1)
		p.PartBytes = 3000
		return p, m, []tenant.PackageLeftOut{{Ref: "x", Reason: "deleted"}}
	}
	long := strings.Repeat("x", tenant.MaxPackageDescription+1)
	type change func(*tenant.NewPackage, *[]tenant.PackageMember, *[]tenant.PackageLeftOut)
	cases := []struct {
		name string
		do   change
		say  string
	}{
		{"an empty id", func(p *tenant.NewPackage, _ *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) { p.ID = "" }, "package id"},
		{"an owner that is no key's id", func(p *tenant.NewPackage, _ *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) { p.OwnerKey = "a b" }, "owner"},
		{"an expiry not after the time made", func(p *tenant.NewPackage, _ *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) { p.Expires = at(50) }, "expires after"},
		{"a state gone", func(p *tenant.NewPackage, _ *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) {
			p.State = tenant.PackageGone
		}, "ready or preparing"},
		{"a format rar", func(p *tenant.NewPackage, _ *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) { p.Format = "rar" }, "tar or zip"},
		{"a layout tree", func(p *tenant.NewPackage, _ *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) { p.Layout = "tree" }, "plain, bagit or media"},
		{"a transfer syntax that is no UID", func(p *tenant.NewPackage, _ *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) {
			p.TransferSyntax = "jpeg"
		}, "UID"},
		{"a negative part size", func(p *tenant.NewPackage, _ *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) { p.PartBytes = -1 }, "part size"},
		{"no path rule version", func(p *tenant.NewPackage, _ *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) {
			p.SafePathVersion = 0
		}, "version of the path rule"},
		{"no token hash", func(p *tenant.NewPackage, _ *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) {
			p.TokenSHA256 = tenant.SHA256{}
		}, "token"},
		{"a ready package with no etag", func(p *tenant.NewPackage, _ *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) { p.ETag = "" }, "etag"},
		{"a description over the bound", func(p *tenant.NewPackage, _ *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) {
			p.Description = long
		}, "description"},
		{"a description with a control character", func(p *tenant.NewPackage, _ *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) {
			p.Description = "a\nb"
		}, "control"},
		{"no members", func(_ *tenant.NewPackage, m *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) { *m = nil }, "1 to"},
		{"members not numbered from 0", func(_ *tenant.NewPackage, m *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) { (*m)[1].Ord = 5 }, "numbered from 0 in order"},
		{"a part that skips one", func(_ *tenant.NewPackage, m *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) {
			(*m)[2].Part, (*m)[3].Part = 2, 2
		}, "run from 0"},
		{"parts that go back", func(_ *tenant.NewPackage, m *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) { (*m)[3].Part = 0 }, "run from 0"},
		{"a later part in a package with no part bound before a full part", func(p *tenant.NewPackage, _ *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) { p.PartBytes = 0 }, "no part bound"},
		{"a path that repeats", func(_ *tenant.NewPackage, m *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) {
			(*m)[1].Path = (*m)[0].Path
		}, "once"},
		{"an instance that repeats", func(_ *tenant.NewPackage, m *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) {
			(*m)[1].SOPInstanceUID = (*m)[0].SOPInstanceUID
		}, "member once"},
		{"a path that leaves the archive", func(_ *tenant.NewPackage, m *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) {
			(*m)[0].Path = "a/../../b"
		}, "relative"},
		{"an absolute path", func(_ *tenant.NewPackage, m *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) {
			(*m)[0].Path = "/etc/x"
		}, "relative"},
		{"a path with a backslash", func(_ *tenant.NewPackage, m *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) {
			(*m)[0].Path = `a\b`
		}, "backslash"},
		{"a negative size", func(_ *tenant.NewPackage, m *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) { (*m)[0].Size = -1 }, "size"},
		{"a member with no checksum", func(_ *tenant.NewPackage, m *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) {
			(*m)[0].SHA256 = tenant.SHA256{}
		}, "SHA-256"},
		{"an instance that is no UID", func(_ *tenant.NewPackage, m *[]tenant.PackageMember, _ *[]tenant.PackageLeftOut) {
			(*m)[0].SOPInstanceUID = "x"
		}, "SOP Instance UID"},
		{"a left-out row with no reason", func(_ *tenant.NewPackage, _ *[]tenant.PackageMember, l *[]tenant.PackageLeftOut) { (*l)[0].Reason = "" }, "left-out reason"},
		{"a left-out row with no reference", func(_ *tenant.NewPackage, _ *[]tenant.PackageMember, l *[]tenant.PackageLeftOut) { (*l)[0].Ref = "" }, "left-out reference"},
	}
	for _, c := range cases {
		p, m, l := good()
		c.do(&p, &m, &l)
		_, err := e.p.CreatePackage(e.ctx, p, m, l, at(50), e.audit())
		e.wantInvalid("CreatePackage with "+c.name, err, c.say)
	}

	// A member that is not held, and one held with other bytes: the first in
	// order is named.
	p, m, l := good()
	m[3].SOPInstanceUID = uidOf(3, 777777)
	_, err := e.p.CreatePackage(e.ctx, p, m, l, at(50), e.audit())
	e.wantKind("a member that is not held", err, fault.Precondition)
	if !strings.Contains(fault.Message(err), "member 3") || !strings.Contains(fault.Message(err), uidOf(3, 777777)) {
		e.Errorf("a member that is not held: message %q does not name member 3 and its instance", fault.Message(err))
	}
	p, m, l = good()
	m[1].SHA256 = sum(31337)
	m[3].SHA256 = sum(31338)
	_, err = e.p.CreatePackage(e.ctx, p, m, l, at(50), e.audit())
	e.wantKind("a member with another checksum", err, fault.Precondition)
	if !strings.Contains(fault.Message(err), "member 1 ") {
		e.Errorf("a member with another checksum: message %q does not name member 1 first", fault.Message(err))
	}
	// A package served in another transfer syntax holds the checksum of the
	// bytes it serves, which the catalog has not: only that the instance is
	// held is asked.
	p, m, l = good()
	p.TransferSyntax, p.PreparedStorage, p.PartBytes = "1.2.840.10008.1.2.4.90", "store", 0
	p.State = tenant.PackagePreparing
	p.ETag = ""
	m[2].Part, m[3].Part = 0, 0
	m[1].SHA256 = sum(31337)
	if _, err = e.p.CreatePackage(e.ctx, p, m, l, at(50), e.audit()); err != nil {
		e.Errorf("a package prepared in another transfer syntax is refused for its own checksums: %v", err)
	}
	e.wantPackage("pkg-bad", tenant.PackagePreparing, "")
}

// testPackageLists guards the list of packages: newest first by creation
// time and then id, paged with a cursor bound to its filter, kept to one
// owner or state, and hiding the expired unless asked, judged at the time
// the caller gives.
func testPackageLists(e *cenv) {
	a, b := e.setupTwo()
	const bob = "Bob123456789"
	made := func(id string, n int, owner string, seconds int, expires int, f tenant.ReceivedFile) {
		p := newPackage(id, n)
		p.OwnerKey, p.Expires = owner, at(expires)
		_, err := e.p.CreatePackage(e.ctx, p, e.membersOf(f), nil, at(seconds), e.audit())
		e.ok("CreatePackage "+id, err)
	}
	made("p1", 1, packageOwner, 10, 1000, a.files[0])
	made("p2", 2, bob, 20, 200, a.files[1])
	made("p3", 3, packageOwner, 20, 3000, b.files[0]) // the same second as p2: the id breaks the tie
	made("p4", 4, bob, 30, 4000, a.files[2])
	_, err := e.p.SetPackageState(e.ctx, "p4", tenant.PackageStateChange{State: tenant.PackageGone, Reason: "an instance it holds was deleted"})
	e.ok("SetPackageState", err)

	ids := func(f tenant.PackageFilter, limit int) []string {
		e.Helper()
		var out []string
		for _, p := range allPages(e.penv, limit, func(pg master.Page) ([]tenant.Package, string, error) { return e.p.ListPackages(e.ctx, f, pg) }) {
			out = append(out, p.ID)
		}
		return out
	}
	want := func(what string, got []string, w ...string) {
		e.Helper()
		if strings.Join(got, ",") != strings.Join(w, ",") {
			e.Errorf("%s lists %v, want %v", what, got, w)
		}
	}
	now := at(100)
	want("every package, newest first", ids(tenant.PackageFilter{Now: now}, 10), "p4", "p3", "p2", "p1")
	want("every package a page at a time", ids(tenant.PackageFilter{Now: now}, 1), "p4", "p3", "p2", "p1")
	want("the packages of one owner", ids(tenant.PackageFilter{OwnerKey: bob, Now: now}, 1), "p4", "p2")
	want("the packages that are gone", ids(tenant.PackageFilter{State: tenant.PackageGone, Now: now}, 10), "p4")
	want("the packages not expired at 500", ids(tenant.PackageFilter{Now: at(500)}, 10), "p4", "p3", "p1")
	want("the packages not expired at 5000", ids(tenant.PackageFilter{Now: at(5000)}, 10))
	want("the packages of every time at 5000", ids(tenant.PackageFilter{Now: at(5000), IncludeExpired: true}, 10), "p4", "p3", "p2", "p1")
	want("the packages of every time with no time given", ids(tenant.PackageFilter{IncludeExpired: true}, 10), "p4", "p3", "p2", "p1")

	_, _, err = e.p.ListPackages(e.ctx, tenant.PackageFilter{}, master.Page{Limit: 10})
	e.wantInvalid("a list that hides the expired with no time", err, "time")
	_, _, err = e.p.ListPackages(e.ctx, tenant.PackageFilter{State: "lost", Now: now}, master.Page{Limit: 10})
	e.wantInvalid("a list of a state there is not", err, "state")
	_, _, err = e.p.ListPackages(e.ctx, tenant.PackageFilter{OwnerKey: "a b", Now: now}, master.Page{Limit: 10})
	e.wantInvalid("a list of an owner that is no key", err, "owner")
	_, cur, err := e.p.ListPackages(e.ctx, tenant.PackageFilter{OwnerKey: bob, Now: now}, master.Page{Limit: 1})
	e.ok("ListPackages", err)
	_, _, err = e.p.ListPackages(e.ctx, tenant.PackageFilter{OwnerKey: packageOwner, Now: now}, master.Page{Limit: 1, Cursor: cur})
	e.wantKind("a cursor of one owner's list used for another's", err, fault.Invalid)
}

// testPackageLife guards a package's life: usable only while ready, not
// revoked and not expired at the time asked; revoking sets the time, writes
// its entry once, and a second revoke returns the package as it is and writes
// none; the state moves from preparing to ready and to gone and never back,
// a gone package keeping its first reason; and the sweep removes the
// packages that expired or were revoked before a time, with their members and
// left-out rows, at most as many as asked.
func testPackageLife(e *cenv) {
	a, _ := e.setupTwo()
	p := e.makePackage("life", 1, a.files[0], a.files[1])
	if !p.Usable(at(60)) || p.Usable(at(100000)) || p.Usable(at(200000)) {
		e.Errorf("a ready package is usable at 60 s (%v), and not at its expiry (%v) or after (%v)", p.Usable(at(60)), p.Usable(at(100000)), p.Usable(at(200000)))
	}
	first := e.audit()
	r, err := e.p.RevokePackage(e.ctx, "life", at(70), first)
	e.ok("RevokePackage", err)
	if !r.Revoked.Equal(at(70)) || r.Usable(at(71)) {
		e.Errorf("a revoked package is %+v, usable %v", r, r.Usable(at(71)))
	}
	if !e.auditIDs()[first.ID] {
		e.Errorf("a revoke wrote no audit entry")
	}
	again := e.audit()
	r2, err := e.p.RevokePackage(e.ctx, "life", at(80), again)
	e.ok("RevokePackage again", err)
	if !r2.Revoked.Equal(at(70)) || r2 != r {
		e.Errorf("a second revoke answers %+v, want the package as it was, revoked at 70 s", r2)
	}
	if e.auditIDs()[again.ID] {
		e.Errorf("a second revoke, which changed nothing, wrote an audit entry")
	}
	_, err = e.p.RevokePackage(e.ctx, "no-such", at(70), e.audit())
	e.wantKind("a revoke of no such package", err, fault.NotFound)
	got, err := e.p.Package(e.ctx, "life")
	e.ok("Package", err)
	if got != r {
		e.Errorf("the revoked package reads back as %+v, want %+v", got, r)
	}

	// The state: preparing to ready with its etag and size.
	prep := newPackage("prep", 2)
	prep.State, prep.ETag, prep.TransferSyntax, prep.PreparedStorage = tenant.PackagePreparing, "", "1.2.840.10008.1.2.4.90", "store"
	pm := e.membersOf(a.files[2])
	made, err := e.p.CreatePackage(e.ctx, prep, pm, nil, at(50), e.audit())
	e.ok("CreatePackage of a preparing package", err)
	if made.State != tenant.PackagePreparing || made.Usable(at(51)) {
		e.Errorf("a preparing package is %s, usable %v", made.State, made.Usable(at(51)))
	}
	e.ok("RecordPreparedMember", e.p.RecordPreparedMember(e.ctx, "prep", 0, tenant.PreparedMember{Size: 555, SHA256: sum(555), CRC32: 5}))
	_, err = e.p.SetPackageState(e.ctx, "prep", tenant.PackageStateChange{State: tenant.PackageReady})
	e.wantInvalid("ready with no etag", err, "etag")
	_, err = e.p.SetPackageState(e.ctx, "prep", tenant.PackageStateChange{State: tenant.PackageGone})
	e.wantInvalid("gone with no reason", err, "reason")
	_, err = e.p.SetPackageState(e.ctx, "prep", tenant.PackageStateChange{State: tenant.PackagePreparing})
	e.wantKind("a move to preparing", err, fault.Invalid)
	_, err = e.p.SetPackageState(e.ctx, "no-such", tenant.PackageStateChange{State: tenant.PackageReady, ETag: "e"})
	e.wantKind("a state change of no such package", err, fault.NotFound)
	ready, err := e.p.SetPackageState(e.ctx, "prep", tenant.PackageStateChange{State: tenant.PackageReady, ETag: "etag-2", Bytes: 555})
	e.ok("SetPackageState ready", err)
	if ready.State != tenant.PackageReady || ready.ETag != "etag-2" || ready.Bytes != 555 || !ready.Usable(at(51)) {
		e.Errorf("a prepared package is %+v", ready)
	}
	if same, err := e.p.SetPackageState(e.ctx, "prep", tenant.PackageStateChange{State: tenant.PackageReady, ETag: "other", Bytes: 9}); err != nil || same != ready {
		e.Errorf("ready again answers %+v, %v; want the package as it is", same, err)
	}
	gone, err := e.p.SetPackageState(e.ctx, "prep", tenant.PackageStateChange{State: tenant.PackageGone, Reason: "first reason"})
	e.ok("SetPackageState gone", err)
	if gone.State != tenant.PackageGone || gone.GoneReason != "first reason" || gone.Usable(at(51)) {
		e.Errorf("a package gone is %+v", gone)
	}
	if again, err := e.p.SetPackageState(e.ctx, "prep", tenant.PackageStateChange{State: tenant.PackageGone, Reason: "second reason"}); err != nil ||
		again.GoneReason != "first reason" {
		e.Errorf("gone again answers %+v, %v; want the first reason kept", again, err)
	}
	_, err = e.p.SetPackageState(e.ctx, "prep", tenant.PackageStateChange{State: tenant.PackageReady, ETag: "e"})
	e.wantKind("a package gone made ready", err, fault.Precondition)
	if same, err := e.p.SetPackageState(e.ctx, "life", tenant.PackageStateChange{State: tenant.PackageReady, ETag: "e"}); err != nil || same != r {
		e.Errorf("a ready package made ready answers %+v, %v; want it as it is", same, err)
	}

	// The sweep: "exp" expired at 300, "life" was revoked at 70, "live"
	// neither.
	exp := newPackage("exp", 3)
	exp.Expires = at(300)
	_, err = e.p.CreatePackage(e.ctx, exp, e.membersOf(a.files[3]), []tenant.PackageLeftOut{{Ref: "r", Reason: "deleted"}}, at(60), e.audit())
	e.ok("CreatePackage", err)
	e.makePackage("live", 4, a.files[4])
	_, err = e.p.DeletePackagesEndedBefore(e.ctx, at(1000), 0)
	e.wantKind("a sweep of no packages", err, fault.Invalid)
	_, err = e.p.DeletePackagesEndedBefore(e.ctx, at(1000), tenant.MaxPackageSweep+1)
	e.wantKind("a sweep over the bound", err, fault.Invalid)
	if n, err := e.p.DeletePackagesEndedBefore(e.ctx, at(70), 10); err != nil || n != 0 {
		e.Errorf("a sweep of what ended before the revoke removed %d (%v), want 0: ended at the time is not before it", n, err)
	}
	if n, err := e.p.DeletePackagesEndedBefore(e.ctx, at(1000), 1); err != nil || n != 1 {
		e.Fatalf("a sweep of at most 1 removed %d (%v), want 1", n, err)
	}
	if n, err := e.p.DeletePackagesEndedBefore(e.ctx, at(1000), 10); err != nil || n != 1 {
		e.Fatalf("the next sweep removed %d (%v), want the one left that ended", n, err)
	}
	left := allPages(e.penv, 10, func(pg master.Page) ([]tenant.Package, string, error) {
		return e.p.ListPackages(e.ctx, tenant.PackageFilter{IncludeExpired: true}, pg)
	})
	var names []string
	for _, p := range left {
		names = append(names, p.ID)
	}
	if strings.Join(names, ",") != "prep,live" {
		e.Errorf("after the sweeps the packages are %v, want prep and live (prep expires at 100000)", names)
	}
	for _, id := range []string{"life", "exp"} {
		_, _, err := e.p.PackageMembers(e.ctx, id, -1, master.Page{Limit: 10})
		e.wantKind("the members of a swept package "+id, err, fault.NotFound)
		_, err = e.p.PackageLeftOut(e.ctx, id)
		e.wantKind("the left-out rows of a swept package "+id, err, fault.NotFound)
	}
	if n, err := e.packageMembersCount("live"); err != nil || n != 1 {
		e.Errorf("a package the sweep left has %d members, want 1", n)
	}
}
