package tui

import (
	"fmt"

	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// mrInstance is an archived MR image the fake serves, numbered n.
func mrInstance(scan string, n int) *fakeserver.Instance {
	id := fmt.Sprintf("%s-i%03d", scan, n)
	return &fakeserver.Instance{
		ID: id, Data: []byte("DICM" + id),
		JSON:           fmt.Sprintf(`{"00080016":{"vr":"UI","Value":["1.2.840.10008.5.1.4.1.1.4"]},"00200013":{"vr":"IS","Value":[%d]}}`, n),
		TransferSyntax: "1.2.840.10008.1.2.1",
	}
}

// addLab fills the fake with one tenant named lab1 as a lab would hold it: a
// receiver and a storage, two subjects, the sessions and scans of the first,
// and a file held in quarantine.
func addLab(f *fakeserver.Server) {
	f.AddTenant(&v1.Tenant{Name: "lab1", DatabaseType: v1.DatabaseType_DATABASE_TYPE_SQLITE,
		State: v1.TenantState_TENANT_STATE_READY, CreateTime: timestamp(-24 * 30)})
	f.CreateStorage("lab1", &v1.Storage{Name: "main", CapacityBytes: 100 << 30})
	f.CreateReceiver("lab1", &v1.Receiver{Name: "scanner1", Storage: "main", Enabled: true,
		Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 11199, AeTitle: "NOPACS"}}})
	f.SetStatusCounts("lab1", &v1.TenantCounts{Subjects: 2, Sessions: 3, Scans: 5, Instances: 12345, QuarantinedFiles: 1, QuarantinedBytes: 4096})
	f.AddSubject("lab1", &v1.Subject{Label: "sub-u7ltdkd4", SessionCount: 2, InstanceCount: 9000, SizeBytes: 3 << 30, ArchiveTime: timestamp(-48), UpdateTime: timestamp(-2)})
	f.AddSubject("lab1", &v1.Subject{Label: "sub-b2c9m1xq", SessionCount: 1, InstanceCount: 3345, SizeBytes: 900 << 20, ArchiveTime: timestamp(-72), UpdateTime: timestamp(-72)})
	f.AddSession("lab1", &v1.Session{SubjectLabel: "sub-u7ltdkd4", Label: "ses-t3n2ga37", StudyDate: "20260105", Modalities: []string{"MR"},
		ScanCount: 3, InstanceCount: 6000, SizeBytes: 2 << 30, Storage: "main", Receiver: "scanner1", ArchiveTime: timestamp(-48), UpdateTime: timestamp(-47)})
	f.AddSession("lab1", &v1.Session{SubjectLabel: "sub-u7ltdkd4", Label: "ses-k9w0p4ra", StudyDate: "20260212", Modalities: []string{"CT", "MR"},
		ScanCount: 3, InstanceCount: 3000, SizeBytes: 1 << 30, Storage: "main", Receiver: "scanner1", ArchiveTime: timestamp(-24), UpdateTime: timestamp(-2)})
	series := func(n int32) *int32 { return proto.Int32(n) }
	for i, d := range []string{"T1 axial", "T2 flair", "localizer", "T1 axial", "T2 flair", "localizer"} {
		scan := fmt.Sprintf("scan-%c1abc", 'a'+i)
		ses := "ses-t3n2ga37"
		if i >= 3 {
			ses = "ses-k9w0p4ra"
		}
		f.AddScan("lab1", &v1.Scan{SubjectLabel: "sub-u7ltdkd4", SessionLabel: ses, Label: scan, SeriesInstanceUid: "1.2.3." + fmt.Sprint(i),
			Modality: "MR", SeriesDescription: d, SeriesNumber: series(int32(3 - i%3)), InstanceCount: 2, SizeBytes: int64(200+i*100) << 20,
			Storage: "main", Receiver: "scanner1", ArchiveTime: timestamp(-48)}, mrInstance(scan, 2), mrInstance(scan, 1))
	}
	f.AddQuarantined("lab1", &v1.QuarantinedFile{Id: "q-0001", Reason: v1.QuarantineReason_QUARANTINE_REASON_NOT_DICOM,
		State: v1.QuarantineState_QUARANTINE_STATE_HELD, Receiver: "scanner1", SizeBytes: 4096, ContentKept: true, QuarantineTime: timestamp(-1)}, "")
}
