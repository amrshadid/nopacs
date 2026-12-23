// SPDX-License-Identifier: Apache-2.0

package leaktest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// queryRetrieveBlock is the Query/Retrieve service the receiver that
// de-identifies answers, so the series a rejection note hid is asked for
// over DIMSE too: C-FIND in the Study Root model and C-GET, for the
// local findscu and getscu only.
const queryRetrieveBlock = `,"queryRetrieve":{"find":true,"get":true,"studyRoot":true,` +
	`"callers":[{"callingAeTitle":"FINDSCU","addressRange":"127.0.0.1/32"},{"callingAeTitle":"GETSCU","addressRange":"127.0.0.1/32"}]}`

// studyUIDOf returns the Study Instance UID the catalog holds for the study
// of ref, or fails the test.
func (s *site) studyUIDOf(t *testing.T, ref seriesRef) string {
	t.Helper()
	var list struct {
		Studies []struct{ PatientLabel, Label, StudyInstanceUid string } `json:"studies"`
	}
	s.postInto("/nopacs.v1.CatalogService/ListStudies", `{"tenant":"lab1"}`, &list)
	for _, st := range list.Studies {
		if st.PatientLabel == ref.patient && st.Label == ref.study {
			return st.StudyInstanceUid
		}
	}
	t.Fatalf("no study %s/%s is listed", ref.patient, ref.study)
	return ""
}

// studyAnswer is what a study-level answer says of one study: Modalities in
// Study (0008,0061) as a sorted set, Number of Study Related Series
// (0020,1206) and Number of Study Related Instances (0020,1208).
type studyAnswer struct {
	modalities        string
	series, instances int
}

// String gives the answer as the failures quote it.
func (a studyAnswer) String() string {
	return fmt.Sprintf("modalities %s, %d series, %d instances", a.modalities, a.series, a.instances)
}

// modalitySet returns the modalities sorted, each once, joined by a
// backslash as a multi-valued CS is (PS3.5 6.4).
func modalitySet(values []string) string {
	var out []string
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return strings.Join(out, "\\")
}

// shownStudies returns, by Study Instance UID, what each de-identified study
// holds as worked out from the catalog's series, never from the study's own
// row: the modalities of its series, how many there are and the sum of their
// instances. A study's row is what the hide must recount, so it is checked
// against its series, not read as the answer. A study archived as received is
// left out: the Query/Retrieve block answers no identified data.
func (s *site) shownStudies(t *testing.T) map[string]studyAnswer {
	t.Helper()
	var studies struct {
		Studies []struct{ PatientLabel, Label, StudyInstanceUid, Receiver string } `json:"studies"`
	}
	s.postInto("/nopacs.v1.CatalogService/ListStudies", `{"tenant":"lab1"}`, &studies)
	var series struct {
		Series []struct {
			PatientLabel, StudyLabel, Modality, InstanceCount, Receiver string
		} `json:"series"`
	}
	s.postInto("/nopacs.v1.CatalogService/ListSeries", `{"tenant":"lab1"}`, &series)
	out := map[string]studyAnswer{}
	for _, st := range studies.Studies {
		if st.Receiver == "ser-raw" {
			continue
		}
		var mods []string
		var a studyAnswer
		for _, se := range series.Series {
			if se.PatientLabel != st.PatientLabel || se.StudyLabel != st.Label {
				continue
			}
			n, err := strconv.Atoi(se.InstanceCount)
			if err != nil {
				t.Fatalf("the series of %s/%s count %q instances", st.PatientLabel, st.Label, se.InstanceCount)
			}
			mods = append(mods, se.Modality)
			a.series++
			a.instances += n
		}
		a.modalities = modalitySet(mods)
		out[st.StudyInstanceUid] = a
	}
	return out
}

