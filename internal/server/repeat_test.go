// SPDX-License-Identifier: Apache-2.0

package server

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	nopacsv1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// alwaysWritten is the methods without side effects whose every call is
// written whatever the caller marks, each with why.
var alwaysWritten = map[string]string{
	"AuditSealService/ExportAudit":          "hands out the log",
	"AuditSealService/VerifyAudit":          "reads the whole log to check it",
	"BackupService/CreateBackup":            "hands out a copy of the databases",
	"CorrectionService/ResolveInstances":    "answers a question asked once",
	"DataService/ReadFiles":                 "hands out files",
	"DatasetService/ResolveDataset":         "hands out where the files are",
	"DownloadService/PlanPackage":           "answers a question asked once",
	"MetadataService/GetInstanceMetadata":   "hands out headers",
	"MetadataService/GetSeriesMetadata":     "hands out headers",
	"NodeService/Query":                     "asks another system",
	"ProfileService/DescribeProfile":        "answers a question asked once",
	"ProfileService/DiffProfileVersions":    "answers a question asked once",
	"ProfileService/ExplainProfile":         "answers a question asked once",
	"ProfileService/TryProfile":             "hands out a header",
	"ProfileService/ValidateProfile":        "answers a question asked once",
	"QuarantineService/GetQuarantinedFile":  "hands out a header",
	"ReceiverService/TestNaming":            "answers a question asked once",
	"ReplicaService/VerifySample":           "draws a sample anew",
	"RouteService/DryRunRoutes":             "works on the archive",
	"RouteService/ExplainRoute":             "answers a question asked once",
	"TransferService/GetTransferProvenance": "hands out a document",
	"WorklistService/GetStep":               "hands out a header",
}

// notOfFiles is the bytes fields the folded methods may answer: checksums, a key
// and signatures. None holds data of a file, nor of a patient.
var notOfFiles = map[string]bool{
	"nopacs.v1.AuditCheckpoint.digest":          true,
	"nopacs.v1.AuditCheckpoint.head":            true,
	"nopacs.v1.AuditCheckpoint.previous_digest": true,
	"nopacs.v1.AuditCheckpoint.signature":       true,
	"nopacs.v1.AuditCheckpoint.signed_text":     true,
	"nopacs.v1.AuditSealStatus.last_digest":     true,
	"nopacs.v1.AuditPublicKey.public_key":       true,
	"nopacs.v1.BackupRun.sha256":                true,
}

// writtenByHandler is the bytes fields that do hold data to be seen in the
// log, in an answer of a method that is folded otherwise: its handler writes
// each answer that holds one in full (access.Decision.WriteInFull), and a
// test of the handler holds it to that. Each has the one method whose answers
// fill it.
var writtenByHandler = map[string]string{
	"nopacs.v1.ImportJob.map_csv": "JobService/GetJob",
}

// TestEveryReadIsFoldedOrWrittenOnPurpose guards which reads a caller's mark
// may fold: every method of the contract without side effects is in exactly
// one of the two lists, so a new one fails here until somebody has decided,
// and is written in full meanwhile; no method that changes something is
// folded; and no stream is but Watch, nor any method whose answer may hold a
// file's bytes.
func TestEveryReadIsFoldedOrWrittenOnPurpose(t *testing.T) {
	left := map[string]bool{}
	for p := range foldedReads {
		left[strings.TrimPrefix(p, "/nopacs.v1.")] = true
	}
	for m := range alwaysWritten {
		if left[m] {
			t.Errorf("%s is in both lists", m)
		}
		left[m] = true
	}
	methods := 0
	protoregistry.GlobalFiles.RangeFilesByPackage("nopacs.v1", func(f protoreflect.FileDescriptor) bool {
		for i := range f.Services().Len() {
			s := f.Services().Get(i)
			for j := range s.Methods().Len() {
				m := s.Methods().Get(j)
				name := string(s.Name()) + "/" + string(m.Name())
				folded := foldedReads["/nopacs.v1."+name]
				opts, _ := m.Options().(*descriptorpb.MethodOptions)
				if opts.GetIdempotencyLevel() != descriptorpb.MethodOptions_NO_SIDE_EFFECTS {
					if folded {
						t.Errorf("%s changes something and is folded", name)
					}
					delete(left, name)
					continue
				}
				methods++
				if !left[name] {
					t.Errorf("%s is new: put it in foldedReads or in alwaysWritten", name)
				}
				delete(left, name)
				if folded && (m.IsStreamingClient() || m.IsStreamingServer()) && name != "MonitorService/Watch" {
					t.Errorf("%s is a stream and is folded", name)
				}
				if folded {
					for _, b := range bytesIn(m.Output(), nil) {
						if !notOfFiles[b] && writtenByHandler[b] == "" {
							t.Errorf("%s is folded and answers raw bytes, %s: may they be a file's?", name, b)
						}
					}
				}
			}
		}
		return true
	})
	for name := range left {
		t.Errorf("%s is listed and not in the contract", name)
	}
	if methods < 100 {
		t.Errorf("%d methods without side effects found: the contract was not read", methods)
	}
}

