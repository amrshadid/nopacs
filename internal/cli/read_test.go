// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// seedArchive puts two patients in lab1: pat-a with a study of two series
// (an MR with two instances, a CT with one) and a second study, and pat-b
// with one series. Bytes are deterministic and differ per instance.
func seedArchive(r *rig) {
	at := func(h int) *timestamppb.Timestamp {
		return timestamppb.New(fixedNow.Add(-time.Duration(h) * time.Hour))
	}
	r.fake.AddPatient("lab1", &v1.Patient{Label: "pat-a", StudyCount: 2, InstanceCount: 4, SizeBytes: 4096, ArchiveTime: at(10)})
	r.fake.AddPatient("lab1", &v1.Patient{Label: "pat-b", StudyCount: 1, InstanceCount: 1, SizeBytes: 100, ArchiveTime: at(1)})
	r.fake.AddStudy("lab1", &v1.Study{PatientLabel: "pat-a", Label: "stu-1", StudyDate: "20240105", Modalities: []string{"CT", "MR"}, SeriesCount: 2, InstanceCount: 3, SizeBytes: 3000, Receiver: "scanner1", ArchiveTime: at(10)})
	r.fake.AddStudy("lab1", &v1.Study{PatientLabel: "pat-a", Label: "stu-2", StudyDate: "20240301", Modalities: []string{"MR"}, SeriesCount: 1, InstanceCount: 1, SizeBytes: 1096, Receiver: "scanner2", ArchiveTime: at(5)})
	r.fake.AddStudy("lab1", &v1.Study{PatientLabel: "pat-b", Label: "stu-1", StudyDate: "20240201", Modalities: []string{"CT"}, SeriesCount: 1, InstanceCount: 1, SizeBytes: 100, Receiver: "scanner1", ArchiveTime: at(1)})
	seven := int32(7)
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-a", StudyLabel: "stu-1", Label: "ser-1", SeriesInstanceUid: "1.2.3.1", Modality: "MR", SeriesDescription: "T1 axial", SeriesNumber: &seven, InstanceCount: 2, SizeBytes: 2000, Storage: "main", ManifestSha256: strings.Repeat("ab", 32), Receiver: "scanner1", ArchiveTime: at(10), UpdateTime: at(9)},
		inst("1.2.3.1.1", 700), inst("1.2.3.1.2", 1300))
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-a", StudyLabel: "stu-1", Label: "ser-2", SeriesInstanceUid: "1.2.3.2", Modality: "CT", SeriesDescription: "Scout", InstanceCount: 1, SizeBytes: 1000, Storage: "main", Receiver: "scanner1", ArchiveTime: at(10)},
		inst("1.2.3.2.1", 1000))
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-a", StudyLabel: "stu-2", Label: "ser-1", SeriesInstanceUid: "1.2.3.3", Modality: "MR", SeriesDescription: "T2 flair", InstanceCount: 1, SizeBytes: 1096, Storage: "main", Receiver: "scanner2", ArchiveTime: at(5)},
		inst("1.2.3.3.1", 1096))
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-b", StudyLabel: "stu-1", Label: "ser-1", SeriesInstanceUid: "1.2.3.4", Modality: "CT", SeriesDescription: "Head", InstanceCount: 1, SizeBytes: 100, Storage: "main", Receiver: "scanner1", ArchiveTime: at(1)},
		inst("1.2.3.4.1", 100))
}

// inst makes a fake instance of n bytes, different for each id.
func inst(id string, n int) *fakeserver.Instance {
	data := make([]byte, n)
	for i := range data {
		data[i] = byte((i*7 + len(id) + int(id[len(id)-3])) & 0xff) //nolint:gosec // G115: masked to a byte.
	}
	return &fakeserver.Instance{ID: id, Data: data, JSON: `{"00080060":{"vr":"CS","Value":["MR"]}}`, TransferSyntax: "1.2.840.10008.1.2.1"}
}