// findStudies reads findscu -v's matches at the STUDY level by their Study
// Instance UID.
func findStudies(t *testing.T, out string) map[string]studyAnswer {
	t.Helper()
	got := map[string]studyAnswer{}
	for _, block := range strings.Split(out, "Find Response:")[1:] {
		var uid string
		var a studyAnswer
		for _, line := range strings.Split(block, "\n") {
			v := ""
			if i, j := strings.Index(line, "["), strings.LastIndex(line, "]"); i >= 0 && j > i {
				// A UID of odd length is padded with NUL, other values with
				// a space (PS3.5 6.2).
				v = strings.Trim(line[i+1:j], " \x00")
			}
			switch {
			case strings.Contains(line, "(0020,000d)"):
				uid = v
			case strings.Contains(line, "(0008,0061)"):
				a.modalities = modalitySet(strings.Split(v, "\\"))
			case strings.Contains(line, "(0020,1206)"):
				a.series, _ = strconv.Atoi(v)
			case strings.Contains(line, "(0020,1208)"):
				a.instances, _ = strconv.Atoi(v)
			}
		}
		if uid != "" {
			got[uid] = a
		}
	}
	return got
}

// qidoStudies runs a QIDO-RS search of studies (PS3.18 10.6) with query and
// reads its matches by Study Instance UID.
func (s *site) qidoStudies(t *testing.T, key, query string) map[string]studyAnswer {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+s.listen+"/tenants/lab1/dicom-web/studies?"+query, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "application/dicom+json")
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("QIDO-RS /studies?%s: %d %s", query, res.StatusCode, body)
	}
	var matches []map[string]struct {
		Value []json.RawMessage `json:"Value"`
	}
	if err := json.Unmarshal(body, &matches); err != nil {
		t.Fatalf("QIDO-RS /studies?%s: %v\n%s", query, err, body)
	}
	str := func(m json.RawMessage) string {
		var v string
		if json.Unmarshal(m, &v) == nil {
			return v
		}
		return strings.Trim(string(m), `"`)
	}
	got := map[string]studyAnswer{}
	for _, m := range matches {
		var a studyAnswer
		var mods []string
		for _, v := range m["00080061"].Value {
			mods = append(mods, str(v))
		}
		a.modalities = modalitySet(mods)
		if v := m["00201206"].Value; len(v) > 0 {
			a.series, _ = strconv.Atoi(str(v[0]))
		}
		if v := m["00201208"].Value; len(v) > 0 {
			a.instances, _ = strconv.Atoi(str(v[0]))
		}
		if v := m["0020000D"].Value; len(v) > 0 {
			got[str(v[0])] = a
		}
	}
	return got
}