// bytesIn returns the bytes fields a message of d may hold at any depth; seen
// is the messages on the way.
func bytesIn(d protoreflect.MessageDescriptor, seen []protoreflect.FullName) (out []string) {
	if slices.Contains(seen, d.FullName()) {
		return nil
	}
	seen = append(seen, d.FullName())
	for i := range d.Fields().Len() {
		f := d.Fields().Get(i)
		if f.Kind() == protoreflect.BytesKind {
			out = append(out, string(f.FullName()))
		} else if f.Message() != nil {
			out = append(out, bytesIn(f.Message(), seen)...)
		}
	}
	return out
}

// TestARequestsDigestTellsReadsApart guards what makes two marked reads one:
// every value of the request, those its audit entry leaves out among them.
// Only where a Watch starts may differ, which is new with every stream.
func TestARequestsDigestTellsReadsApart(t *testing.T) {
	smith := &nopacsv1.ListPatientsRequest{Tenant: "lab", PageToken: "a"}
	unknown := proto.Clone(smith)
	unknown.ProtoReflect().SetUnknown(protoreflect.RawFields{0xf8, 0x7f, 0x01})
	watch := func(scopeCursor string, cursors map[string]string, types ...nopacsv1.EventType) proto.Message {
		return &nopacsv1.WatchRequest{Cursor: scopeCursor, TenantCursors: cursors, Types: types}
	}
	for _, c := range []struct {
		what string
		a, b proto.Message
		same bool
	}{
		{"the same request", smith, proto.Clone(smith), true},
		{"another page", smith, &nopacsv1.ListPatientsRequest{Tenant: "lab", PageToken: "b"}, false},
		{"a field this server does not know", smith, unknown, false},
		{"the same bytes in another message", &nopacsv1.GetTenantRequest{Name: "x"}, &nopacsv1.GetJobRequest{Tenant: "x"}, false},
		{"a stream from the next cursor", watch("c1", nil), watch("c2", nil), true},
		{"a stream from now", watch("c1", nil), watch("", nil), false},
		{"a stream of other events", watch("c1", nil), watch("c2", nil, nopacsv1.EventType_EVENT_TYPE_KEY_CHANGED), false},
		{"every tenant's next cursors", watch("", map[string]string{"a": "1", "b": "2"}), watch("", map[string]string{"b": "3", "a": "4"}), true},
		{"cursors of other tenants", watch("", map[string]string{"a": "1"}), watch("", map[string]string{"b": "1"}), false},
		{"a tenant from its first event", watch("", map[string]string{"a": "1"}), watch("", map[string]string{"a": ""}), false},
	} {
		before := proto.Clone(c.a)
		x, okx := requestDigest(c.a)
		y, oky := requestDigest(c.b)
		if !okx || !oky || (x == y) != c.same {
			t.Errorf("%s: one digest %v, want %v (%v, %v)", c.what, x == y, c.same, okx, oky)
		}
		if !proto.Equal(before, c.a) {
			t.Errorf("%s: the digest changed the request", c.what)
		}
	}
	if _, ok := requestDigest(&nopacsv1.ListPatientsRequest{Tenant: "\xff"}); ok {
		t.Error("a request that cannot be encoded has a digest")
	}
}
