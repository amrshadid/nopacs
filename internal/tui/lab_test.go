// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"

	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// mrInstance is an archived MR image the fake serves, numbered n.
func mrInstance(series string, n int) *fakeserver.Instance {
	id := fmt.Sprintf("%s-i%03d", series, n)
	return &fakeserver.Instance{
		ID: id, Data: []byte("DICM" + id),
		JSON:           fmt.Sprintf(`{"00080016":{"vr":"UI","Value":["1.2.840.10008.5.1.4.1.1.4"]},"00200013":{"vr":"IS","Value":[%d]}}`, n),
		TransferSyntax: "1.2.840.10008.1.2.1",
	}
}

// addLab fills the fake with one tenant named lab1 as a lab would hold it: a
// receiver and a storage, two patients, the studies and series of the first,
// and a file held in quarantine.
func addLab(f *fakeserver.Server) {
	f.AddTenant(&v1.Tenant{Name: "lab1", DatabaseType: v1.DatabaseType_DATABASE_TYPE_SQLITE,
		State: v1.TenantState_TENANT_STATE_READY, CreateTime: timestamp(-24 * 30)})
	f.CreateStorage("lab1", &v1.Storage{Name: "main", CapacityBytes: 100 << 30})
	f.CreateReceiver("lab1", &v1.Receiver{Name: "scanner1", Storage: "main", Enabled: true,
		Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 11199, AeTitle: "NOPACS"}}})
	f.SetStatusCounts("lab1", &v1.TenantCounts{Patients: 2, Studies: 3, Series: 5, Instances: 12345, QuarantinedFiles: 1, QuarantinedBytes: 4096})
	f.AddPatient("lab1", &v1.Patient{Label: "pat-u7ltdkd4", StudyCount: 2, InstanceCount: 9000, SizeBytes: 3 << 30, ArchiveTime: timestamp(-48), UpdateTime: timestamp(-2)})
	f.AddPatient("lab1", &v1.Patient{Label: "pat-b2c9m1xq", StudyCount: 1, InstanceCount: 3345, SizeBytes: 900 << 20, ArchiveTime: timestamp(-72), UpdateTime: timestamp(-72)})
	f.AddStudy("lab1", &v1.Study{PatientLabel: "pat-u7ltdkd4", Label: "stu-t3n2ga37", StudyDate: "20260105", Modalities: []string{"MR"},
		SeriesCount: 3, InstanceCount: 6000, SizeBytes: 2 << 30, Storage: "main", Receiver: "scanner1", ArchiveTime: timestamp(-48), UpdateTime: timestamp(-47)})
	f.AddStudy("lab1", &v1.Study{PatientLabel: "pat-u7ltdkd4", Label: "stu-k9w0p4ra", StudyDate: "20260212", Modalities: []string{"CT", "MR"},
		SeriesCount: 3, InstanceCount: 3000, SizeBytes: 1 << 30, Storage: "main", Receiver: "scanner1", ArchiveTime: timestamp(-24), UpdateTime: timestamp(-2)})
	seriesUID := func(n int32) *int32 { return proto.Int32(n) }
	for i, d := range []string{"T1 axial", "T2 flair", "localizer", "T1 axial", "T2 flair", "localizer"} {
		series := fmt.Sprintf("ser-%c1abc", 'a'+i)
		ses := "stu-t3n2ga37"
		if i >= 3 {
			ses = "stu-k9w0p4ra"
		}
		f.AddSeries("lab1", &v1.Series{PatientLabel: "pat-u7ltdkd4", StudyLabel: ses, Label: series, SeriesInstanceUid: "1.2.3." + fmt.Sprint(i),
			Modality: "MR", SeriesDescription: d, SeriesNumber: seriesUID(int32(3 - i%3)), InstanceCount: 2, SizeBytes: int64(200+i*100) << 20,
			Storage: "main", Receiver: "scanner1", ArchiveTime: timestamp(-48)}, mrInstance(series, 2), mrInstance(series, 1))
	}
	f.AddQuarantined("lab1", &v1.QuarantinedFile{Id: "q-0001", Reason: v1.QuarantineReason_QUARANTINE_REASON_NOT_DICOM,
		State: v1.QuarantineState_QUARANTINE_STATE_HELD, Receiver: "scanner1", SizeBytes: 4096, ContentKept: true, QuarantineTime: timestamp(-1)}, "")
}
