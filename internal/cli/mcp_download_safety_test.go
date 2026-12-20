// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// toolWithProgress calls a tool with a progress token in its request's
// _meta and returns its text, whether it is a tool error, and the params of
// every progress notice that came before the answer.
func (m *mcpClient) toolWithProgress(name, args, token string) (string, bool, []map[string]any) {
	m.t.Helper()
	m.id++
	line := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"progressToken":%q},"name":%q,"arguments":%s}}`,
		m.id, token, name, args)
	if _, err := io.WriteString(m.in, line+"\n"); err != nil {
		m.t.Fatalf("writing: %v", err)
	}
	var notices []map[string]any
	for {
		if !m.out.Scan() {
			m.t.Fatalf("no answer; stderr:\n%s", m.stderr.String())
		}
		var r map[string]any
		if err := json.Unmarshal(m.out.Bytes(), &r); err != nil {
			m.t.Fatalf("not JSON: %q", m.out.Text())
		}
		if r["method"] == "notifications/progress" {
			notices = append(notices, r["params"].(map[string]any))
			continue
		}
		res := r["result"].(map[string]any)
		return res["content"].([]any)[0].(map[string]any)["text"].(string), res["isError"].(bool), notices
	}
}

// entries lists every name in a folder, hidden ones included.
func entries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range list {
		out = append(out, e.Name())
	}
	return out
}

// TestMCPDownloadNamesWorkEverywhere guards the subfolder's name: one that
// ends in a dot or a hyphen (which Windows drops or keeps differently) and
// every device name Windows reserves, in any case and with an extension, is
// refused on every system before anything is listed; a name with two dots
// inside it is taken.
func TestMCPDownloadNamesWorkEverywhere(t *testing.T) {
	m, r, folder, _ := downloadRig(t)
	for _, name := range []string{"CON", "nul", "Aux", "prn.dcm", "COM1", "com0.x", "LPT9", "lpt3.tar.gz", "trail.", "trail..", "trail-", "trail_"} {
		a := fmt.Sprintf(`{"tenant":"lab1","refs":["pat-p/stu-1/ser-1"],"name":%q}`, name)
		if text, isErr := m.tool("download_data", a); !isErr || !strings.HasPrefix(text, "INVALID_ARGUMENT: ") {
			t.Errorf("name %q: %v %q", name, isErr, text)
		}
	}
	if len(r.fake.ReadFilesRequests()) != 0 {
		t.Errorf("a refused name listed the set")
	}
	for _, name := range []string{"a..b", "CONSOLE", "com10", "x"} {
		a := fmt.Sprintf(`{"tenant":"lab1","refs":["pat-p/stu-1/ser-1"],"name":%q}`, name)
		if text, isErr := m.tool("download_data", a); isErr {
			t.Errorf("name %q refused: %s", name, text)
		}
	}
	if got := entries(t, folder); len(got) != 0 {
		t.Errorf("previews wrote %v", got)
	}
	m.close()
}

// TestMCPDownloadRefusalsAreTheArchives guards how a refusal of the archive
// during the listing reads: as the archive's own reason (NOT_FOUND), not as
// an archive that did not answer, and without the command line's advice to
// run it again to continue, as nothing is kept to continue from.
func TestMCPDownloadRefusalsAreTheArchives(t *testing.T) {
	m, _, _, _ := downloadRig(t)
	for _, a := range []string{`{"tenant":"lab1","refs":["pat-zz"]}`, `{"tenant":"lab9","refs":["pat-p"]}`, `{"tenant":"lab1","refs":["pat-p/stu-1/ser-1/9.9.9"]}`} {
		text, isErr := m.tool("download_data", a)
		if !isErr || !strings.HasPrefix(text, "NOT_FOUND: ") || strings.Contains(text, "did not answer") || strings.Contains(text, "again continues") {
			t.Errorf("%s: %v %q", a, isErr, text)
		}
	}
	m.close()
}

// TestMCPDownloadFailureKeepsNothing guards the whole-or-absent rule: when a
// file does not match the SHA-256 the archive announced, the confirmed call
// is an error that counts the files that failed and says nothing was kept,
// for every layout, and the folder holds nothing afterwards, not the
// subfolder, not a part of it, not the hidden folder the files were fetched
// into.
func TestMCPDownloadFailureKeepsNothing(t *testing.T) {
	r := maskedRig(t)
	good := inst("1.7.1.1", 1500)
	bad := inst("1.7.1.2", 1500)
	bad.AnnounceSHA256 = strings.Repeat("ab", 32)
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-p", StudyLabel: "stu-1", Label: "ser-1", InstanceCount: 2, Modality: "MR", ArchiveTime: timestamppb.New(fixedNow)}, good, bad)
	folder := t.TempDir()
	m := startMCPArgs(t, r.env, func() time.Time { return fixedNow }, "--folder", folder)
	for i, layout := range []string{"plain", "media", "bagit", "bagit,media"} {
		args := fmt.Sprintf(`{"tenant":"lab1","refs":["pat-p"],"name":"x-%d","layout":%q}`, i, layout)
		p := m.toolDoc("download_data", args)
		text, isErr := m.tool("download_data", withToken(args, p["confirmToken"].(string)))
		if !isErr || !strings.HasPrefix(text, "DATA_LOSS: 1 of the 2 files") || !strings.Contains(text, "nothing was kept") {
			t.Errorf("%s: %v %q", layout, isErr, text)
		}
		if got := entries(t, folder); len(got) != 0 {
			t.Errorf("%s: the folder holds %v", layout, got)
		}
	}
	m.close()
}

// TestMCPDownloadOutlastsTimeoutWithProgress guards the time a download may
// take: a download slower than --timeout runs to its end (its own bound is
// minutes, not the seconds of one call to the archive), and a request that
// carries a progress token is sent progress notices with that token, bytes
// done against the plan's bytes, each above the last.
func TestMCPDownloadOutlastsTimeoutWithProgress(t *testing.T) {
	r := maskedRig(t)
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-p", StudyLabel: "stu-1", Label: "ser-1", InstanceCount: 1, Modality: "MR", ArchiveTime: timestamppb.New(fixedNow)}, inst("1.7.1.1", 2<<20))
	r.fake.SetChunkSize(512)
	folder := t.TempDir()
	m := startMCPArgs(t, r.env, func() time.Time { return fixedNow }, "--folder", folder, "--timeout", "1s")
	args := `{"tenant":"lab1","refs":["pat-p"],"name":"slow"}`
	p := m.toolDoc("download_data", args)
	start := time.Now()
	text, isErr, notices := m.toolWithProgress("download_data", withToken(args, p["confirmToken"].(string)), "dl-1")
	took := time.Since(start)
	if isErr || !strings.Contains(text, `"downloaded":true`) {
		t.Fatalf("after %s: %v %s", took, isErr, text)
	}
	if took < 2*time.Second {
		t.Logf("the download took only %s; the bound past --timeout is not shown", took)
	}
	if len(notices) == 0 {
		t.Fatalf("no progress notice in %s", took)
	}
	last := -1.0
	for _, n := range notices {
		v, _ := n["progress"].(float64)
		if n["progressToken"] != "dl-1" || v <= last || n["total"] != float64(2<<20) || !strings.Contains(n["message"].(string), "of 1 files") {
			t.Errorf("notice %v", n)
		}
		last = v
	}
	if got := entries(t, folder); len(got) != 1 || got[0] != "slow" {
		t.Errorf("the folder holds %v", got)
	}
	m.close()
}

// TestMCPDownloadRefusesAChangedSet guards the binding of the confirmed
// call to the plan its preview showed: when a file of the set is replaced in
// between by one of the same place and length but other bytes (so the
// counts and bytes are the same), the confirmed call lists once, refuses
// before any file's bytes are read, and keeps nothing.
func TestMCPDownloadRefusesAChangedSet(t *testing.T) {
	r := maskedRig(t)
	series := &v1.Series{PatientLabel: "pat-p", StudyLabel: "stu-1", Label: "ser-1", InstanceCount: 2, Modality: "MR", ArchiveTime: timestamppb.New(fixedNow)}
	one, two := inst("1.7.1.1", 1500), inst("1.7.1.2", 1500)
	r.fake.AddSeries("lab1", series, one, two)
	folder := t.TempDir()
	m := startMCPArgs(t, r.env, func() time.Time { return fixedNow }, "--folder", folder)
	args := `{"tenant":"lab1","refs":["pat-p"],"name":"set"}`
	token := m.toolDoc("download_data", args)["confirmToken"].(string)
	other := &fakeserver.Instance{ID: two.ID, Data: append([]byte(nil), two.Data...), JSON: two.JSON, TransferSyntax: two.TransferSyntax}
	other.Data[0] ^= 0xff
	r.fake.RemoveSeries("lab1", "pat-p", "stu-1", "ser-1")
	r.fake.AddSeries("lab1", series, one, other)
	text, isErr := m.tool("download_data", withToken(args, token))
	if !isErr || !strings.HasPrefix(text, "FAILED_PRECONDITION: the set changed since the preview") {
		t.Errorf("a set changed in between: %v %q", isErr, text)
	}
	if n, _ := bytesReads(r); n != 0 {
		t.Errorf("a changed set read file bytes %d times", n)
	}
	if got := entries(t, folder); len(got) != 0 {
		t.Errorf("the folder holds %v", got)
	}
	m.close()
}

// TestMCPDownloadDefaultNameIsNew guards the name a preview picks when none
// is given: the same set downloaded twice without a name gets two
// subfolders, rather than a second preview refused for the name its first
// download took; the confirming call leaves the name out as the preview's
// call did.
func TestMCPDownloadDefaultNameIsNew(t *testing.T) {
	m, _, folder, _ := downloadRig(t)
	args := `{"tenant":"lab1","refs":["pat-p/stu-1/ser-1"]}`
	var names []string
	for range 2 {
		p := m.toolDoc("download_data", args)
		if p["confirmToken"] == nil {
			t.Fatalf("the preview: %v", p)
		}
		if text, isErr := m.tool("download_data", withToken(args, p["confirmToken"].(string))); isErr {
			t.Fatalf("download: %s", text)
		}
		names = append(names, p["folder"].(string))
	}
	if names[0] == names[1] || !strings.HasPrefix(names[0], "download-") {
		t.Errorf("the names picked: %v", names)
	}
	if got := entries(t, folder); len(got) != 2 {
		t.Errorf("the folder holds %v", got)
	}
	m.close()
}

// TestMCPDownloadSearchStopsPastTheBound guards a search past the bound: it
// is read no further than one row past it (three pages of 1,000, 1,000 and
// 1 rows, not every page the search has) and refused as too large before
// anything is listed.
func TestMCPDownloadSearchStopsPastTheBound(t *testing.T) {
	r := maskedRig(t)
	var rows []*v1.Series
	for n := range 5000 {
		rows = append(rows, &v1.Series{PatientLabel: "pat-p", StudyLabel: "stu-1", Label: fmt.Sprintf("ser-%d", n), Modality: "MR"})
	}
	r.fake.SetSearchRows(nil, nil, rows)
	folder := t.TempDir()
	m := startMCPArgs(t, r.env, func() time.Time { return fixedNow }, "--folder", folder)
	text, isErr := m.tool("download_data", `{"tenant":"lab1","search":"Modality == \"MR\""}`)
	if !isErr || !strings.HasPrefix(text, "RESOURCE_EXHAUSTED: the search finds more than 2000 rows") {
		t.Errorf("a search past the bound: %v %q", isErr, text)
	}
	reqs := r.fake.SearchRequests()
	if len(reqs) != 3 || reqs[2].GetPageSize() != 1 {
		var sizes []int32
		for _, q := range reqs {
			sizes = append(sizes, q.GetPageSize())
		}
		t.Errorf("the pages asked for: %v", sizes)
	}
	if n := len(r.fake.ReadFilesRequests()); n != 0 {
		t.Errorf("%d listings of a set past the bound", n)
	}
	m.close()
}

// TestMCPDownloadSweepsStaleStages guards the hidden folders a download is
// fetched into: a call removes one left by a server killed over ten minutes
// ago, keeps one that may still be in use, and leaves none of its own,
// whether it downloads or is refused.
func TestMCPDownloadSweepsStaleStages(t *testing.T) {
	m, _, folder, _ := downloadRig(t)
	old, fresh := filepath.Join(folder, ".nopacs-download-0123456789abcdef"), filepath.Join(folder, ".nopacs-download-fedcba9876543210")
	for _, d := range []string{old, fresh} {
		if err := os.MkdirAll(filepath.Join(d, "out", "pat-p"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	long := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, long, long); err != nil {
		t.Fatal(err)
	}
	args := `{"tenant":"lab1","refs":["pat-p/stu-1/ser-1"],"name":"kept"}`
	p := m.toolDoc("download_data", args)
	if text, isErr := m.tool("download_data", withToken(args, p["confirmToken"].(string))); isErr {
		t.Fatalf("download: %s", text)
	}
	got := strings.Join(entries(t, folder), " ")
	if got != ".nopacs-download-fedcba9876543210 kept" {
		t.Errorf("the folder holds %q", got)
	}
	m.close()
}

// TestMCPDownloadIndexRefusalSaysCounts guards the refusal of a file-set
// whose DICOMDIR cannot be made (two files of one SOP Instance UID): the
// answer says it in counts, never with the UID the index refused, and
// nothing is kept.
func TestMCPDownloadIndexRefusalSaysCounts(t *testing.T) {
	r := maskedRig(t)
	b, err := os.ReadFile(filepath.Join("..", "receive", "testdata", "MR_small.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-d", StudyLabel: "stu-1", Label: fmt.Sprintf("ser-%d", i), InstanceCount: 1, Modality: "MR", ArchiveTime: timestamppb.New(fixedNow)},
			&fakeserver.Instance{ID: fmt.Sprintf("i%d", i), Data: b})
	}
	folder := t.TempDir()
	m := startMCPArgs(t, r.env, func() time.Time { return fixedNow }, "--folder", folder)
	args := `{"tenant":"lab1","refs":["pat-d"],"name":"disc","layout":"media"}`
	p := m.toolDoc("download_data", args)
	text, isErr := m.tool("download_data", withToken(args, p["confirmToken"].(string)))
	if !isErr || !strings.HasPrefix(text, "FAILED_PRECONDITION: the 2 files were fetched and checked") || strings.Contains(text, "1.3.6.1.4.1.5962") {
		t.Errorf("an index refused: %v %q", isErr, text)
	}
	if got := entries(t, folder); len(got) != 0 {
		t.Errorf("the folder holds %v", got)
	}
	m.close()
}
