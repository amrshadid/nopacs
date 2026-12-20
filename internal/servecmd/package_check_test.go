// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The variable of the download package outside check, listed in
// docs/develop/testing.md: the Python, with bagit.py, that runs
// scripts/check/download-package.py.
const pythonPackageEnv = "NOPACS_CHECK_PACKAGE_PYTHON"

// TestDownloadPackagesWithOutsideTools guards download packages against
// tools that are not NoPACs, on a real server process: a tenant that
// archives a public CT study as received makes a tar, a ZIP and a BagIt bag
// of it, and curl (a plain fetch, a resume with -C -, ranges and If-Range),
// tar, unzip, shasum -c, bagit.py --validate and dcmdump read what is
// served; a revoked package answers 410, a token that names nothing 404, and
// a link with a key or a query parameter 401. It runs on SQLite.
func TestDownloadPackagesWithOutsideTools(t *testing.T) {
	python, asked := os.LookupEnv(pythonPackageEnv)
	if !asked {
		t.Skip(pythonPackageEnv + " is not set; `make check-download-package` runs this check with curl, tar, unzip, shasum and bagit.py")
	}
	if python == "" {
		t.Fatal(pythonPackageEnv + " names an interpreter with bagit.py")
	}
	if testing.Short() {
		t.Skip("runs a server process and outside tools; left out under -short")
	}
	scu := storescu(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	t.Cleanup(cancel)

	dataDir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dataDir); err != nil {
		t.Fatal(err)
	}
	listen := "127.0.0.1:" + strconv.Itoa(freePort(t))
	child := startChildEnv(t, []string{childRealEnv + "=1"}, "serve", "--data-dir", dataDir, "--listen", listen)
	waitServing(t, dataDir, child)
	hc := socketClient(dataDir)
	t.Cleanup(hc.CloseIdleConnections)
	roots := filepath.Join(filepath.Dir(dataDir), "roots")
	if err := os.MkdirAll(roots, 0o700); err != nil {
		t.Fatal(err)
	}
	const tenantName = "pkg1"
	post(t, hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"storage.directory-roots","scope":{"installation":{}},"value":`+quoted("fast="+roots)+`}}`)
	post(t, hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"`+tenantName+`","databaseType":"DATABASE_TYPE_SQLITE"}`)
	port := freePort(t)
	setting := func(name, value string) {
		post(t, hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"`+name+`","scope":{"tenant":"`+tenantName+`"},"value":`+quoted(value)+`}}`)
	}
	setting("receiver.ports", strconv.Itoa(port))
	setting("receiver.allow-as-received", "true")
	post(t, hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"`+tenantName+`","storage":{"name":"main","directory":{"root":"fast","path":"main"}}}`)
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+tenantName+`","receiver":{"name":"scanner","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","asReceived":{},"dimse":{"port":`+strconv.Itoa(port)+`,"aeTitle":"ARCHIVE","allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"}]}}}}`)
	waitWithin(t, "the receiver to be up", 20*time.Second, func() bool {
		return bytes.Contains(post(t, hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"`+tenantName+`"}`), []byte(`"RECEIVER_STATE_UP"`))
	})

	args := []string{"-aet", "STORESCU", "-aec", "ARCHIVE", "127.0.0.1", strconv.Itoa(port)}
	var originals []string
	for _, f := range ctStudy {
		p, err := filepath.Abs(filepath.Join("..", "receive", "testdata", f))
		if err != nil {
			t.Fatal(err)
		}
		originals = append(originals, p)
	}
	if out, err := exec.CommandContext(ctx, scu, append(args, originals...)...).CombinedOutput(); err != nil { //nolint:gosec // G204: a test's own tool and files.
		t.Fatalf("storescu: %v\n%s", err, out)
	}
	waitWithin(t, "the files to be archived", 90*time.Second, func() bool {
		var list struct {
			Receptions []struct {
				Step   string `json:"step"`
				Counts struct {
					FilesArchived string `json:"filesArchived"`
				} `json:"counts"`
			} `json:"receptions"`
		}
		if err := json.Unmarshal(post(t, hc, "/nopacs.v1.ReceptionService/ListReceptions", `{"tenant":"`+tenantName+`","pageSize":1000}`), &list); err != nil {
			t.Fatal(err)
		}
		archived := 0
		for _, x := range list.Receptions {
			if x.Step != "RECEPTION_STEP_DONE" {
				return false
			}
			n, _ := strconv.Atoi(x.Counts.FilesArchived)
			archived += n
		}
		return archived == len(originals)
	})

	var patients struct {
		Patients []struct {
			Label string `json:"label"`
		} `json:"patients"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.CatalogService/ListPatients", `{"tenant":"`+tenantName+`"}`), &patients); err != nil || len(patients.Patients) == 0 {
		t.Fatalf("the catalog's patients: %v, %v", patients, err)
	}
	var refs []string
	for _, p := range patients.Patients {
		refs = append(refs, p.Label)
	}
	var made struct {
		Key    struct{ ID string } `json:"key"`
		Secret string              `json:"secret"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.AccessService/CreateKey", `{"holder":"package check"}`), &made); err != nil || made.Secret == "" {
		t.Fatalf("CreateKey: %v", err)
	}
	post(t, hc, "/nopacs.v1.AccessService/SetGrant", `{"keyId":"`+made.Key.ID+`","scope":{"tenant":"`+tenantName+`"},"role":"ROLE_READER"}`)

	cfg, err := json.Marshal(map[string]any{"base": "http://" + listen, "tenant": tenantName, "key": made.Secret, "originals": originals,
		"references": refs, "dcmdump": filepath.Join(filepath.Dir(scu), "dcmdump")})
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgPath, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, python, "-I", filepath.Join("..", "..", "scripts", "check", "download-package.py"), cfgPath) //nolint:gosec // G204: the operator's interpreter.
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatalf("download-package.py: %v\n%s", err, child.logText())
	}
	// No line of the server's log holds a link's token, which sits in the
	// path of every request the script made.
	if m := regexp.MustCompile(`/packages/[^"\s]*[A-Za-z0-9_-]{43}`).FindString(child.logText()); m != "" {
		t.Errorf("the server's log holds a link's token: %s", m)
	}
	if !strings.Contains(child.logText(), "GET /packages/{tenant}/{token}/{part}") {
		t.Error("the server's log has no line of a package fetch; the check of the token's absence proved nothing")
	}
}

// preparedSources are the files the prepared-package check sends: a lossless
// JPEG-LS single frame, a two-frame RLE RGB image, an Explicit VR Little
// Endian CT (stored already in the asked syntax: copied), an Implicit VR
// plan with no pixels, and a baseline JPEG, which is lossy.
var preparedSources = []string{"MR_small_jpeg_ls_lossless.dcm", "SC_rgb_rle_2frame.dcm", "ct2n-6293.dcm", "rtplan.dcm", "jpeg_3frame_nobot.dcm"}

// dcmtkTool returns dcmtk's (or OpenJPEG's) program name from the directory
// storescu was found in, or from the PATH.
func dcmtkTool(t *testing.T, scu, name string) string {
	t.Helper()
	if p := filepath.Join(filepath.Dir(scu), name); fileExists(p) {
		return p
	}
	p, err := exec.LookPath(name)
	if err != nil {
		t.Fatalf("%s is not installed", name)
	}
	return p
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// runTool runs a program and returns its combined output.
func runTool(t *testing.T, ctx context.Context, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: a test's own tools and files.
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", filepath.Base(name), strings.Join(args, " "), err, out)
	}
	return string(out)
}

// dcmValue returns the first value dcmdump prints for the tag, or "".
func dcmValue(t *testing.T, ctx context.Context, dump, tag, file string) string {
	t.Helper()
	out := runTool(t, ctx, "", dump, "+P", tag, file)
	// The element's own line: a warning dcmdump prints first may name a tag too.
	m := regexp.MustCompile(`(?m)^\([0-9a-f]{4},[0-9a-f]{4}\) [A-Z]{2} (\[[^\]]*\]|=\S+|[^#]*?)\s+#`).FindStringSubmatch(out)
	if m == nil {
		return ""
	}
	return strings.Trim(strings.TrimSpace(m[1]), "[]")
}

// TestDownloadPreparedPackagesWithOutsideTools guards packages served in
// another transfer syntax against tools that are not NoPACs, on a real
// server process: a package asked in Explicit VR Little Endian and one in
// JPEG 2000 Lossless is made, prepared by the server, and fetched by curl
// with no key; tar extracts it, shasum -c checks the manifest, dcmdump says
// each member is in the syntax asked for, and the pixels of each member equal
// those dcmtk (dcmdjpls, dcmdrle) or OpenJPEG (opj_decompress) decode from
// the archived instance.
func TestDownloadPreparedPackagesWithOutsideTools(t *testing.T) {
	if _, asked := os.LookupEnv(pythonPackageEnv); !asked {
		t.Skip(pythonPackageEnv + " is not set; `make check-download-package` runs this check with curl, tar, shasum, dcmtk and OpenJPEG")
	}
	if testing.Short() {
		t.Skip("runs a server process and outside tools; left out under -short")
	}
	scu := storescu(t)
	dump := dcmtkTool(t, scu, "dcmdump")
	rle, jls, opj := dcmtkTool(t, scu, "dcmdrle"), dcmtkTool(t, scu, "dcmdjpls"), dcmtkTool(t, scu, "opj_decompress")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	t.Cleanup(cancel)

	dataDir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dataDir); err != nil {
		t.Fatal(err)
	}
	listen := "127.0.0.1:" + strconv.Itoa(freePort(t))
	child := startChildEnv(t, []string{childRealEnv + "=1"}, "serve", "--data-dir", dataDir, "--listen", listen)
	waitServing(t, dataDir, child)
	hc := socketClient(dataDir)
	t.Cleanup(hc.CloseIdleConnections)
	roots := filepath.Join(filepath.Dir(dataDir), "roots")
	if err := os.MkdirAll(roots, 0o700); err != nil {
		t.Fatal(err)
	}
	const tenantName = "prep1"
	post(t, hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"storage.directory-roots","scope":{"installation":{}},"value":`+quoted("fast="+roots)+`}}`)
	post(t, hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"`+tenantName+`","databaseType":"DATABASE_TYPE_SQLITE"}`)
	port := freePort(t)
	setting := func(name, value string) {
		post(t, hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"`+name+`","scope":{"tenant":"`+tenantName+`"},"value":`+quoted(value)+`}}`)
	}
	setting("receiver.ports", strconv.Itoa(port))
	setting("receiver.allow-as-received", "true")
	post(t, hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"`+tenantName+`","storage":{"name":"main","directory":{"root":"fast","path":"main"}}}`)
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+tenantName+`","receiver":{"name":"scanner","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","asReceived":{},"dimse":{"port":`+strconv.Itoa(port)+`,"aeTitle":"ARCHIVE","allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"}]}}}}`)
	waitWithin(t, "the receiver to be up", 20*time.Second, func() bool {
		return bytes.Contains(post(t, hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"`+tenantName+`"}`), []byte(`"RECEIVER_STATE_UP"`))
	})
	var originals []string
	for _, f := range preparedSources {
		p, err := filepath.Abs(filepath.Join("..", "receive", "testdata", f))
		if err != nil {
			t.Fatal(err)
		}
		originals = append(originals, p)
	}
	// Each file is sent in the syntax it is stored in: storescu proposes
	// the compressed one only when asked.
	proposals := map[string]string{"MR_small_jpeg_ls_lossless.dcm": "-xt", "SC_rgb_rle_2frame.dcm": "-xr", "jpeg_3frame_nobot.dcm": "-xy"}
	for _, p := range originals {
		args := []string{"-aet", "STORESCU", "-aec", "ARCHIVE"}
		if flag, ok := proposals[filepath.Base(p)]; ok {
			args = append(args, flag)
		}
		args = append(args, "127.0.0.1", strconv.Itoa(port), p)
		if out, err := exec.CommandContext(ctx, scu, args...).CombinedOutput(); err != nil { //nolint:gosec // G204: a test's own tool and files.
			t.Fatalf("storescu: %v\n%s", err, out)
		}
	}
	waitWithin(t, "the files to be archived", 90*time.Second, func() bool {
		var list struct {
			Receptions []struct {
				Step   string `json:"step"`
				Counts struct {
					FilesArchived string `json:"filesArchived"`
				} `json:"counts"`
			} `json:"receptions"`
		}
		if err := json.Unmarshal(post(t, hc, "/nopacs.v1.ReceptionService/ListReceptions", `{"tenant":"`+tenantName+`","pageSize":1000}`), &list); err != nil {
			t.Fatal(err)
		}
		archived := 0
		for _, x := range list.Receptions {
			if x.Step != "RECEPTION_STEP_DONE" {
				return false
			}
			n, _ := strconv.Atoi(x.Counts.FilesArchived)
			archived += n
		}
		return archived == len(originals)
	})
	var patients struct {
		Patients []struct {
			Label string `json:"label"`
		} `json:"patients"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.CatalogService/ListPatients", `{"tenant":"`+tenantName+`"}`), &patients); err != nil || len(patients.Patients) == 0 {
		t.Fatalf("the catalog's patients: %v, %v", patients, err)
	}
	var refs []string
	for _, p := range patients.Patients {
		refs = append(refs, quoted(p.Label))
	}

	// What each archived instance's pixels are, decoded by dcmtk: the bytes
	// dcmdump +W writes of the file, after dcmdrle or dcmdjpls where the
	// instance is stored compressed.
	type source struct {
		path, uid, syntax string
		rawPixels         []byte
		samples, frames   string
	}
	byUID := map[string]*source{}
	work := t.TempDir()
	for i, p := range originals {
		s := &source{path: p, uid: dcmValue(t, ctx, dump, "0008,0018", p), syntax: dcmValue(t, ctx, dump, "0002,0010", p),
			samples: dcmValue(t, ctx, dump, "0028,0002", p), frames: dcmValue(t, ctx, dump, "0028,0008", p)}
		native := p
		switch s.syntax {
		case "=RLELossless":
			native = filepath.Join(work, "dec"+strconv.Itoa(i)+".dcm")
			runTool(t, ctx, "", rle, p, native)
		case "=JPEGLSLossless":
			native = filepath.Join(work, "dec"+strconv.Itoa(i)+".dcm")
			runTool(t, ctx, "", jls, p, native)
		}
		if s.syntax != "=JPEGBaseline" && fileExists(native) {
			dir := filepath.Join(work, "raw"+strconv.Itoa(i))
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			runTool(t, ctx, "", dump, "+W", dir, native)
			if b, err := os.ReadFile(filepath.Join(dir, filepath.Base(native)+".0.raw")); err == nil {
				s.rawPixels = b
			}
		}
		byUID[s.uid] = s
	}

	var key struct {
		Key    struct{ ID string } `json:"key"`
		Secret string              `json:"secret"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.AccessService/CreateKey", `{"holder":"prepared package check"}`), &key); err != nil || key.Secret == "" {
		t.Fatalf("CreateKey: %v", err)
	}
	post(t, hc, "/nopacs.v1.AccessService/SetGrant", `{"keyId":"`+key.Key.ID+`","scope":{"tenant":"`+tenantName+`"},"role":"ROLE_READER"}`)
	// A package's link is made by a key; the calls below carry this one.
	keyed := func(procedure, body string) []byte {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+listen+procedure, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key.Secret)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", procedure, err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %s", procedure, res.StatusCode, b)
		}
		return b
	}

	// What the server says of its packages helps read a failure.
	t.Cleanup(func() {
		for _, l := range strings.Split(child.logText(), "\n") {
			if strings.Contains(l, "packages:") || strings.Contains(l, "package preparation") {
				t.Log(l)
			}
		}
	})
	var lastPackage string
	for _, target := range []struct{ uid, dcmtkName string }{
		{"1.2.840.10008.1.2.1", "=LittleEndianExplicit"},
		{"1.2.840.10008.1.2.4.90", "=JPEG2000LosslessOnly"},
	} {
		t.Run(target.dcmtkName, func(t *testing.T) {
			var made struct {
				Package struct {
					ID      string `json:"id"`
					State   string `json:"state"`
					LeftOut []struct {
						Reference string `json:"reference"`
						Reason    string `json:"reason"`
					} `json:"leftOut"`
				} `json:"package"`
				Parts []struct {
					URL string `json:"url"`
				} `json:"parts"`
			}
			body := keyed("/nopacs.v1.DownloadService/CreatePackage", `{"tenant":"`+tenantName+`","references":[`+strings.Join(refs, ",")+`],"transferSyntax":"`+target.uid+`"}`)
			if err := json.Unmarshal(body, &made); err != nil || len(made.Parts) == 0 {
				t.Fatalf("CreatePackage: %v: %s", err, body)
			}
			lastPackage = made.Package.ID
			if made.Package.State != "PACKAGE_STATE_PREPARING" {
				t.Errorf("a package asked in another transfer syntax is %s when made, not PACKAGE_STATE_PREPARING", made.Package.State)
			}
			var got struct {
				Package struct {
					State      string `json:"state"`
					GoneReason string `json:"goneReason"`
					Files      string `json:"files"`
					LeftOut    []struct {
						Reference string `json:"reference"`
						Reason    string `json:"reason"`
					} `json:"leftOut"`
				} `json:"package"`
			}
			asked := time.Now()
			waitWithin(t, "the package to be ready", 90*time.Second, func() bool {
				got.Package.State = ""
				if err := json.Unmarshal(keyed("/nopacs.v1.DownloadService/GetPackage", `{"tenant":"`+tenantName+`","id":"`+made.Package.ID+`"}`), &got); err != nil {
					t.Fatal(err)
				}
				if got.Package.State == "PACKAGE_STATE_GONE" {
					t.Fatalf("the package ended while it was prepared: %s", got.Package.GoneReason)
				}
				return got.Package.State == "PACKAGE_STATE_READY"
			})
			t.Logf("ready after %s with %s files; left out: %+v", time.Since(asked).Round(time.Millisecond), got.Package.Files, got.Package.LeftOut)
			for _, l := range got.Package.LeftOut {
				if l.Reference == "" || l.Reason == "" {
					t.Errorf("a member left out while prepared names no instance or no reason: %+v", l)
				}
			}

			archive := filepath.Join(work, made.Package.ID+".tar")
			hdr := filepath.Join(work, made.Package.ID+".hdr")
			status := strings.TrimSpace(runTool(t, ctx, "", "curl", "-sS", "-D", hdr, "-o", archive, "-w", "%{http_code}", "http://"+listen+made.Parts[0].URL))
			if status != "200" {
				t.Fatalf("the link answered %s", status)
			}
			headers, _ := os.ReadFile(hdr)
			fi, _ := os.Stat(archive)
			if !regexp.MustCompile(`(?i)content-length: ` + strconv.FormatInt(fi.Size(), 10)).Match(headers) {
				t.Errorf("Content-Length does not say %d:\n%s", fi.Size(), headers)
			}
			dir := filepath.Join(work, made.Package.ID)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			runTool(t, ctx, "", "tar", "-xf", archive, "-C", dir)
			var manifest string
			var members []string
			_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
				switch {
				case err != nil || info.IsDir():
				case filepath.Base(p) == "manifest-sha256.txt":
					manifest = p
				case strings.HasSuffix(p, ".dcm"):
					members = append(members, p)
				}
				return nil
			})
			if manifest == "" {
				t.Fatal("the archive holds no manifest-sha256.txt")
			}
			if out := runTool(t, ctx, filepath.Dir(manifest), "shasum", "-a", "256", "-c", "manifest-sha256.txt"); strings.Contains(out, "FAILED") {
				t.Errorf("shasum -c: %s", out)
			}
			if len(members) == 0 {
				t.Fatal("the archive holds no instance")
			}
			compared := 0
			for _, m := range members {
				uid := dcmValue(t, ctx, dump, "0008,0018", m)
				src, ok := byUID[uid]
				if !ok {
					t.Errorf("%s is no instance that was sent (%s)", m, uid)
					continue
				}
				if ts := dcmValue(t, ctx, dump, "0002,0010", m); ts != target.dcmtkName {
					t.Errorf("%s: transfer syntax %s, asked %s", filepath.Base(m), ts, target.dcmtkName)
				}
				if src.syntax == "=JPEGBaseline" {
					if v := dcmValue(t, ctx, dump, "0028,2110", m); v != "01" {
						t.Errorf("the lossy source's converted copy says Lossy Image Compression %q, not 01", v)
					}
					continue
				}
				if src.rawPixels == nil || src.samples != "1" || (src.frames != "" && src.frames != "1") {
					continue
				}
				raw := filepath.Join(work, "m"+made.Package.ID)
				_ = os.MkdirAll(raw, 0o700)
				runTool(t, ctx, "", dump, "+W", raw, m)
				var pixels []byte
				if target.dcmtkName == "=LittleEndianExplicit" {
					pixels, _ = os.ReadFile(filepath.Join(raw, filepath.Base(m)+".0.raw"))
				} else {
					j2k := filepath.Join(raw, "frame.j2k")
					if err := os.Rename(filepath.Join(raw, filepath.Base(m)+".1.raw"), j2k); err != nil {
						t.Errorf("%s: no codestream: %v", filepath.Base(m), err)
						continue
					}
					runTool(t, ctx, "", opj, "-i", j2k, "-o", filepath.Join(raw, "frame.raw"))
					pixels, _ = os.ReadFile(filepath.Join(raw, "frame.raw"))
				}
				if !bytes.Equal(pixels, src.rawPixels) {
					t.Errorf("%s: the pixels (%d bytes) are not those dcmtk decodes from the archived instance (%d bytes)", filepath.Base(m), len(pixels), len(src.rawPixels))
				}
				compared++
			}
			if compared == 0 {
				t.Error("no member had its pixels compared; the check proved nothing")
			}
			t.Logf("%d members, %d compared with decoded pixels", len(members), compared)
		})
	}

	// Revoked, the converted bytes leave the storage within the loop's next
	// passes; the archived instances stay.
	prepared := filepath.Join(roots, tenantName, "main", "packages", lastPackage)
	if !fileExists(prepared) {
		t.Fatalf("the prepared package has no bytes under %s", prepared)
	}
	keyed("/nopacs.v1.DownloadService/RevokePackage", `{"tenant":"`+tenantName+`","id":"`+lastPackage+`"}`)
	waitWithin(t, "the converted bytes to be removed", 60*time.Second, func() bool { return !fileExists(prepared) })
	if n := countFiles(t, filepath.Join(roots, tenantName, "main", "data")); n != len(originals) {
		t.Errorf("the storage holds %d archived instances after the removal, want %d", n, len(originals))
	}
	var audit struct {
		Entries []struct {
			Method  string            `json:"method"`
			Object  string            `json:"object"`
			Details map[string]string `json:"details"`
		} `json:"entries"`
	}
	_ = json.Unmarshal(post(t, hc, "/nopacs.v1.AuditService/ListAuditEntries", `{"scope":{"tenant":"`+tenantName+`"},"pageSize":500}`), &audit)
	removed := false
	for _, e := range audit.Entries {
		if e.Method == "download.remove_prepared" && e.Object == lastPackage && e.Details["why"] == "revoked" {
			removed = true
		}
	}
	if !removed {
		t.Errorf("no audit entry records the removal of the converted bytes of %s and why (%d entries)", lastPackage, len(audit.Entries))
	}
	if m := regexp.MustCompile(`/packages/[^"\s]*[A-Za-z0-9_-]{43}`).FindString(child.logText()); m != "" {
		t.Errorf("the server's log holds a link's token: %s", m)
	}
}

// countFiles counts the regular files under dir.
func countFiles(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	_ = filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			n++
		}
		return nil
	})
	return n
}