// checkHiddenDIMSE requires the series a rejection note hid to be gone from
// the receiver's Query/Retrieve service and from QIDO-RS as from the API
// (IHE RAD TF-2 4.66.4.1.3 to 4.66.4.3.3: a rejected instance is hidden
// from every read). A C-FIND at the SERIES level of its study matches it no
// more, and a C-GET of the series sends no file (PS3.4 C.4.1, C.4.3). Its
// study still holds the note, which is of the same study (4.66.4.1.3) and
// archived as evidence, so a study-level answer, by C-FIND and by QIDO-RS,
// gives each study the modalities, series and instances of the series it
// shows, worked out from those series, never what was hidden; a match on
// Modalities in Study by the hidden series' modality matches exactly the
// studies whose shown series have it. The same requests for a series that
// shows find it and send its file, so the service answered what a hidden
// one would have been served on.
func checkHiddenDIMSE(t *testing.T, s *site, key, storescuPath string, port int, hidden, shown seriesRef) {
	t.Helper()
	dir := filepath.Dir(storescuPath)
	findscu, getscu := filepath.Join(dir, "findscu"), filepath.Join(dir, "getscu")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	find := func(keys ...string) string {
		args := []string{"-S", "-v", "-aet", "FINDSCU", "-aec", "ARCHIVE"}
		for _, k := range keys {
			args = append(args, "-k", k)
		}
		out, err := exec.CommandContext(ctx, findscu, append(args, "127.0.0.1", strconv.Itoa(port))...).CombinedOutput() // #nosec G204 -- a test's own tool.
		if err != nil {
			t.Fatalf("findscu %v: %v\n%s", keys, err, out)
		}
		return string(out)
	}
	get := func(ref seriesRef) int {
		od := t.TempDir()
		// A C-GET that sends nothing may end with a failure status, so
		// only the files it wrote are judged.
		out, _ := exec.CommandContext(ctx, getscu, "-S", "-aet", "GETSCU", "-aec", "ARCHIVE", "-od", od, // #nosec G204 -- a test's own tool.
			"-k", "QueryRetrieveLevel=SERIES", "-k", "StudyInstanceUID="+ref.studyUID, "-k", "SeriesInstanceUID="+ref.seriesUID,
			"127.0.0.1", strconv.Itoa(port)).CombinedOutput()
		entries, err := os.ReadDir(od)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("getscu of %s/%s/%s wrote %d files:\n%s", ref.patient, ref.study, ref.series, len(entries), out)
		return len(entries)
	}

	want := s.shownStudies(t)
	if _, ok := want[hidden.studyUID]; !ok {
		t.Fatalf("the hidden image's study, which holds the note, is not listed: %v", want)
	}
	studyKeys := []string{"StudyInstanceUID", "ModalitiesInStudy", "NumberOfStudyRelatedSeries", "NumberOfStudyRelatedInstances"}
	const fields = "includefield=00080061&includefield=00201206&includefield=00201208"
	compare := func(what string, got map[string]studyAnswer, only bool) {
		t.Helper()
		for uid, w := range want {
			if a, ok := got[uid]; !ok || a != w {
				t.Errorf("%s answers the study %s as %v (found %v), its shown series hold %v", what, uid, a, ok, w)
			}
		}
		for uid := range got {
			if _, ok := want[uid]; !ok && only {
				t.Errorf("%s answers the study %s, which holds no series that shows", what, uid)
			}
		}
	}
	out := find(append([]string{"QueryRetrieveLevel=STUDY"}, studyKeys...)...)
	compare("a C-FIND of every study", findStudies(t, out), true)
	compare("a QIDO-RS search of every study", s.qidoStudies(t, key, fields), false)

	// A match by the hidden series' modality: exactly the studies whose
	// shown series have it, never the hidden study for what it hid.
	match, some := map[string]bool{}, false
	for uid, w := range want {
		match[uid] = slices.Contains(strings.Split(w.modalities, "\\"), hidden.modality)
		some = some || match[uid]
	}
	if !some {
		t.Fatalf("no study that shows holds a %s series, so a match by it proves nothing: %v", hidden.modality, want)
	}
	byModality := func(what string, got map[string]studyAnswer) {
		t.Helper()
		for uid, m := range match {
			if _, ok := got[uid]; ok != m {
				t.Errorf("%s by ModalitiesInStudy=%s: the study %s (shown series %v) matched %v, want %v", what, hidden.modality, uid, want[uid], ok, m)
			}
		}
	}
	out = find("QueryRetrieveLevel=STUDY", "StudyInstanceUID", "ModalitiesInStudy="+hidden.modality)
	byModality("a C-FIND", findStudies(t, out))
	byModality("a QIDO-RS search", s.qidoStudies(t, key, "ModalitiesInStudy="+hidden.modality))

	if out := find("QueryRetrieveLevel=SERIES", "StudyInstanceUID="+hidden.studyUID, "SeriesInstanceUID"); strings.Contains(out, hidden.seriesUID) {
		t.Errorf("a C-FIND of the hidden study's series matches the series a rejection note hid (%s):\n%s", hidden.seriesUID, out)
	}
	if out := find("QueryRetrieveLevel=SERIES", "StudyInstanceUID="+shown.studyUID, "SeriesInstanceUID"); !strings.Contains(out, shown.seriesUID) {
		t.Fatalf("a C-FIND of a study's series does not match the series that shows (%s):\n%s", shown.seriesUID, out)
	}
	if n := get(hidden); n != 0 {
		t.Errorf("a C-GET of the series a rejection note hid sent %d files, want none", n)
	}
	if n := get(shown); n == 0 {
		t.Fatalf("a C-GET of the series that shows sent no file")
	}
}
