// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/cli"
)

// exportRig serves the export route of a rig with handler.
func exportRig(t *testing.T, handler http.HandlerFunc) *rig {
	t.Helper()
	r := newRig(t)
	r.fake.ExportHandler = handler
	return r
}

// wholeExport answers body with the trailers that prove it whole.
func wholeExport(body, rows string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8; header=present")
		w.Header().Set("Trailer", "Nopacs-Rows, Nopacs-Complete")
		_, _ = w.Write([]byte(body))
		w.Header().Set("Nopacs-Rows", rows)
		w.Header().Set("Nopacs-Complete", "true")
	}
}

// TestExportWritesAWholeStreamAndSendsItsParameters guards the command's
// request and output: the condition, level, format, fields and the
// spreadsheet guard reach the route as query parameters, a stream with its
// trailers is written to standard output and to the file named by --to, and
// the count is said on standard error, never in the data.
func TestExportWritesAWholeStreamAndSendsItsParameters(t *testing.T) {
	var got string
	h := wholeExport("patient,study\r\npat-1,stu-1\r\n", "1")
	r := exportRig(t, func(w http.ResponseWriter, req *http.Request) {
		got = req.URL.RawQuery
		h(w, req)
	})
	res := r.run("search", "export", "lab1", `Modality == "MR"`, "--level", "study", "--fields", "study.date,calling_ae", "--spreadsheet-safe")
	if res.code != 0 || res.stdout != "patient,study\r\npat-1,stu-1\r\n" || !strings.Contains(res.stderr, "exported 1 row") {
		t.Fatalf("exit %d, stdout %q, stderr %q", res.code, res.stdout, res.stderr)
	}
	for _, want := range []string{"fields=study.date%2Ccalling_ae", "level=study", "q=Modality+%3D%3D+%22MR%22", "spreadsheet_safe=true"} {
		if !strings.Contains(got, want) {
			t.Errorf("the request's query %q lacks %q", got, want)
		}
	}
	file := filepath.Join(t.TempDir(), "out.csv")
	if res := r.run("search", "export", "lab1", "--out", file); res.code != 0 {
		t.Fatalf("--to: exit %d: %s", res.code, res.stderr)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "patient,study\r\npat-1,stu-1\r\n" {
		t.Errorf("the file holds %q, %v", b, err)
	}
}

// TestExportLimitReachesTheRouteAndSaysMore guards --limit: it reaches the
// route as the limit parameter, and when the server's Nopacs-More trailer
// says rows were left, a line on standard error says so; a limit below one
// is refused before any request.
func TestExportLimitReachesTheRouteAndSaysMore(t *testing.T) {
	var got string
	r := exportRig(t, func(w http.ResponseWriter, req *http.Request) {
		got = req.URL.RawQuery
		w.Header().Set("Trailer", "Nopacs-Rows, Nopacs-Complete, Nopacs-More")
		_, _ = w.Write([]byte("patient\r\npat-1\r\n"))
		w.Header().Set("Nopacs-Rows", "1")
		w.Header().Set("Nopacs-Complete", "true")
		w.Header().Set("Nopacs-More", "true")
	})
	res := r.run("search", "export", "lab1", "--limit", "1")
	if res.code != 0 || !strings.Contains(got, "limit=1") || !strings.Contains(res.stderr, "more rows match; --limit 1 stopped the export there") {
		t.Errorf("exit %d, query %q, stderr %q", res.code, got, res.stderr)
	}
	if res := r.run("search", "export", "lab1", "--limit", "0"); res.code != 2 {
		t.Errorf("--limit 0: exit %d, %q", res.code, res.stderr)
	}
}

// TestExportRefusesAStreamWithoutProofOfItsEnd guards the command against an
// export that stops short: a body with no trailers, one with only the rows
// trailer, a connection aborted after some rows (what a server that was
// killed leaves), and a JSON Lines body whose end line is missing or counts
// other rows are each refused with a non-zero exit and a message that says
// the export is not whole, and the file named by --to is not left behind.
func TestExportRefusesAStreamWithoutProofOfItsEnd(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"no trailers": func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("a\r\n1\r\n")) },
		"no complete trailer": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Trailer", "Nopacs-Rows")
			_, _ = w.Write([]byte("a\r\n1\r\n"))
			w.Header().Set("Nopacs-Rows", "1")
		},
		"complete is not true": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Trailer", "Nopacs-Rows, Nopacs-Complete")
			_, _ = w.Write([]byte("a\r\n1\r\n"))
			w.Header().Set("Nopacs-Rows", "1")
			w.Header().Set("Nopacs-Complete", "false")
		},
		"aborted after some rows": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Trailer", "Nopacs-Rows, Nopacs-Complete")
			_, _ = w.Write([]byte("a\r\n1\r\n"))
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		},
	}
	jsonl := func(body, rows string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Trailer", "Nopacs-Rows, Nopacs-Complete")
			_, _ = w.Write([]byte(body))
			w.Header().Set("Nopacs-Rows", rows)
			w.Header().Set("Nopacs-Complete", "true")
		}
	}
	cases["jsonl without its end line"] = jsonl("{\"a\":1}\n", "1")
	cases["jsonl end line of other rows"] = jsonl("{\"a\":1}\n{\"_end\": true, \"rows\": 2}\n", "1")
	for name, h := range cases {
		r := exportRig(t, h)
		file := filepath.Join(t.TempDir(), "out.csv")
		args := []string{"search", "export", "lab1", "--out", file}
		if strings.HasPrefix(name, "jsonl") {
			args = append(args, "--format", "jsonl")
		}
		res := r.run(args...)
		if res.code == 0 || !strings.Contains(res.stderr, "not whole") {
			t.Errorf("%s: exit %d, stderr %q: want a refusal that says the export is not whole", name, res.code, res.stderr)
		}
		if _, err := os.Stat(file); err == nil {
			t.Errorf("%s: the file was kept", name)
		}
		if left, _ := filepath.Glob(filepath.Join(filepath.Dir(file), "."+filepath.Base(file)+".*.part")); len(left) != 0 {
			t.Errorf("%s: a partial file was left: %v", name, left)
		}
	}
	ok := exportRig(t, jsonl("{\"a\":1}\n{\"_end\": true, \"rows\": 1}\n", "1"))
	if res := ok.run("search", "export", "lab1", "--format", "jsonl"); res.code != 0 || !strings.Contains(res.stdout, `"_end"`) {
		t.Errorf("a whole JSON Lines export: exit %d, %q", res.code, res.stderr)
	}
}

