// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// videoTool returns the path of an ffmpeg tool (ffmpeg, ffprobe), or skips
// the test when the machine has none: they make the stream and count its
// frames, so the answer is judged by a reader that is not this server.
func videoTool(t testing.TB, name string) string {
	t.Helper()
	if dir := os.Getenv("NOPACS_FFMPEG"); dir != "" {
		return filepath.Join(dir, name)
	}
	path, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s is not installed, so no video stream is made or counted", name)
	}
	return path
}

// transportStream returns six frames of H.264 video, 64 by 48, held in an
// MPEG-2 transport stream, made by ffmpeg from its test pattern.
func transportStream(t testing.TB) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "six.ts")
	out, err := exec.Command(videoTool(t, "ffmpeg"), "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=size=64x48:rate=25:duration=0.24",
		"-c:v", "libx264", "-preset", "ultrafast", "-x264opts", "bframes=1:keyint=3:no-scenecut", "-f", "mpegts", path).CombinedOutput() // #nosec G204 -- a tool path from the test's own environment.
	if err != nil {
		t.Skipf("ffmpeg cannot make the stream (%v): %s", err, out)
	}
	b, err := os.ReadFile(path) // #nosec G304 -- the test's own temporary file.
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// framesOfVideo returns how many frames ffprobe counts in the video file at
// path.
func framesOfVideo(t testing.TB, path string) int {
	t.Helper()
	out, err := exec.Command(videoTool(t, "ffprobe"), "-v", "error", "-count_frames", "-select_streams", "v:0",
		"-show_entries", "stream=nb_read_frames", "-of", "csv=p=0", path).Output() // #nosec G204 -- a tool path from the test's own environment.
	if err != nil {
		t.Fatalf("ffprobe cannot read the answer: %v", err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("ffprobe counted %q frames", out)
	}
	return n
}

// TestDICOMwebServesAVideoInItsOwnMediaType guards the frames of a video
// instance (MPEG-4 AVC/H.264 held in a transport stream, six frames) asked
// in its own media type (PS3.18 Table 8.7.3-5): the answer is video/mp4 and
// an MP4 file whose frames ffprobe counts as the instance's Number of
// Frames, where the stored bytes were a transport stream under the same
// name; asked as application/octet-stream it is the stored stream. A masked
// key is answered 404 for the video, as for a frame of an image archived as
// received: the instance is absent to it.
func TestDICOMwebServesAVideoInItsOwnMediaType(t *testing.T) {
	t.Parallel()
	stream := transportStream(t)
	const avc = "1.2.840.10008.1.2.4.102"
	file := testkit.VideoFile(t, corpusFile(t, "MR_small.dcm"), avc, stream, 6)
	f := newPlaceFixture(t)
	a := receiveArchive(t, f, [][]byte{file, corpusFile(t, "jpeg_3frame_nobot.dcm")})
	web := serveWeb(t, f.env)
	inst := instancePath(uidsOfFile(t, file))

	got := web.get(t, http.MethodGet, webPath(inst+"/frames/1"), f.lab1Reader, "Accept", `multipart/related; type="video/mp4"`)
	parts := partsOf(t, got, "video/mp4")
	if len(parts) != 1 || !strings.HasPrefix(parts[0].contentType, "video/mp4") {
		t.Fatalf("the video as video/mp4: %d parts, Content-Type %q", len(parts), clipBody(got.body))
	}
	body := parts[0].body
	if len(body) < 12 || string(body[4:8]) != "ftyp" {
		t.Fatalf("the answer is not an MP4 file: it begins %q", clipBody(body))
	}
	if bytes.Equal(body, stream) {
		t.Error("the answer is the stored transport stream under the name video/mp4")
	}
	path := filepath.Join(t.TempDir(), "answer.mp4")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if n := framesOfVideo(t, path); n != 6 {
		t.Errorf("ffprobe counts %d frames in the answer, want the instance's 6", n)
	}

	stored := partsOf(t, web.get(t, http.MethodGet, webPath(inst+"/frames/1"), f.lab1Reader, "Accept", `multipart/related; type="application/octet-stream"; transfer-syntax=*`),
		"application/octet-stream")
	if len(stored) != 1 || !bytes.Equal(stored[0].body, stream) {
		t.Error("the video asked as stored is not the stored stream")
	}

	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	asVideo := web.get(t, http.MethodGet, webPath(inst+"/frames/1"), masked, "Accept", `multipart/related; type="video/mp4"`)
	asImage := web.get(t, http.MethodGet, webPath(instancePath(uidsOfFile(t, corpusFile(t, "jpeg_3frame_nobot.dcm")))+"/frames/1"), masked)
	if asVideo.status != asImage.status || asVideo.status != http.StatusNotFound {
		t.Errorf("a masked key's frame of the video: %d %q, of an image archived as received: %d %q; they are met alike",
			asVideo.status, clipBody(asVideo.body), asImage.status, clipBody(asImage.body))
	}

	// A video holds one stream: no other frame number exists.
	if two := web.get(t, http.MethodGet, webPath(inst+"/frames/2"), f.lab1Reader, "Accept", `multipart/related; type="video/mp4"`); two.status != http.StatusNotFound {
		t.Errorf("frame 2 of the video: %d %q, want 404", two.status, clipBody(two.body))
	}

	// A stored file that is not what was archived is never sent: one byte of
	// the stream changed on disk is answered 500 before any of it is.
	for _, p := range a.seriesList(t) {
		for _, held := range a.held(t, p) {
			if held.SOPInstanceUID != uidsOfFile(t, file).sop {
				continue
			}
			path := filepath.Join(f.root, "lab1", "mri", filepath.FromSlash(held.Key))
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			b[len(b)-20] ^= 0xFF
			if err := os.WriteFile(path, b, 0o600); err != nil { // #nosec G703 -- the tampered file is under the test's own root.
				t.Fatal(err)
			}
		}
	}
	bad := web.get(t, http.MethodGet, webPath(inst+"/frames/1"), f.lab1Reader, "Accept", `multipart/related; type="video/mp4"`)
	if bad.status != http.StatusInternalServerError || len(bad.body) != 0 {
		t.Errorf("the video whose file was changed: %d with %d bytes of body %q, want 500 and none", bad.status, len(bad.body), clipBody(bad.body))
	}
}

// TestDICOMwebRefusesAVideoOfTooManyFragments guards the bound on the
// fragments a video's Pixel Data may hold to be served as video: a stream cut
// into more than the server walks is answered 406 with the reason and where
// to get it, the instance or its bulk data, not 500 as a damaged file is.
func TestDICOMwebRefusesAVideoOfTooManyFragments(t *testing.T) {
	t.Parallel()
	const avc = "1.2.840.10008.1.2.4.102"
	file := testkit.VideoFileOfFragments(t, corpusFile(t, "MR_small.dcm"), avc, 1<<20+8)
	f := newPlaceFixture(t)
	receiveArchive(t, f, [][]byte{file})
	web := serveWeb(t, f.env)
	inst := instancePath(uidsOfFile(t, file))
	got := web.get(t, http.MethodGet, webPath(inst+"/frames/1"), f.lab1Reader, "Accept", `multipart/related; type="video/mp4"`)
	if got.status != http.StatusNotAcceptable || !strings.Contains(string(got.body), "too many fragments to be served as video") ||
		!strings.Contains(string(got.body), "retrieve the instance or its bulk data") {
		t.Errorf("a video of %d fragments: %d %q, want 406 saying it has too many fragments", 1<<20+8, got.status, clipBody(got.body))
	}
}