// TestCatalogCommands guards the three catalog listings: the table of each,
// every filter that narrows it, the order, paging with a limit that says more
// exist, the total on standard error only when the server knew it, and the
// JSON documents with their total.
func TestCatalogCommands(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)

	expect(t, r.run("catalog", "patients", "lab1"), 0,
		"PATIENT  STUDIES  INSTANCES  SIZE     FIRST ARCHIVED\n"+
			"pat-b    1        1          100 B    2026-11-17 14:00:00 +03:00\n"+
			"pat-a    2        4          4.0 KiB  2026-11-17 05:00:00 +03:00\n", "nopacs: 2 patients in all\n")
	res := r.run("catalog", "patients", "lab1", "--limit", "1")
	expect(t, res, 0, "PATIENT  STUDIES  INSTANCES  SIZE   FIRST ARCHIVED\npat-b    1        1          100 B  2026-11-17 14:00:00 +03:00\n",
		"nopacs: more exist; showing the first 1; use --limit N or --all to see more\nnopacs: 2 patients in all\n")
	doc := document(t, r.run("catalog", "patients", "lab1", "--limit", "1", "--json"))
	if doc["more"] != true || doc["totalCount"] != float64(2) || len(doc["patients"].([]any)) != 1 {
		t.Errorf("patients --limit 1 --json: %v", doc)
	}
	doc = document(t, r.run("catalog", "patients", "lab1", "--all", "--order", "label", "--label-prefix", "PAT-", "--json"))
	if _, has := doc["totalCount"]; has || doc["more"] != false || len(doc["patients"].([]any)) != 2 {
		t.Errorf("a filtered list has no total: %v", doc)
	}
	if got := r.run("catalog", "patients", "lab1", "--order", "alphabetical"); got.code != 2 || !strings.Contains(got.stderr, "--order \"alphabetical\" is not one of: newest, label") {
		t.Errorf("a bad order: %d %q", got.code, got.stderr)
	}
	if got := r.run("catalog", "patients", "lab1", "--since", "2026-11-17", "--until", "2026-11-16"); got.code != 2 || !strings.Contains(got.stderr, "--until must be after --since") {
		t.Errorf("a reversed span: %d %q", got.code, got.stderr)
	}
	if got := r.run("catalog", "patients", "lab1", "--since", "30d", "--until", "2h", "--json"); !strings.Contains(got.stdout, `"pat-a"`) || strings.Contains(got.stdout, `"pat-b"`) {
		t.Errorf("a span of time:\n%s", got.stdout)
	}

	expect(t, r.run("catalog", "studies", "lab1", "pat-a"), 0,
		"PATIENT  STUDY  STUDY DATE  MODALITIES  SERIES  INSTANCES  SIZE     RECEIVER  ARCHIVED\n"+
			"pat-a    stu-2  20240301    MR          1       1          1.1 KiB  scanner2  2026-11-17 10:00:00 +03:00\n"+
			"pat-a    stu-1  20240105    CT,MR       2       3          2.9 KiB  scanner1  2026-11-17 05:00:00 +03:00\n", "")
	ids := func(args ...string) string {
		t.Helper()
		d := document(t, r.run(append(args, "--json")...))
		var out []string
		for _, k := range []string{"studies", "series"} {
			xs, _ := d[k].([]any)
			for _, x := range xs {
				m := x.(map[string]any)
				if k == "studies" {
					out = append(out, m["patientLabel"].(string)+"/"+m["label"].(string))
				} else {
					out = append(out, m["patientLabel"].(string)+"/"+m["studyLabel"].(string)+"/"+m["label"].(string))
				}
			}
		}
		return strings.Join(out, ",")
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"catalog", "studies", "lab1", "--modality", "CT"}, "pat-b/stu-1,pat-a/stu-1"},
		{[]string{"catalog", "studies", "lab1", "--receiver", "scanner2"}, "pat-a/stu-2"},
		{[]string{"catalog", "studies", "lab1", "--order", "study-date", "--study-date-from", "20240110", "--study-date-to", "20240215"}, "pat-b/stu-1"},
		{[]string{"catalog", "series", "lab1"}, "pat-b/stu-1/ser-1,pat-a/stu-2/ser-1,pat-a/stu-1/ser-1,pat-a/stu-1/ser-2"},
		{[]string{"catalog", "series", "lab1", "pat-a", "stu-1"}, "pat-a/stu-1/ser-1,pat-a/stu-1/ser-2"},
		{[]string{"catalog", "series", "lab1", "--modality", "MR"}, "pat-a/stu-2/ser-1,pat-a/stu-1/ser-1"},
		{[]string{"catalog", "series", "lab1", "pat-a", "--order", "label"}, "pat-a/stu-1/ser-1,pat-a/stu-1/ser-2,pat-a/stu-2/ser-1"},
		{[]string{"catalog", "series", "lab1", "--order", "series-description", "--description-prefix", "t"}, "pat-a/stu-1/ser-1,pat-a/stu-2/ser-1"},
	} {
		if got := ids(c.args...); got != c.want {
			t.Errorf("%v: %q, want %q", c.args, got, c.want)
		}
	}
	expect(t, r.run("catalog", "series", "lab1", "pat-a", "stu-1"), 0,
		"PATIENT  STUDY  SERIES  MODALITY  NUMBER  DESCRIPTION  INSTANCES  SIZE     ARCHIVED\n"+
			"pat-a    stu-1  ser-1   MR        7       T1 axial     2          2.0 KiB  2026-11-17 05:00:00 +03:00\n"+
			"pat-a    stu-1  ser-2   CT        -       Scout        1          1000 B   2026-11-17 05:00:00 +03:00\n", "")
	// The real server refuses a patient alone with the newest-first order and
	// a modality with a study; the fake refuses them by the same rules.
	for _, args := range [][]string{
		{"catalog", "series", "lab1", "pat-a", "--modality", "MR"},
		{"catalog", "series", "lab1", "pat-a", "stu-1", "--modality", "MR"},
		{"catalog", "studies", "lab1", "pat-a", "--modality", "CT"},
	} {
		if got := r.run(args...); got.code == 0 || !strings.Contains(got.stderr, "filters:") {
			t.Errorf("%v: exit %d, standard error %q, want a refused filter combination", args, got.code, got.stderr)
		}
	}
	if got := r.run("catalog", "series", "lab1", "a", "b", "c"); got.code != 2 {
		t.Errorf("four names: exit %d", got.code)
	}
	if got := r.run("catalog", "patients", "nope"); got.code != 4 {
		t.Errorf("an unknown tenant: exit %d, want 4", got.code)
	}
}

