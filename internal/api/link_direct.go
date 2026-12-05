// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/base64"
	"net/http"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// directPresign is how long the storage's own URL a redirected fetch is
// sent to stays valid: a minute, enough for a client to follow the
// redirect, and no longer, since the URL cannot be withdrawn and a key
// revoked after it was signed no longer stops it. A transfer begun within
// it runs to its end: the storage checks the signature when the request
// starts.
const directPresign = time.Minute

// wholeGet reports whether r asks for a whole instance and nothing that
// depends on the server's own validator: a GET with no window, Range,
// If-Range or If-None-Match. Only such a fetch may be redirected to the
// storage, whose ETag and conditions are its own, not the archive's.
func wholeGet(r *http.Request, win window) bool {
	return r.Method == http.MethodGet && !win.given && len(r.Header.Values("Range")) == 0 &&
		len(r.Header.Values("If-Range")) == 0 && len(r.Header.Values("If-None-Match")) == 0
}

// directInstance reports whether the catalog's row of an instance lets its
// fetch go to its storage: archived de-identified, not marked damaged, and
// the whole of its object, so the object's bytes are the instance's.
func directInstance(in tenant.SeriesInstance) bool {
	return !in.Profile.IsZero() && !in.Damaged && in.Offset == 0
}

// directObject reports whether what the stat found lets the fetch go to the
// storage: the object on the instance's own storage, not a replica the
// failover turned to; readable at once, not in a cold tier a recall must
// bring back; of the instance's length; and, when the storage keeps the
// object's SHA-256, the archive's. The stat answers the primary's object
// even when it holds another file than the catalog's (a reception about to
// commit a newer one): the server would then refuse those bytes, and a
// redirect must not hand them on.
func directObject(in tenant.SeriesInstance, info blob.Info, opened checkedread.Opened) bool {
	return !opened.Replica && info.State == blob.Online && info.Size == in.Length &&
		(!info.HasSHA256 || tenant.SHA256(info.SHA256) == in.ArchivedSHA256)
}

// redirectDirect answers a link's fetch with a redirect to the instance's
// storage when the tenant allows it (download.direct) and the instance may
// go that way: archived de-identified, not marked damaged, the whole of
// its object, on its own storage that serves it now (not a replica the
// failover turned to) and that can sign a URL of its own (blob.Presigner).
// It reports whether it answered; false, with no error, leaves the fetch to
// be served through the server as every other. Every check of the fetch
// has run before it: the link, its key and grant, the masked key's
// refusal, the instance's lookup and the damaged-copy refusal.
func (c *core) redirectDirect(ctx context.Context, w http.ResponseWriter, d access.Decision, st tenant.Store,
	stores *checkedread.Stores, in tenant.SeriesInstance, obj checkedread.Object, details map[string]string) (bool, error) {
	on, err := c.values().OnTenant(st).DownloadDirect(ctx)
	if err != nil || !on || !directInstance(in) {
		return false, err
	}
	// The object's digest is the instance's when the instance is the whole
	// object, so the stat compares it whenever the storage keeps one.
	whole := obj
	whole.SHA256 = in.ArchivedSHA256
	info, opened, err := stores.Stat(ctx, whole)
	if err != nil || !directObject(in, info, opened) {
		// The fetch is served through the server, whose read turns to a
		// replica, waits for a recall or answers the loss as a download
		// does.
		return false, nil //nolint:nilerr // A storage that cannot stat is the served path's to answer.
	}
	store, err := stores.Get(ctx, opened.Storage)
	if err != nil {
		return false, nil //nolint:nilerr // As above: the served path answers it.
	}
	signer, ok := store.(blob.Presigner)
	if !ok {
		return false, nil
	}
	target, err := signer.PresignGet(ctx, in.Key, directPresign)
	if err != nil {
		return false, err
	}
	h := w.Header()
	h.Set("Location", target)
	h.Set("ETag", strongTag(in.ArchivedSHA256.String()))
	// The archive's own SHA-256 of the bytes the storage will send (RFC 9530
	// 2), for the client to check, since the server no longer sees them.
	h.Set("Repr-Digest", "sha-256=:"+base64.StdEncoding.EncodeToString(in.ArchivedSHA256[:])+":")
	setLinkCaching(h, true)
	// 307 keeps the method (RFC 9110 15.4.8): a client follows it with the
	// same GET.
	w.WriteHeader(http.StatusTemporaryRedirect)
	c.record(d, st, master.OutcomeDone, "", access.Facts{Details: withDetails(details, map[string]string{
		detailDirect: "true", detailServedBy: opened.Storage, detailBytes: "0",
	})})
	return true, nil
}
