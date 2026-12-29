// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/auditmsg"
)

// TestAReadByIDNamesItsStudyInTheDICOMExport guards the entry of a read that
// names its row by a stable id: its object stays the id, its details hold the
// patient's and the study's labels, and the DICOM export makes an Instances
// Accessed message of it (PS3.15 A.5.3.6), for a read that failed after the
// id was read as for one that was answered.
func TestAReadByIDNamesItsStudyInTheDICOMExport(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	f := d.f
	cat, md := f.as(f.lab1Reader).catalog, f.as(f.lab1Reader).metadata
	se := d.seriesList[0]
	mustCall[*v1.GetStudyResponse](t, "GetStudy", call(cat.GetStudy, &v1.GetStudyRequest{Tenant: "lab1", Id: se.GetStudyId()}))
	mustCall[*v1.GetSeriesResponse](t, "GetSeries", call(cat.GetSeries, &v1.GetSeriesRequest{Tenant: "lab1", Id: se.GetId()}))
	headers := mustCall[*v1.GetSeriesMetadataResponse](t, "GetSeriesMetadata", call(md.GetSeriesMetadata,
		&v1.GetSeriesMetadataRequest{Tenant: "lab1", Id: se.GetId()}))
	instance := headers.GetInstances()[0].GetInstanceId()
	mustCall[*v1.GetInstanceMetadataResponse](t, "GetInstanceMetadata", call(md.GetInstanceMetadata,
		&v1.GetInstanceMetadataRequest{Tenant: "lab1", Id: se.GetId(), InstanceId: instance}))
	// An instance the series does not hold: the entry of the failure.
	call(md.GetInstanceMetadata, &v1.GetInstanceMetadataRequest{Tenant: "lab1", Id: se.GetId(), InstanceId: "2.25.1"})
	if err := readFilesOnce(f.as(f.lab1Reader), &v1.ReadFilesRequest{Tenant: "lab1", Id: se.GetStudyId(), AnnounceOnly: true}).err; err != nil {
		t.Fatalf("ReadFiles: %v", err)
	}

	f.flush()
	entries := mustCall[*v1.ListAuditEntriesResponse](t, "ListAuditEntries", call(f.as(f.lab1Admin).audit.ListAuditEntries,
		&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1")})).GetEntries()
	c := auditmsg.New(auditmsg.Options{InstallationID: "inst-1"})
	seen := map[string]int{}
	for i, e := range entries {
		if !strings.HasPrefix(e.GetObject(), "stu_") && !strings.HasPrefix(e.GetObject(), "ser_") {
			continue
		}
		method := e.GetMethod()[strings.LastIndex(e.GetMethod(), "/")+1:]
		seen[method]++
		got := e.GetDetails()
		if got["patient_label"] != se.GetPatientLabel() || got["study_label"] != se.GetStudyLabel() {
			t.Errorf("%s by id records %v, want the labels %s and %s", method, got, se.GetPatientLabel(), se.GetStudyLabel())
		}
		if method == "GetInstanceMetadata" && got["instance"] == "" {
			t.Errorf("%s no longer records that an instance was named: %v", method, got)
		}
		out, ok, err := c.Convert(e, int64(i+1), "")
		if err != nil || !ok {
			t.Errorf("%s by id has no DICOM message: ok=%v err=%v", method, ok, err)
			continue
		}
		for _, want := range []string{"110103", se.GetPatientLabel(), se.GetStudyLabel()} {
			if !strings.Contains(string(out), want) {
				t.Errorf("%s by id: the message does not hold %s: %s", method, want, out)
			}
		}
	}
	for method, at := range map[string]int{"GetStudy": 1, "GetSeries": 1, "GetSeriesMetadata": 1, "GetInstanceMetadata": 2, "ReadFiles": 1} {
		if seen[method] < at {
			t.Errorf("%d entries of %s by id, want at least %d", seen[method], method, at)
		}
	}
}