// TestSeriesShow guards the series' catalog row and, with --metadata, every
// instance's header in order, as text and as JSON where the header is an
// object, a header too large marked as such, a series named by its stable id
// (its labels then read from the answer), and a series that does not exist
// answered with exit 4.
func TestSeriesShow(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	big := inst("1.2.3.1.2", 10)
	big.TooLarge = true
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-c", StudyLabel: "stu-1", Label: "ser-1", InstanceCount: 2, ArchiveTime: timestamppb.New(fixedNow)}, inst("1.9.1", 10), big)

	expect(t, r.run("series", "show", "lab1", "pat-a/stu-1/ser-1"), 0,
		"Patient:          pat-a\nStudy:            stu-1\nSeries:           ser-1\n"+
			"Series UID:       1.2.3.1\nModality:         MR\nSeries number:    7\n"+
			"Description:      T1 axial\nInstances:        2\nSize:             2.0 KiB\nStorage:          main\nManifest SHA-256: "+strings.Repeat("ab", 32)+"\n"+
			"Receiver:         scanner1\nArchived:         2026-11-17 05:00:00 +03:00\nUpdated:          2026-11-17 06:00:00 +03:00\n", "")
	// The archive's ids are for a script; a person's page names labels, and
	// --verbose adds the ids.
	if res := r.run("series", "show", "lab1", "pat-a/stu-1/ser-1", "--verbose"); res.code != 0 || !strings.Contains(res.stdout, "ID:                   -\nStudy id (archive):   -\nPatient id (archive): -\n") {
		t.Errorf("series show --verbose lacks the archive ids:\n%s", res.stdout)
	}
	res := r.run("series", "show", "lab1", "pat-a/stu-1/ser-1", "--metadata")
	table := "NAME      KEYWORD   TAG          VR  VALUE\nModality  Modality  (0008,0060)  CS  MR\n"
	want := "\nInstance 1.2.3.1.1 (transfer syntax Explicit VR Little Endian (1.2.840.10008.1.2.1))\n" + table +
		"\nInstance 1.2.3.1.2 (transfer syntax Explicit VR Little Endian (1.2.840.10008.1.2.1))\n" + table
	if res.code != 0 || !strings.HasSuffix(res.stdout, want) {
		t.Errorf("--metadata: %d\n%s", res.code, res.stdout)
	}
	if res := r.run("series", "show", "lab1", "pat-c/stu-1/ser-1", "--metadata"); !strings.Contains(res.stdout, "(header not shown: longer than 1 MiB)") {
		t.Errorf("a header too large:\n%s", res.stdout)
	}
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-d", StudyLabel: "stu-1", Label: "ser-1", Id: "ser_aaaaaaaaaaaaaaaa",
		StudyId: "stu_bbbbbbbbbbbbbbbb", PatientId: "pat_cccccccccccccccc", InstanceCount: 1, ArchiveTime: timestamppb.New(fixedNow)}, inst("1.9.2", 10))
	if res := r.run("series", "show", "lab1", "ser_aaaaaaaaaaaaaaaa", "--metadata", "--verbose"); res.code != 0 || !strings.Contains(res.stdout, "Series:               ser-1\n"+
		"ID:                   ser_aaaaaaaaaaaaaaaa\nStudy id (archive):   stu_bbbbbbbbbbbbbbbb\nPatient id (archive): pat_cccccccccccccccc\n") ||
		!strings.Contains(res.stdout, "Instance 1.9.2 ") {
		t.Errorf("a series named by its id: %d\n%s\n%s", res.code, res.stdout, res.stderr)
	}
	doc := document(t, r.run("series", "show", "lab1", "pat-a/stu-1/ser-1", "--metadata", "--json"))
	ins := doc["instances"].([]any)
	first := ins[0].(map[string]any)
	if len(ins) != 2 || first["instanceId"] != "1.2.3.1.1" || first["dicomJson"].(map[string]any)["00080060"].(map[string]any)["vr"] != "CS" ||
		doc["series"].(map[string]any)["modality"] != "MR" || doc["manifestSha256"] == "" {
		t.Errorf("--metadata --json: %v", doc)
	}
	big2 := document(t, r.run("series", "show", "lab1", "pat-c/stu-1/ser-1", "--metadata", "--json"))["instances"].([]any)[0].(map[string]any)
	if big2["jsonTooLarge"] != true || big2["dicomJson"] != nil {
		t.Errorf("a header too large in JSON: %v", big2)
	}
	if _, has := document(t, r.run("series", "show", "lab1", "pat-a/stu-1/ser-1", "--json"))["instances"]; has {
		t.Error("--json without --metadata carries instances")
	}
	if got := r.run("series", "show", "lab1", "pat-a/stu-1/nope"); got.code != 4 {
		t.Errorf("a series that does not exist: exit %d, want 4 (%q)", got.code, got.stderr)
	}
	for _, bad := range []string{"pat-a/stu-1", "pat-a//ser-1", "pat-a/stu-1/ser-1/x"} {
		if got := r.run("series", "show", "lab1", bad); got.code != 2 {
			t.Errorf("series show %q: exit %d, want 2", bad, got.code)
		}
	}
}

