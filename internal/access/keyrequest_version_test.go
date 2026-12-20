// SPDX-License-Identifier: Apache-2.0

package access_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// keyFileOf writes a key file holding one random key for each version in
// versions, each the same bytes as the line of that version in an earlier
// call with the same lines, and returns it loaded.
func keyFileOf(t *testing.T, lines map[uint32]string, versions ...uint32) *secret.Keys {
	t.Helper()
	var text string
	for _, v := range versions {
		if _, ok := lines[v]; !ok {
			var key [32]byte
			if _, err := rand.Read(key[:]); err != nil {
				t.Fatal(err)
			}
			lines[v] = "nopacs-key-v1 " + strconv.FormatUint(uint64(v), 10) + " " + base64.StdEncoding.EncodeToString(key[:]) + "\n"
		}
		text += lines[v]
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nopacs.key"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return testkit.InstallationKeysAt(t, dir, false)
}

// TestRequestCodeEndsWithItsKeyVersion guards a request left pending over a
// rotation: whoever saw the old key file can tell its code, so once the key
// file is given a new version (a second server reading the new file, as a
// restart does) the status answers no code, and an approval with the code
// first answered is refused, says that the asker asks again, and makes no
// key.
func TestRequestCodeEndsWithItsKeyVersion(t *testing.T) {
	lines := map[uint32]string{}
	before := keyFileOf(t, lines, 1)
	e := newAskEnv(t, func(c *access.Config) { c.Keys = before })
	a, got := e.pending("192.0.2.7:1")
	if r, err := e.master.KeyRequest(e.ctx, got.ID); err != nil || r.CodeVersion != 1 {
		t.Fatalf("the request keeps code version %d (%v), want 1", r.CodeVersion, err)
	}

	after := keyFileOf(t, lines, 1, 2)
	if after.SealVersion() != 2 {
		t.Fatalf("the new key file seals with version %d, want 2", after.SealVersion())
	}
	restarted, err := access.New(access.Config{Store: e.master, Keys: after, Clock: e.clock.Now, NewID: ids("restarted"),
		Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close(context.Background()) })

	facts := askFacts(methodStatus, "192.0.2.7:51000")
	ctx := access.KeylessCall(e.ctx, access.APIKey(a.key(got.ID)), facts)
	st, err := restarted.KeyRequestStatus(ctx, access.APIKey(a.key(got.ID)), facts)
	if err != nil || st.State != master.RequestPending || st.Code != "" {
		t.Fatalf("status under the new key file: %+v, %v; want pending with no code", st, err)
	}

	d, err := restarted.Check(e.ctx, access.LocalOperator("0"), access.OnInstallation(master.RoleAdmin),
		access.Request{Method: "ApproveKeyRequest", RequestID: "req-approve", Local: true})
	if err != nil {
		t.Fatal(err)
	}
	k, err := restarted.ApproveKeyRequest(e.ctx, d, access.RequestApproval{ID: got.ID, Code: got.Code})
	wantErr(t, "approval with the code first answered", err, fault.Precondition, access.MessageCodeKeyGone)
	if k.ID != "" {
		t.Errorf("a refused approval answered the key %s", k.ID)
	}
	if _, err := e.master.Key(e.ctx, got.ID); fault.KindOf(err) != fault.NotFound {
		t.Errorf("the refused approval made a key (%v)", err)
	}
}
