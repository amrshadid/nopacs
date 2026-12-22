// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testQuarantineKeepsCallerCertificate guards the certificate a caller
// proved itself with over mutual TLS (PS3.15 B.9) on a file held in
// quarantine: the record reads it back, and a release puts it on the file
// received again, whether the file was de-identified or not, so a rejection
// note released (IHE RAD-66) is judged by the caller that sent it; a file
// held with none is released with none.
func testQuarantineKeepsCallerCertificate(e *penv) {
	e.createStorage("store")
	e.createReceiver("a", "store", 11112)
	d := receiverOf("deid", "store", 11113)
	d.Profile = tenant.ProfileRef{Name: "research", Version: 1}
	_, err := e.p.CreateReceiver(e.ctx, d, at(1), e.audit(), nil)
	e.ok("CreateReceiver de-identifying", err)
	const cert = "4c6ad43d3f3a1d8e0bb0e98e3a0c5e1e5f6b7c8d9e0f1a2b3c4d5e6f708192a3"
	plain, deid, none := e.differentFile("a", "", 21), e.differentFile("deid", "", 22), e.differentFile("a", "", 23)
	plain.Caller = tenant.Caller{CallingAETitle: "SCANNER1", CalledAETitle: "ARCHIVE", Address: "10.0.0.5:4100", CertificateSHA256: cert}
	deid.Caller, deid.Deidentified = plain.Caller, true
	none.Caller = tenant.Caller{CallingAETitle: "SCANNER1", CalledAETitle: "ARCHIVE", Address: "10.0.0.5:4100"}
	_, err = e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{plain, deid, none}, nil)
	e.ok("HoldFiles", err)
	for i, x := range []struct {
		q    tenant.QuarantinedFile
		want string
	}{{plain, cert}, {deid, cert}, {none, ""}} {
		got, err := e.p.QuarantinedFile(e.ctx, x.q.ID)
		e.ok("QuarantinedFile", err)
		if got.Caller != x.q.Caller {
			e.Errorf("the held file %s reads its caller back as %+v, want %+v", x.q.ID, got.Caller, x.q.Caller)
		}
		rel, err := e.p.ReleaseQuarantined(e.ctx, x.q.ID, tenant.ReleaseAsIs, "", e.id("rc"), at(100+i), e.audit(), nil)
		if err != nil {
			e.Fatalf("ReleaseQuarantined of %s: %v", x.q.ID, err)
		}
		// A release of the same study at the same receiver joins the
		// reception the one before opened: the file is found by its UID.
		files, _, err := e.p.ReceivedFiles(e.ctx, rel.ReleaseReception, master.Page{Limit: 10})
		e.ok("ReceivedFiles", err)
		files = slices.DeleteFunc(files, func(f tenant.ReceivedFile) bool { return f.SOPInstanceUID != x.q.SOPInstanceUID })
		if len(files) != 1 || files[0].Caller.CertificateSHA256 != x.want {
			e.Errorf("the file released from %s (de-identified %v) is received as %+v, want the certificate %q", x.q.ID, x.q.Deidentified,
				files, x.want)
		}
	}
}