// sum is the SHA-256 of bytes in hexadecimal, the way shasum prints it.
func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// readTree reads every file under dir into a map from its slash path.
func readTree(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, rerr := os.ReadFile(p) //nolint:gosec // G122: the test's own temporary directory.
			if rerr != nil {
				t.Fatal(rerr)
			}
			rel, _ := filepath.Rel(dir, p)
			out[filepath.ToSlash(rel)] = b
		}
		return nil
	})
	return out
}

// TestDownload guards the download: the layout under the directory, every
// file equal to what the server holds and its checksum, a rerun that fetches
// nothing it holds whole, and the JSON result.
func TestDownload(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	r.fake.SetChunkSize(300)
	out := filepath.Join(t.TempDir(), "out")

	res := r.run("dataset", "download", "lab1", "pat-a", "--out", out)
	expect(t, res, 0, "downloaded 4 files (4.0 KiB) to "+out+": 0 resumed, 0 already complete, 0 failed\n", "")
	tree := readTree(t, out)
	for path, want := range map[string]*fakeserver.Instance{
		"pat-a/stu-1/ser-1/1.2.3.1.1.dcm": inst("1.2.3.1.1", 700), "pat-a/stu-1/ser-1/1.2.3.1.2.dcm": inst("1.2.3.1.2", 1300),
		"pat-a/stu-1/ser-2/1.2.3.2.1.dcm": inst("1.2.3.2.1", 1000), "pat-a/stu-2/ser-1/1.2.3.3.1.dcm": inst("1.2.3.3.1", 1096),
	} {
		if !bytes.Equal(tree[path], want.Data) {
			t.Errorf("%s: %d bytes with SHA-256 %s, want %d with %s", path, len(tree[path]), sum(tree[path]), len(want.Data), sum(want.Data))
		}
	}
	if len(tree) != 4 {
		t.Errorf("the tree holds %d files, want 4", len(tree))
	}
	// Windows keeps no mode bits: a directory made there takes the access
	// list of the directory it is made in, the one the user named.
	info, err := os.Stat(filepath.Join(out, "pat-a", "stu-1"))
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o700) {
		t.Errorf("the directories are not private: %v %v", info, err)
	}

	before := len(r.fake.ReadFilesRequests())
	res = r.run("dataset", "download", "lab1", "pat-a", "--out", out, "--json")
	doc := document(t, res)
	if doc["files"] != float64(0) || doc["skipped"] != float64(4) || doc["bytes"] != float64(0) || len(doc["failed"].([]any)) != 0 {
		t.Errorf("a rerun: %v", doc)
	}
	reqs := r.fake.ReadFilesRequests()[before:]
	if len(reqs) != 1 || !reqs[0].GetAnnounceOnly() {
		t.Errorf("a rerun asked for %v, want the announcements alone: every file is whole, so no stream of bytes opens", reqs)
	}

	one := filepath.Join(t.TempDir(), "one")
	expect(t, r.run("dataset", "download", "lab1", "pat-b/stu-1/ser-1", "--out", one, "--quiet"), 0, "downloaded 1 file (100 B) to "+one+": 0 resumed, 0 already complete, 0 failed\n", "")
	if got := readTree(t, one); len(got) != 1 || !bytes.Equal(got["pat-b/stu-1/ser-1/1.2.3.4.1.dcm"], inst("1.2.3.4.1", 100).Data) {
		t.Errorf("a series: %v", got)
	}
	for _, c := range []struct {
		args []string
		code int
	}{
		{[]string{"dataset", "download", "lab1", "pat-a"}, 2},
		{[]string{"dataset", "download", "lab1", "../x", "--out", one}, 2},
		{[]string{"dataset", "download", "lab1", "pat-a//x", "--out", one}, 2},
		{[]string{"dataset", "download", "lab1", "nobody", "--out", one}, 4},
	} {
		if got := r.run(c.args...); got.code != c.code {
			t.Errorf("%v: exit %d, want %d (%q)", c.args, got.code, c.code, got.stderr)
		}
	}
}