// TestExportShowsTheServersRefusal guards a refusal before the stream: the
// route's JSON error becomes the message and the exit code of its kind.
func TestExportShowsTheServersRefusal(t *testing.T) {
	r := exportRig(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"invalid_argument","message":"level: is patient, study or series"}`))
	})
	res := r.run("search", "export", "lab1", "--level", "series")
	if res.code == 0 || !strings.Contains(res.stderr, "level: is patient, study or series") || res.stdout != "" {
		t.Errorf("exit %d, stdout %q, stderr %q", res.code, res.stdout, res.stderr)
	}
	if res := r.run("search", "export", "lab1", "--level", "instance"); res.code == 0 || !strings.Contains(res.stderr, "--level") {
		t.Errorf("a level that does not exist: exit %d, %q", res.code, res.stderr)
	}
	if res := r.run("search", "export", "lab1", "--format", "jsonl", "--spreadsheet-safe"); res.code == 0 || !strings.Contains(res.stderr, "csv") {
		t.Errorf("the guard asked of JSON Lines: exit %d, %q", res.code, res.stderr)
	}
}

// TestExportCanceledMidStreamLeavesNoFile guards the file named by --to when
// the command is canceled (an interrupt or a termination request) after some
// rows were written: the partial file beside its name is removed, the name
// itself is not created, and the command fails saying so.
func TestExportCanceledMidStreamLeavesNoFile(t *testing.T) {
	streaming := make(chan struct{})
	r := exportRig(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8; header=present")
		_, _ = w.Write([]byte("patient\r\npat-1\r\n"))
		w.(http.Flusher).Flush()
		close(streaming)
		<-req.Context().Done()
	})
	dir := t.TempDir()
	file := filepath.Join(dir, "out.csv")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	partial := make(chan []string, 1)
	go func() {
		<-streaming
		// Cancel once the rows are on disk beside the name.
		var left []string
		for range 500 {
			left, _ = filepath.Glob(filepath.Join(dir, "."+filepath.Base(file)+".*.part"))
			if len(left) == 1 {
				if st, err := os.Stat(left[0]); err == nil && st.Size() > 0 {
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		partial <- left
		cancel()
	}()
	var stdout, stderr bytes.Buffer
	code := cli.Run(ctx, []string{"search", "export", "lab1", "--out", file}, cli.Env{
		Stdout: &stdout, Stderr: &stderr, Getenv: func(k string) string { return r.env[k] }, Now: func() time.Time { return fixedNow }, Location: zone,
	})
	if left := <-partial; len(left) != 1 {
		t.Fatalf("while streaming the partial file was %v, want one beside the name", left)
	}
	if code == 0 || stderr.Len() == 0 {
		t.Errorf("a canceled export exited %d with stderr %q, want a failure that says so", code, stderr.String())
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "."+filepath.Base(file)+".*.part")); len(left) != 0 {
		t.Errorf("a canceled export left %v", left)
	}
	if _, err := os.Stat(file); err == nil {
		t.Error("a canceled export created the file named by --to")
	}
}

// TestExportNotFoundIsNotFound guards a 404 from the export route that carries
// no code of the API's: it is exit 4 (not found), not an outage exit 9 that a
// script retries for something that will never come.
func TestExportNotFoundIsNotFound(t *testing.T) {
	r := exportRig(t, func(w http.ResponseWriter, _ *http.Request) {
		http.NotFound(w, nil)
	})
	res := r.run("search", "export", "lab1", `Modality == "MR"`)
	if res.code != 4 || res.stdout != "" {
		t.Errorf("a 404 export: exit %d, stdout %q, stderr %q, want exit 4", res.code, res.stdout, res.stderr)
	}
}

// TestExportRefusesToReplaceAFile guards --out: a file already there is kept
// and the export is refused (exit 5) before anything is read, unless --force
// replaces it.
func TestExportRefusesToReplaceAFile(t *testing.T) {
	r := exportRig(t, wholeExport("patient,study\r\npat-1,stu-1\r\n", "1"))
	file := filepath.Join(t.TempDir(), "out.csv")
	if err := os.WriteFile(file, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := r.run("search", "export", "lab1", "--out", file)
	if res.code != 5 || !strings.Contains(res.stderr, "exists") || !strings.Contains(res.stderr, "--force") {
		t.Errorf("an export over a file: exit %d, %q", res.code, res.stderr)
	}
	if b, _ := os.ReadFile(file); string(b) != "precious" {
		t.Errorf("the file was replaced: %q", b)
	}
	if res := r.run("search", "export", "lab1", "--out", file, "--force"); res.code != 0 {
		t.Fatalf("--force: exit %d: %s", res.code, res.stderr)
	}
	if b, _ := os.ReadFile(file); string(b) != "patient,study\r\npat-1,stu-1\r\n" {
		t.Errorf("--force left %q", b)
	}
}
