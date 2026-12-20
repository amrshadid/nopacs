// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/server"
)

// gzipped returns b compressed with gzip (RFC 1952).
func gzipped(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// enveloped returns msg in the envelope of gRPC and gRPC-Web: a flag byte,
// 1 when msg is compressed, and its length in four bytes.
func enveloped(msg []byte, compressed bool) []byte {
	b := make([]byte, 5, 5+len(msg))
	if compressed {
		b[0] = 1
	}
	binary.BigEndian.PutUint32(b[1:], uint32(len(msg))) //nolint:gosec // G115: a body of a few KiB.
	return append(b, msg...)
}

// sendRaw sends a request of method to path with query, the headers h and
// body over c, and returns the answer's status, its headers and trailers but
// those that differ on every answer (Date, the request id), and its body.
func (e *env) sendRaw(c *http.Client, method, path, query string, h http.Header, body []byte) (int, http.Header, string) {
	e.t.Helper()
	u := e.netURL + path
	if query != "" {
		u += "?" + query
	}
	req, err := http.NewRequestWithContext(e.ctx, method, u, bytes.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	for name, v := range h {
		req.Header[name] = v
	}
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	out := res.Header.Clone()
	for name, v := range res.Trailer {
		out["Trailer-"+name] = v
	}
	out.Del("Date")
	out.Del(server.RequestIDHeader)
	return res.StatusCode, out, string(b)
}

// TestKeylessCompressedBodyIsRefusedUnread guards that while key requests
// are on, a keyless call that names any compression of its body, in each
// wire form the RPC library reads (Connect's unary JSON and binary forms
// with Content-Encoding, its streaming header Connect-Content-Encoding, a
// GET's compression parameter, gRPC and gRPC-Web with Grpc-Encoding), is
// answered the very bytes a call of any other method without a key gets in
// that form, its handler never runs and its body is never decoded: a gzip
// body of a few KiB that decodes to a megabyte would otherwise be decoded
// before anything judged the call. Each is recorded as a failed call.
func TestKeylessCompressedBodyIsRefusedUnread(t *testing.T) {
	// A limit of failed calls no run of this test reaches: every call here
	// is answered as a call without a key, and is counted as one.
	e, k := keylessEnv(t, "lab", 1000)
	huge := []byte(`{"holder":"` + strings.Repeat("a", 1<<20) + `"}`)
	zipped := gzipped(t, huge)
	if len(zipped) >= server.KeylessBodyBytes {
		t.Fatalf("the compressed body is %d bytes, not within the keyless bound it must slip under", len(zipped))
	}
	// hdr is the header of a body of the content type ctype, compressed as
	// the header named name says.
	hdr := func(ctype, name string, values ...string) http.Header {
		return http.Header{"Content-Type": {ctype}, name: values}
	}
	getQuery := url.Values{"connect": {"v1"}, "encoding": {"json"}, "base64": {"1"}, "compression": {"gzip"},
		"message": {base64.RawURLEncoding.EncodeToString(zipped)}}.Encode()
	forms := []struct {
		name   string
		h2     bool
		method string
		query  string
		h      http.Header
		body   []byte
	}{
		{"Connect JSON, Content-Encoding gzip", false, http.MethodPost, "", hdr("application/json", "Content-Encoding", "gzip"), zipped},
		{"Connect binary, Content-Encoding gzip", false, http.MethodPost, "", hdr("application/proto", "Content-Encoding", "gzip"), zipped},
		{"Connect JSON, a second Content-Encoding gzip", false, http.MethodPost, "", hdr("application/json", "Content-Encoding", "identity", "gzip"), zipped},
		{"Connect JSON, Connect-Content-Encoding gzip", false, http.MethodPost, "", hdr("application/json", "Connect-Content-Encoding", "gzip"), zipped},
		{"Connect GET, compression gzip", false, http.MethodGet, getQuery, http.Header{}, nil},
		{"gRPC, Grpc-Encoding gzip", true, http.MethodPost, "", hdr("application/grpc", "Grpc-Encoding", "gzip"), enveloped(zipped, true)},
		{"gRPC-Web, Grpc-Encoding gzip", false, http.MethodPost, "", hdr("application/grpc-web+proto", "Grpc-Encoding", "gzip"), enveloped(zipped, true)},
	}
	for _, f := range forms {
		c := e.tlsClient(f.h2)
		wantCode, wantHeader, wantBody := e.sendRaw(c, f.method, whoAmIPath, f.query, f.h, f.body)
		if wantCode != http.StatusUnauthorized && wantCode != http.StatusOK {
			t.Fatalf("%s: WhoAmI without a key answered %d", f.name, wantCode)
		}
		for _, p := range []string{server.AccessServiceRequestKeyProcedure, server.AccessServiceKeyRequestStatusProcedure} {
			code, header, body := e.sendRaw(c, f.method, p, f.query, f.h, f.body)
			if code != wantCode || body != wantBody {
				t.Errorf("%s, %s: %d %q; want %d %q", f.name, p, code, body, wantCode, wantBody)
			}
			for name := range wantHeader {
				if strings.Join(header.Values(name), ",") != strings.Join(wantHeader.Values(name), ",") {
					t.Errorf("%s, %s: header %s is %q, want %q", f.name, p, name, header.Values(name), wantHeader.Values(name))
				}
			}
			for name := range header {
				if _, ok := wantHeader[name]; !ok {
					t.Errorf("%s, %s: header %s %q, which the answer to a call without a key does not carry", f.name, p, name, header.Values(name))
				}
			}
		}
	}
	if n := k.runs.Load(); n != 0 {
		t.Errorf("the keyless handlers ran %d times for compressed bodies; want none", n)
	}
	got := withReason(e.entries(master.OutcomeFailed), "a keyless call's body may not be compressed")
	if want := 2 * len(forms); len(got) != want {
		t.Errorf("%d entries of compressed keyless calls; want %d", len(got), want)
	}
}

// TestKeylessIdentityEncodingIsServed guards that a keyless call naming the
// identity encoding, which is no compression, is served as one naming none.
func TestKeylessIdentityEncodingIsServed(t *testing.T) {
	e, k := keylessEnv(t, "lab", 0)
	c := e.tlsClient(false)
	h := http.Header{"Content-Type": {"application/json"}, "Content-Encoding": {"identity"}}
	if code, _, body := e.sendRaw(c, http.MethodPost, server.AccessServiceRequestKeyProcedure, "", h, []byte("{}")); code != http.StatusOK {
		t.Fatalf("RequestKey with Content-Encoding identity: %d %s", code, body)
	}
	if n := k.runs.Load(); n != 1 {
		t.Fatalf("the handler ran %d times; want 1", n)
	}
}