// TestDownloadResumes guards the resume: a partial file is continued with a
// range request that carries the checksum as If-Range (and the result is the
// whole file), a changed or damaged file is replaced, a stream that stops is
// reopened after the last whole instance, and a damaged leftover never
// reaches the final name.
func TestDownloadResumes(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	out := filepath.Join(t.TempDir(), "out")
	whole := inst("1.2.3.1.2", 1300)
	dir := filepath.Join(out, "pat-a", "stu-1", "ser-1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "1.2.3.1.1.dcm"), inst("1.2.3.1.1", 700).Data, 0o600); err != nil {
		t.Fatal(err)
	}
	// A partial copy of the second file: its first 500 bytes, with the
	// record of the file it is the start of.
	if err := os.WriteFile(filepath.Join(dir, "1.2.3.1.2.dcm.part"), whole.Data[:500], 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "1.2.3.1.2.dcm.part.sha256"), []byte(sum(whole.Data)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := r.run("dataset", "download", "lab1", "pat-a/stu-1/ser-1", "--out", out, "--json")
	doc := document(t, res)
	if doc["files"] != float64(1) || doc["skipped"] != float64(1) || doc["resumed"] != float64(1) || doc["bytes"] != float64(800) {
		t.Errorf("a resumed download: %v", doc)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "1.2.3.1.2.dcm")); !bytes.Equal(got, whole.Data) {
		t.Errorf("the resumed file has SHA-256 %s, want %s", sum(got), sum(whole.Data))
	}
	for _, left := range []string{"1.2.3.1.2.dcm.part", "1.2.3.1.2.dcm.part.sha256"} {
		if _, err := os.Stat(filepath.Join(dir, left)); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", left, err)
		}
	}
	var range1 string
	for _, s := range r.fake.SeenRequests() {
		if strings.HasPrefix(s.URL, "/tenants/lab1/instances/pat-a/stu-1/ser-1/1.2.3.1.2") {
			range1 = s.Header.Get("Range") + " " + s.Header.Get("If-Range")
		}
	}
	if range1 != "bytes=500- \""+sum(whole.Data)+"\"" {
		t.Errorf("the range request carried %q", range1)
	}

	// A partial copy of bytes that are not the file's: the checksum catches
	// it, the damaged copy is removed and the command fails naming the file.
	bad := filepath.Join(t.TempDir(), "bad")
	baddir := filepath.Join(bad, "pat-a", "stu-2", "ser-1")
	if err := os.MkdirAll(baddir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(baddir, "1.2.3.3.1.dcm.part"), bytes.Repeat([]byte{0xEE}, 400), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(baddir, "1.2.3.3.1.dcm.part.sha256"), []byte(sum(inst("1.2.3.3.1", 1096).Data)), 0o600); err != nil {
		t.Fatal(err)
	}
	res = r.run("dataset", "download", "lab1", "pat-a/stu-2", "--out", bad)
	if res.code != 10 || !strings.Contains(res.stderr, "1.2.3.3.1.dcm") || !strings.Contains(res.stderr, "SHA-256") {
		t.Errorf("a damaged partial copy: exit %d, %q", res.code, res.stderr)
	}
	if got := readTree(t, bad); len(got) != 0 {
		t.Errorf("a damaged file was kept: %v", got)
	}

	// A stream that stops after one instance is reopened after it.
	r.fake.SetChunkSize(200)
	r.fake.DropReadFilesAfter(1)
	again := filepath.Join(t.TempDir(), "again")
	before := len(r.fake.ReadFilesRequests())
	expect(t, r.run("dataset", "download", "lab1", "pat-a", "--out", again), 0, "downloaded 4 files (4.0 KiB) to "+again+": 0 resumed, 0 already complete, 0 failed\n", "")
	reqs := r.fake.ReadFilesRequests()[before:]
	if len(reqs) < 3 || reqs[len(reqs)-1].GetStartAfter().GetInstanceId() != "1.2.3.1.1" {
		t.Errorf("the stream was reopened with %v, want a start after the first instance", reqs)
	}
	if got := readTree(t, again); len(got) != 4 {
		t.Errorf("after the retry the tree holds %d files", len(got))
	}
}

