// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"bytes"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testPackageFiles guards the files an archive writes itself (a file-set's
// DICOMDIR, the table of instances, the list of what was left out): a package
// laid out as a file-set with a table keeps them by part and reads them back
// byte for byte in order of name, a part without any lists none, a package
// preparing takes its files when it is made ready (replacing none it held,
// and refusing them with a move to gone), the port refuses a file it cannot
// hold (an unknown name, a part the package lacks, no bytes, a name twice),
// and a file-set has no path template.
func testPackageFiles(e *cenv) {
	a, _ := e.setupTwo()
	members := e.membersOf(a.files...)
	for i := range members {
		members[i].Part = i / 3
	}
	p := newPackage("pkg-files", 1)
	p.Layout, p.PathTemplate, p.Metadata, p.PartBytes = tenant.PackageMedia, "", tenant.PackageMetaCSV, 5000
	dir0 := bytes.Repeat([]byte{0x44}, 2000)
	files := []tenant.PackageFile{
		{Part: 1, Name: tenant.PackageFileMetadataCSV, Content: []byte("a,b\r\n")},
		{Part: 0, Name: tenant.PackageFileMetadataCSV, Content: []byte("c,d\r\n")},
		{Part: 0, Name: tenant.PackageFileDICOMDIR, Content: dir0},
		{Part: 0, Name: tenant.PackageFileLeftOut, Content: []byte("# left out\n")},
	}
	p.Files = files
	made, err := e.p.CreatePackage(e.ctx, p, members, nil, at(50), e.audit())
	e.ok("CreatePackage as a file-set", err)
	if made.Layout != tenant.PackageMedia || made.Metadata != tenant.PackageMetaCSV || made.PathTemplate != "" {
		e.Errorf("the file-set package is %+v, want the media layout, a CSV table and no template", made)
	}
	if got, err := e.p.Package(e.ctx, "pkg-files"); err != nil || got != made {
		e.Errorf("the package reads back as %+v (%v), want %+v", got, err, made)
	}
	zero, err := e.p.PackageFiles(e.ctx, "pkg-files", 0)
	e.ok("PackageFiles of part 0", err)
	if len(zero) != 3 || zero[0].Name != tenant.PackageFileDICOMDIR || !bytes.Equal(zero[0].Content, dir0) ||
		zero[1].Name != tenant.PackageFileLeftOut || zero[2].Name != tenant.PackageFileMetadataCSV || string(zero[2].Content) != "c,d\r\n" {
		e.Errorf("part 0 holds %+v, want the DICOMDIR, left-out.txt and metadata.csv in order of name with their bytes", zero)
	}
	one, err := e.p.PackageFiles(e.ctx, "pkg-files", 1)
	e.ok("PackageFiles of part 1", err)
	if len(one) != 1 || one[0].Part != 1 || string(one[0].Content) != "a,b\r\n" {
		e.Errorf("part 1 holds %+v, want its own table", one)
	}
	if none, err := e.p.PackageFiles(e.ctx, "pkg-files", 5); err != nil || len(none) != 0 {
		e.Errorf("a part the package lacks lists %+v (%v), want none", none, err)
	}
	_, err = e.p.PackageFiles(e.ctx, "no-such", 0)
	e.wantKind("PackageFiles of no such package", err, fault.NotFound)
	_, err = e.p.PackageFiles(e.ctx, "pkg-files", -1)
	e.wantKind("PackageFiles of part -1", err, fault.Invalid)

	// What the port refuses to hold.
	refuse := func(what, text string, mod func(*tenant.NewPackage)) {
		e.Helper()
		q := newPackage("pkg-bad", 7)
		q.Files = []tenant.PackageFile{{Part: 0, Name: tenant.PackageFileMetadataCSV, Content: []byte("x")}}
		mod(&q)
		_, err := e.p.CreatePackage(e.ctx, q, e.membersOf(a.files[0]), nil, at(51), e.audit())
		e.wantInvalid(what, err, text)
	}
	refuse("a file of an unknown name", "computed file", func(q *tenant.NewPackage) { q.Files[0].Name = "notes.txt" })
	refuse("a file of a part the package lacks", "one of its parts", func(q *tenant.NewPackage) { q.Files[0].Part = 1 })
	refuse("a file of no bytes", "bytes", func(q *tenant.NewPackage) { q.Files[0].Content = nil })
	refuse("a file twice in a part", "once", func(q *tenant.NewPackage) { q.Files = append(q.Files, q.Files[0]) })
	refuse("a file-set with a path template", "no path template", func(q *tenant.NewPackage) { q.Layout, q.PathTemplate = tenant.PackageMedia, "{patient}" })
	refuse("a table that is not csv or jsonl", "metadata", func(q *tenant.NewPackage) { q.Metadata = "xml" })
	if _, err := e.p.Package(e.ctx, "pkg-bad"); fault.KindOf(err) != fault.NotFound {
		e.Errorf("a refused package was stored: %v", err)
	}

	// A package preparing takes its files when it is made ready.
	e.makePreparing("prep-files", 3, a.files[0])
	e.ok("RecordPreparedMember", e.p.RecordPreparedMember(e.ctx, "prep-files", 0, tenant.PreparedMember{Size: 100, SHA256: sum(100), CRC32: 1}))
	if got, err := e.p.PackageFiles(e.ctx, "prep-files", 0); err != nil || len(got) != 0 {
		e.Errorf("a package preparing holds files %+v (%v), want none", got, err)
	}
	_, err = e.p.SetPackageState(e.ctx, "prep-files", tenant.PackageStateChange{State: tenant.PackageReady, ETag: "tag", Files: []tenant.PackageFile{{Part: 2, Name: tenant.PackageFileLeftOut, Content: []byte("x")}}})
	e.wantInvalid("ready with a file of a part the package lacks", err, "one of its parts")
	e.wantPackage("prep-files", tenant.PackagePreparing, "")
	_, err = e.p.SetPackageState(e.ctx, "prep-files", tenant.PackageStateChange{State: tenant.PackageGone, Reason: "x", Files: files[:1]})
	e.wantInvalid("gone with files", err, "files")
	ready, err := e.p.SetPackageState(e.ctx, "prep-files", tenant.PackageStateChange{State: tenant.PackageReady, ETag: "tag", Bytes: 100,
		Files: []tenant.PackageFile{{Part: 0, Name: tenant.PackageFileLeftOut, Content: []byte("left\n")}}})
	e.ok("SetPackageState ready with files", err)
	if ready.State != tenant.PackageReady {
		e.Errorf("the package made ready is %+v", ready)
	}
	if got, err := e.p.PackageFiles(e.ctx, "prep-files", 0); err != nil || len(got) != 1 || string(got[0].Content) != "left\n" {
		e.Errorf("the files of a package made ready are %+v (%v), want the one given", got, err)
	}

	// A package that ended and was swept takes its files with it.
	if _, err := e.p.RevokePackage(e.ctx, "pkg-files", at(60), e.audit()); err != nil {
		e.Errorf("RevokePackage: %v", err)
	}
	if n, err := e.p.DeletePackagesEndedBefore(e.ctx, at(70), 10); err != nil || n != 1 {
		e.Errorf("the sweep removed %d (%v), want the one revoked package", n, err)
	}
	_, err = e.p.PackageFiles(e.ctx, "pkg-files", 0)
	e.wantKind("PackageFiles of a swept package", err, fault.NotFound)
}
