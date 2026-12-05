// SPDX-License-Identifier: Apache-2.0

package s3

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// fetchURL GETs u with no credential of its own, as a browser following a
// redirect does, and returns the status and the body.
func fetchURL(t *testing.T, u string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, b
}

// TestPresignGetSignsInTheQuery guards the form of a presigned GET: Signature
// Version 4 in the query, for the bucket and the object under the store's
// prefix, valid for the time asked and signing the host alone, so a client
// that sends no header of its own fetches it; and the bounds of its life.
func TestPresignGetSignsInTheQuery(t *testing.T) {
	f := newFakeS3(t)
	cfg := f.config()
	cfg.Prefix = "pre/"
	cfg.StaleUploadAge = -1
	s := openAt(t, cfg)
	ctx := context.Background()
	if _, err := s.Put(ctx, "data/s/e/c/1.2.3.dcm", bytes.NewReader([]byte("DICM bytes"))); err != nil {
		t.Fatal(err)
	}
	got, err := s.PresignGet(ctx, "data/s/e/c/1.2.3.dcm", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, f.URL+"/") || u.Path != "/"+fakeBucket+"/pre/data/s/e/c/1.2.3.dcm" {
		t.Errorf("URL %s: want the fake's endpoint, the bucket and the prefixed key", got)
	}
	q := u.Query()
	for k, want := range map[string]string{"X-Amz-Algorithm": "AWS4-HMAC-SHA256", "X-Amz-Expires": "60", "X-Amz-SignedHeaders": "host"} {
		if q.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, q.Get(k), want)
		}
	}
	if len(q.Get("X-Amz-Signature")) != 64 || !strings.HasPrefix(q.Get("X-Amz-Credential"), fakeKey+"/") {
		t.Errorf("signature %q, credential %q: want a SHA-256 signature by the store's key", q.Get("X-Amz-Signature"), q.Get("X-Amz-Credential"))
	}
	if strings.Contains(got, fakeSecret) {
		t.Error("the URL holds the secret access key")
	}
	if status, body := fetchURL(t, got); status != http.StatusOK || string(body) != "DICM bytes" {
		t.Errorf("fetch: %d %q", status, body)
	}
	for _, ttl := range []time.Duration{0, -time.Second, MaxPresign + time.Second} {
		if _, err := s.PresignGet(ctx, "data/x.dcm", ttl); fault.KindOf(err) != fault.Invalid {
			t.Errorf("ttl %v: err = %v, want Invalid", ttl, err)
		}
	}
	if _, err := s.PresignGet(ctx, "../x", time.Minute); err == nil {
		t.Error("a key that is not one was signed")
	}
}

// TestPresignGetAgainstServer guards that a real S3 server serves the
// object's bytes to a presigned GET sent with no credential, and refuses
// one whose signature was altered.
func TestPresignGetAgainstServer(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	want := bytes.Repeat([]byte("presigned "), 1000)
	if _, err := s.Put(ctx, "data/presign.dcm", bytes.NewReader(want)); err != nil {
		t.Fatal(err)
	}
	got, err := s.PresignGet(ctx, "data/presign.dcm", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if status, body := fetchURL(t, got); status != http.StatusOK || !bytes.Equal(body, want) {
		t.Fatalf("fetch: %d, %d bytes; want 200 and the %d bytes put", status, len(body), len(want))
	}
	u, _ := url.Parse(got)
	q := u.Query()
	// Another hex digit, so the signature stays well formed and is refused
	// for not matching: flipping a bit of "a" or "f" made a character that
	// is not hex, which a server may refuse as malformed (400) instead.
	sig := []byte(q.Get("X-Amz-Signature"))
	if sig[0] == '0' {
		sig[0] = '1'
	} else {
		sig[0] = '0'
	}
	q.Set("X-Amz-Signature", string(sig))
	u.RawQuery = q.Encode()
	if status, _ := fetchURL(t, u.String()); status != http.StatusForbidden {
		t.Errorf("an altered signature: status %d, want 403", status)
	}
}