// TestDownloadResumesTheFirstFileByRangeAlone guards a rerun whose first
// missing file is a partial copy: it is continued by range before any
// stream of file bytes opens, and the stream then starts after it, so no
// stream begins sending a file the client continues by range (what such a
// stream sends before it is closed would be fetched for nothing).
func TestDownloadResumesTheFirstFileByRangeAlone(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	out := filepath.Join(t.TempDir(), "out")
	first := inst("1.2.3.1.1", 700)
	dir := filepath.Join(out, "pat-a", "stu-1", "ser-1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "1.2.3.1.1.dcm.part"), first.Data[:300], 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "1.2.3.1.1.dcm.part.sha256"), []byte(sum(first.Data)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := document(t, r.run("dataset", "download", "lab1", "pat-a", "--out", out, "--json"))
	if doc["files"] != float64(4) || doc["resumed"] != float64(1) || doc["bytes"] != float64(4096-300) {
		t.Errorf("a download resumed at its first file: %v", doc)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "1.2.3.1.1.dcm")); !bytes.Equal(got, first.Data) {
		t.Errorf("the resumed file has SHA-256 %s, want %s", sum(got), sum(first.Data))
	}
	for _, req := range r.fake.ReadFilesRequests() {
		// The other series of the patient are fetched by streams of their own
		// from their start; only the series whose first file is partial must
		// not open one there.
		if !req.GetAnnounceOnly() && req.GetStudyLabel() == "stu-1" && req.GetSeriesLabel() == "ser-1" && req.GetStartAfter().GetInstanceId() == "" {
			t.Errorf("a stream of file bytes opened at the start, at the file continued by range: %v", req)
		}
	}
}

