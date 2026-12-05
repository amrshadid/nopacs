// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestDownloadChoosesExactly guards a set chosen to the file: an exclusion
// takes a series out of the patients named whole, an instance reference
// fetches that instance alone (one in the middle of its series' stream), a
// list's !REF line excludes as --exclude does, and the result carries the
// plan that was shown, with what was excluded.
func TestDownloadChoosesExactly(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	dir := t.TempDir()

	out := filepath.Join(dir, "out")
	doc := document(t, r.run("dataset", "download", "lab1", "pat-a", "pat-b", "--exclude", "pat-a/stu-1/ser-1", "--out", out, "--json"))
	if doc["files"] != float64(3) || doc["total"] != float64(3) {
		t.Errorf("two patients less one series: %v", doc)
	}
	plan, _ := doc["plan"].(map[string]any)
	excluded, _ := plan["excluded"].(map[string]any)
	if plan["patients"] != float64(2) || plan["studies"] != float64(3) || plan["series"] != float64(3) || plan["files"] != float64(3) ||
		excluded["files"] != float64(2) || excluded["bytes"] != float64(2000) {
		t.Errorf("the plan: %v", plan)
	}
	if got := sortedKeys(readTree(t, out)); strings.Join(got, ",") != "pat-a/stu-1/ser-2/1.2.3.2.1.dcm,pat-a/stu-2/ser-1/1.2.3.3.1.dcm,pat-b/stu-1/ser-1/1.2.3.4.1.dcm" {
		t.Errorf("the tree holds %v", got)
	}

	one := filepath.Join(dir, "one")
	doc = document(t, r.run("dataset", "download", "lab1", "pat-a/stu-1/ser-1/1.2.3.1.2", "--out", one, "--json"))
	if doc["files"] != float64(1) {
		t.Errorf("one instance: %v", doc)
	}
	if got := sortedKeys(readTree(t, one)); strings.Join(got, ",") != "pat-a/stu-1/ser-1/1.2.3.1.2.dcm" {
		t.Errorf("one instance wrote %v", got)
	}

	list := filepath.Join(dir, "refs.txt")
	if err := os.WriteFile(list, []byte("pat-a\n!pat-a/stu-2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	listed := filepath.Join(dir, "listed")
	doc = document(t, r.run("dataset", "download", "lab1", "--refs-file", list, "--out", listed, "--json"))
	if got := sortedKeys(readTree(t, listed)); doc["files"] != float64(3) || len(got) != 3 || strings.Contains(strings.Join(got, ","), "stu-2") {
		t.Errorf("a list with an exclusion line: %v, wrote %v", doc, got)
	}
}

// TestDownloadPlanStopsBeforeTheBytes guards --plan: it says what the set
// holds, as labeled values or a JSON document, writes nothing (not even the
// directory), names an exclusion that took nothing out, and a resumed set
// keeps the exclusions its selection file recorded.
func TestDownloadPlanStopsBeforeTheBytes(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	dir := t.TempDir()
	out := filepath.Join(dir, "never")
	res := r.run("dataset", "download", "lab1", "pat-a", "--exclude", "pat-a/stu-2", "--exclude", "pat-z", "--out", out, "--plan")
	if res.code != 0 {
		t.Fatalf("--plan: %+v", res)
	}
	for _, want := range []string{"Tenant:", "lab1", "Patients:", "Studies:", "Series:", "Files:", "3 files (2.9 KiB)", "Excluded:", "1 file (1.1 KiB)",
		"Already whole:", "0 files (0 B) in " + out, "To fetch:", "Took nothing out:", "pat-z"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("the plan lacks %q:\n%q", want, res.stdout)
		}
	}
	if !strings.Contains(res.stderr, "the exclusion pat-z took nothing out of the set") {
		t.Errorf("standard error: %q", res.stderr)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Errorf("--plan made the directory: %v", err)
	}
	text := r.run("dataset", "download", "lab1", "pat-a", "--exclude", "pat-a/stu-2", "--out", filepath.Join(dir, "shown"), "--progress", "text")
	if line := "plan: 1 patient, 1 study, 2 series, 3 files (2.9 KiB); 1 file (1.1 KiB) excluded\n"; text.code != 0 || !strings.Contains(text.stderr, line) ||
		strings.Index(text.stderr, line) > strings.Index(text.stderr, "3/3 files") {
		t.Errorf("the plan before the bytes: %+v", text)
	}

	sel := filepath.Join(dir, "sel.json")
	got := filepath.Join(dir, "got")
	r.must("dataset", "download", "lab1", "pat-a", "--exclude", "pat-a/stu-1", "--out", got, "--selection", sel, "--quiet")
	doc := document(t, r.run("dataset", "download", "lab1", "--selection", sel, "--out", got, "--plan", "--json"))
	excluded, _ := doc["excluded"].(map[string]any)
	whole, _ := doc["whole"].(map[string]any)
	if doc["files"] != float64(1) || excluded["files"] != float64(3) || whole["files"] != float64(1) || doc["tenant"] != "lab1" {
		t.Errorf("the plan of a set resumed from its selection file: %v", doc)
	}
}

// TestDownloadRefusesWhatChoosesNothing guards the refusals of a set chosen
// exactly: an exclusion alone, exclusions that leave nothing, an instance
// the series does not hold, a reference of five parts, and a batch list that
// names an instance or an exclusion, which a batch would drop unseen.
func TestDownloadRefusesWhatChoosesNothing(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"dataset", "download", "lab1", "--exclude", "pat-a", "--out", out}, 2, "an exclusion alone names nothing"},
		{[]string{"dataset", "download", "lab1", "pat-b", "--exclude", "pat-b/stu-1", "--out", out}, 2, "nothing is left to download"},
		{[]string{"dataset", "download", "lab1", "pat-a/stu-1/ser-1/9.9.9", "--out", out}, 4, "holds no instance 9.9.9"},
		{[]string{"dataset", "download", "lab1", "a/b/c/d/e", "--out", out}, 2, "use <patient>[/<study>[/<series>[/<instance>]]]"},
		{[]string{"dataset", "download", "lab1", "pat-a", "--exclude", "a//b", "--out", out}, 2, "--exclude"},
	} {
		res := r.run(c.args...)
		if res.code != c.code || !strings.Contains(res.stderr, c.want) {
			t.Errorf("nopacs %s: %+v, want exit %d saying %q", strings.Join(c.args, " "), res, c.code, c.want)
		}
	}
	for name, body := range map[string]string{"an exclusion": "pat-a\n!pat-a/stu-1\n", "an instance": "pat-a/stu-1/ser-1/1.2.3.1.1\n"} {
		list := filepath.Join(dir, "batch.txt")
		if err := os.WriteFile(list, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if res := r.run("correction", "delete-batch", "lab1", "--file", list, "--reason", "x", "--yes"); res.code != 2 || !strings.Contains(res.stderr, "a batch names") {
			t.Errorf("a batch list with %s: %+v", name, res)
		}
	}
}

