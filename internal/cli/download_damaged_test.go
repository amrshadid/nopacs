// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/cli/client"
)

// damagedData serves the files of one patient, in the stream's order, and
// answers data loss for one of them right after announcing it (and after
// sending sentBefore bytes of it), as a server does for an object found
// missing or damaged on its storage.
type damagedData struct {
	nopacsv1connect.UnimplementedDataServiceHandler
	files      []damagedFile
	damaged    string
	sentBefore int
}

// damagedFile is one file of damagedData: where it is and what it holds.
type damagedFile struct {
	series, id string
	data       []byte
}

// ReadFiles streams the files after the request's position.
func (d *damagedData) ReadFiles(_ context.Context, req *v1.ReadFilesRequest, st nopacsv1connect.DataServiceReadFilesServerStream) error {
	from := 0
	if after := req.GetStartAfter().GetInstanceId(); after != "" {
		for i, f := range d.files {
			if f.id == after {
				from = i + 1
			}
		}
	}
	last := ""
	for _, f := range d.files[from:] {
		if want := req.GetSeriesLabel(); want != "" && f.series != want {
			continue
		}
		if f.series != last {
			last = f.series
			m := &v1.SeriesMarker{PatientLabel: "pat-p", StudyLabel: "stu-1", SeriesLabel: f.series}
			if err := st.Send(&v1.ReadFilesResponse{Part: &v1.ReadFilesResponse_Series{Series: m}}); err != nil {
				return err
			}
		}
		sum := sha256.Sum256(f.data)
		a := &v1.ArchivedFile{InstanceId: f.id, PatientLabel: "pat-p", StudyLabel: "stu-1", SeriesLabel: f.series, Length: int64(len(f.data)), Sha256: hex.EncodeToString(sum[:])}
		if err := st.Send(&v1.ReadFilesResponse{Part: &v1.ReadFilesResponse_File{File: a}}); err != nil {
			return err
		}
		if req.GetAnnounceOnly() {
			continue
		}
		if f.id == d.damaged {
			if d.sentBefore > 0 {
				c := &v1.FileChunk{Offset: 0, Data: f.data[:d.sentBefore]}
				if err := st.Send(&v1.ReadFilesResponse{Part: &v1.ReadFilesResponse_Chunk{Chunk: c}}); err != nil {
					return err
				}
			}
			return connect.NewError(connect.CodeDataLoss, "an instance of the series pat-p/stu-1/"+f.series+" was found damaged on its storage")
		}
		if len(f.data) > 0 {
			c := &v1.FileChunk{Offset: 0, Data: f.data}
			if err := st.Send(&v1.ReadFilesResponse{Part: &v1.ReadFilesResponse_Chunk{Chunk: c}}); err != nil {
				return err
			}
		}
	}
	return nil
}

// TestDownloadFetchesTheRestWhenTheArchiveRefusesOneFileAsDamaged guards the
// answer to a file the server refuses as data loss, whether before any of its
// bytes or after some: that file is removed whole (no .part, no record) and
// named, every other file of the set, in the same series and in the next, is
// still fetched and checked, no empty partial file is left, and the command
// says so and exits 10 (data loss) once the rest is done.
func TestDownloadFetchesTheRestWhenTheArchiveRefusesOneFileAsDamaged(t *testing.T) {
	for name, sent := range map[string]int{"before any byte": 0, "after some bytes": 40} {
		t.Run(name, func(t *testing.T) {
			var files []damagedFile
			want := map[string][]byte{}
			for _, f := range [][2]string{{"ser-1", "1.7.1"}, {"ser-1", "1.7.2"}, {"ser-1", "1.7.3"}, {"ser-2", "1.7.4"}} {
				data := []byte(strings.Repeat(f[1]+"|", 50))
				files = append(files, damagedFile{series: f[0], id: f[1], data: data})
				if f[1] != "1.7.2" {
					want["pat-p/stu-1/"+f[0]+"/"+f[1]+".dcm"] = data
				}
			}
			srv := connect.NewServer()
			nopacsv1connect.RegisterDataServiceHandler(srv, &damagedData{files: files, damaged: "1.7.2", sentBefore: sent})
			mux := http.NewServeMux()
			connecthttp.Mount(mux, srv)
			ts := httptest.NewServer(mux)
			t.Cleanup(ts.Close)
			env := map[string]string{client.EnvServer: ts.URL, client.EnvKey: testKey}

			for _, parallel := range []string{"1", "4"} {
				out := filepath.Join(t.TempDir(), "out")
				res := runWith(env, "dataset", "download", "lab1", "pat-p", "--out", out, "--parallel", parallel, "--quiet")
				if res.code != 10 {
					t.Errorf("parallel %s: exit %d, want 10\n%s\n%s", parallel, res.code, res.stdout, res.stderr)
				}
				if !strings.Contains(res.stdout, "downloaded 3 files") || !strings.Contains(res.stdout, "1 failed") {
					t.Errorf("parallel %s: standard output %q", parallel, res.stdout)
				}
				for _, w := range []string{"1 file did not match", filepath.FromSlash("pat-p/stu-1/ser-1/1.7.2.dcm"), "every other file of the set was fetched and checked"} {
					if !strings.Contains(res.stderr, w) {
						t.Errorf("parallel %s: standard error lacks %q:\n%s", parallel, w, res.stderr)
					}
				}
				if strings.Contains(res.stderr, "already sent") || strings.Contains(res.stderr, "1 files") {
					t.Errorf("parallel %s: standard error has a wrong sentence:\n%s", parallel, res.stderr)
				}
				// Every healthy file is whole and right, and nothing else is
				// on disk: no .part, no record, no empty file, no file for the
				// damaged one.
				checkTree(t, out, want)
			}
		})
	}
}