// TestDownloadFailsClosed guards what a hostile or damaged server cannot do:
// a file announced with a checksum its bytes do not have is removed, named,
// and fails the command only after the rest arrived; a name with "../" is
// refused and writes nothing outside the directory.
func TestDownloadFailsClosed(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	damaged := inst("1.2.3.5.1", 300)
	damaged.AnnounceSHA256 = strings.Repeat("0", 64)
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-d", StudyLabel: "stu-1", Label: "ser-1", InstanceCount: 2, ArchiveTime: timestamppb.New(fixedNow)}, damaged, inst("1.2.3.5.2", 300))
	out := filepath.Join(t.TempDir(), "out")
	res := r.run("dataset", "download", "lab1", "pat-d", "--out", out)
	if res.code != 10 || !strings.Contains(res.stderr, filepath.FromSlash("pat-d/stu-1/ser-1/1.2.3.5.1.dcm")) || !strings.Contains(res.stdout, "1 failed") {
		t.Errorf("a file that does not match: exit %d\nstdout %q\nstderr %q", res.code, res.stdout, res.stderr)
	}
	if got := readTree(t, out); len(got) != 1 || got["pat-d/stu-1/ser-1/1.2.3.5.2.dcm"] == nil {
		t.Errorf("after a mismatch the tree holds %d files, want only the good one", len(got))
	}

	parent := t.TempDir()
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-e", StudyLabel: "..", Label: "ser-1", InstanceCount: 1, ArchiveTime: timestamppb.New(fixedNow)}, inst("1.2.3.6.1", 10))
	res = r.run("dataset", "download", "lab1", "pat-e", "--out", filepath.Join(parent, "out"))
	if res.code == 0 || !strings.Contains(res.stderr, "not a label") {
		t.Errorf("a name with dots: exit %d, %q", res.code, res.stderr)
	}
	if got := readTree(t, parent); len(got) != 0 {
		t.Errorf("something was written: %v", got)
	}
	_ = fmt.Sprint
	_ = json.Valid
}