// sortedKeys returns the paths of a tree in order.
func sortedKeys(tree map[string][]byte) []string {
	out := make([]string, 0, len(tree))
	for k := range tree {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// TestDownloadPlanOfInstancesCountsOnlyWhatTheyName guards the plan of a set
// chosen by instances: its series are the series of the instances named, its
// files and bytes are those instances, never the whole series they sit in.
func TestDownloadPlanOfInstancesCountsOnlyWhatTheyName(t *testing.T) {
	r := newArchiveRig(t)
	seedMany(r, 3, 4, 500)
	out := filepath.Join(t.TempDir(), "never")
	doc := document(t, r.run("dataset", "download", "lab1", "pat-p/stu-1/ser-1/1.7.1.1", "pat-p/stu-1/ser-1/1.7.1.2", "pat-p/stu-1/ser-3/1.7.3.4", "--out", out, "--plan", "--json"))
	if doc["files"] != float64(3) || doc["series"] != float64(2) || doc["studies"] != float64(1) || doc["patients"] != float64(1) {
		t.Errorf("the plan of three instances in two series: %v", doc)
	}
	one := document(t, r.run("dataset", "download", "lab1", "pat-p/stu-1/ser-2/1.7.2.1", "--out", out, "--plan", "--json"))
	if one["files"] != float64(1) || one["series"] != float64(1) {
		t.Errorf("the plan of one instance: %v", one)
	}
}