// TestDownloadContinuesOnlyItsOwnFile guards the record beside a .part: a
// .part whose record names another SHA-256 than the one announced (the
// file changed on the server since the .part was begun), and a .part with
// no record, are not continued by range but fetched afresh, so bytes of
// two versions of a file are never joined; the record goes with the .part
// once the file is whole.
func TestDownloadContinuesOnlyItsOwnFile(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	whole := inst("1.2.3.1.2", 1300)
	for name, record := range map[string]string{"another version's": sum([]byte("an earlier version of the file")), "no": ""} {
		out := filepath.Join(t.TempDir(), "out")
		dir := filepath.Join(out, "pat-a", "stu-1", "ser-1")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "1.2.3.1.2.dcm.part"), bytes.Repeat([]byte{0x11}, 500), 0o600); err != nil {
			t.Fatal(err)
		}
		if record != "" {
			if err := os.WriteFile(filepath.Join(dir, "1.2.3.1.2.dcm.part.sha256"), []byte(record+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		before := len(r.fake.SeenRequests())
		doc := document(t, r.run("dataset", "download", "lab1", "pat-a/stu-1/ser-1", "--out", out, "--json"))
		if doc["files"] != float64(2) || doc["resumed"] != float64(0) || doc["failures"] != nil {
			t.Errorf("a .part with %s record: %v", name, doc)
		}
		for _, seen := range r.fake.SeenRequests()[before:] {
			if seen.Header.Get("Range") != "" {
				t.Errorf("a .part with %s record was continued by range: %s %s", name, seen.URL, seen.Header.Get("Range"))
			}
		}
		if got := readTree(t, out); len(got) != 2 || !bytes.Equal(got["pat-a/stu-1/ser-1/1.2.3.1.2.dcm"], whole.Data) {
			t.Errorf("a .part with %s record: the tree holds %d files, the second whole: %v", name, len(got), bytes.Equal(got["pat-a/stu-1/ser-1/1.2.3.1.2.dcm"], whole.Data))
		}
	}
}

// TestDownloadStopsAFileThatRunsLong guards the bound of a file's bytes: a
// server that sends more bytes than it announced, in the stream or in the
// range that continues a .part, has the file given up as soon as the
// bytes pass the announced length, nothing past that length written, the
// .part and its record removed, the failure named, and the next file
// fetched.
func TestDownloadStopsAFileThatRunsLong(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	r.fake.SetChunkSize(50)
	long := inst("1.2.3.7.1", 300)
	long.AnnounceLength = 100
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-f", StudyLabel: "stu-1", Label: "ser-1", InstanceCount: 2, ArchiveTime: timestamppb.New(fixedNow)}, long, inst("1.2.3.7.2", 300))
	out := filepath.Join(t.TempDir(), "out")
	res := r.run("dataset", "download", "lab1", "pat-f", "--out", out)
	if res.code != 10 || !strings.Contains(res.stderr, "1.2.3.7.1.dcm") || !strings.Contains(res.stderr, "more than the 100 bytes announced") {
		t.Errorf("a file longer than announced: exit %d\nstdout %q\nstderr %q", res.code, res.stdout, res.stderr)
	}
	if got := readTree(t, out); len(got) != 1 || got["pat-f/stu-1/ser-1/1.2.3.7.2.dcm"] == nil {
		t.Errorf("after a file longer than announced the tree holds %v", keysOf(got))
	}

	// The same file continued by range from a .part of its first 50 bytes.
	again := filepath.Join(t.TempDir(), "again")
	dir := filepath.Join(again, "pat-f", "stu-1", "ser-1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "1.2.3.7.1.dcm.part"), long.Data[:50], 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "1.2.3.7.1.dcm.part.sha256"), []byte(sum(long.Data)), 0o600); err != nil {
		t.Fatal(err)
	}
	res = r.run("dataset", "download", "lab1", "pat-f", "--out", again)
	if res.code != 10 || !strings.Contains(res.stderr, "more than the 100 bytes announced") {
		t.Errorf("a range longer than announced: exit %d\nstdout %q\nstderr %q", res.code, res.stdout, res.stderr)
	}
	if got := readTree(t, again); len(got) != 1 || got["pat-f/stu-1/ser-1/1.2.3.7.2.dcm"] == nil {
		t.Errorf("after a range longer than announced the tree holds %v", keysOf(got))
	}
}

// keysOf returns the names of a tree read by readTree.
func keysOf(tree map[string][]byte) []string {
	out := make([]string, 0, len(tree))
	for k := range tree {
		out = append(out, k)
	}
	return out
}
