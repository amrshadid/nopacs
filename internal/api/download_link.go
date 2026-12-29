// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/pack"
	"github.com/amrshadid/nopacs/internal/packaging"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// PackagePattern is the route of a download package's link: the tenant, the
// link's token and the number of the part, from 1. It is also what the
// request's audit entry and log line name as the method: never the path,
// which holds the token (RFC 6750 2.3 advises against a token in a query; a
// path is kept out of every log by the server for the same reason).
const PackagePattern = "GET /packages/{tenant}/{token}/{part}"

// retryPreparing is how long a client is told to wait before it asks again
// for a package whose bytes are still being written (RFC 9110 10.2.3).
const retryPreparing = 5 * time.Second

// PackageNeed is the requirement and the audit facts of a request to
// PackagePattern: reader on the tenant the path names, as for the download
// of one instance, since the link acts for the key that made the package.
// The facts say whether the request carries a Range header and the part
// asked for as the path gave it, never the token.
func PackageNeed(r *http.Request) (access.Requirement, access.Request) {
	details := map[string]string{
		detailRanged: strconv.FormatBool(r.Header.Get("Range") != ""),
		detailPart:   presentValue,
	}
	if n, ok := partNumber(r.PathValue("part")); ok {
		details[detailPart] = strconv.Itoa(n)
	}
	return onTenantNamed(r.PathValue("tenant"), master.RoleReader), access.Request{Details: details}
}

// partNumber reads a part's number from its path segment: digits only, no
// sign and no leading zero, so a part has one spelling.
func partNumber(s string) (int, bool) {
	if s == "" || len(s) > 6 || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 1
}

// PackageToken is the Token of PackagePattern's route: it finds the package
// whose token is the path's, on every request, in the tenant's database,
// and returns the credential of the key that made it (access.ForKey), so a
// revoked or expired link, or a key that lost its grant, is judged at this
// request and never remembered. A token that names nothing is not found.
// The token is hashed here and is never kept, logged or put into an error.
func (h Handlers) PackageToken(ctx context.Context, r *http.Request) (access.Credential, bool, error) {
	st, err := h.c.reg.DataReader(r.PathValue("tenant"))
	if err != nil {
		if fault.KindOf(err) == fault.NotFound {
			return access.Credential{}, false, nil
		}
		return access.Credential{}, false, err
	}
	pk, ok := st.(tenant.Packages)
	if !ok {
		return access.Credential{}, false, fault.New(fault.Internal, "api: the tenant's store keeps no download packages")
	}
	tok := r.PathValue("token")
	if !PackageLinkShaped(tok) {
		return access.Credential{}, false, nil
	}
	p, err := pk.PackageByToken(ctx, tokenHash(tok))
	switch {
	case fault.KindOf(err) == fault.NotFound:
		return access.Credential{}, false, nil
	case err != nil:
		return access.Credential{}, false, err
	}
	return access.ForKey(p.OwnerKey), true, nil
}

// PackageLink serves PackagePattern, once the server's check has allowed
// the request: one part of a package as a tar or ZIP whose every byte is
// fixed, so a Range request resumes where a break left off, with a strong
// ETag, and the package's state judged at this request. Its errors before
// the answer starts are returned for the server to write; a package that is
// no longer served is answered here, with its reason and no identifier.
func (h Handlers) PackageLink(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
	return h.c.packageLink(ctx, w, r)
}

// packageLink is PackageLink.
func (c *core) packageLink(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
	d, err := c.decision(ctx, PackagePattern)
	if err != nil {
		return err
	}
	_, facts := PackageNeed(r)
	details := facts.Details
	name := r.PathValue("tenant")
	p, st, err := c.inTenant(readingOnly(ctx), d, name, details)
	if err != nil {
		return err
	}
	now := c.now()
	pk, err := p.PackageByToken(ctx, tokenHash(r.PathValue("token")))
	if err == nil && pk.OwnerKey != d.Principal().KeyID() {
		err = tenant.PackageNotFound()
	}
	if err != nil {
		if fault.KindOf(err) == fault.NotFound {
			// The package was removed between the lookup that found it and
			// this one: as a link that names nothing.
			return c.failIn(d, st, fault.New(fault.NotFound, "not found"))
		}
		return c.failIn(d, st, err)
	}
	details[detailPackage] = pk.ID
	// What this request would send ends here for a package that no longer
	// serves: the answer says why in words and carries nothing of the data,
	// never a status that a cache or a client keeps as a body.
	if reason, status := packageEnded(pk, now); status != 0 {
		return c.answerEnded(w, d, st, details, pk, status, reason)
	}
	part, ok := partNumber(r.PathValue("part"))
	if !ok || part > pk.Parts {
		return c.failIn(d, st, fault.New(fault.NotFound, "not found"))
	}
	release, err := c.reads.Take(ownerOf(d))
	if err != nil {
		return c.failIn(d, st, err)
	}
	defer release()
	stores := c.newReadStores(p, name)
	defer stores.Close()
	src := &packageSource{c: c, d: d, p: p, st: st, stores: stores, name: name, pk: pk}
	if pk.Masked {
		// A masked key's part is judged again as it is laid out
		// (judgeMasked), under the setting and the header bound as they
		// are now, which are part of the layout's key: a layout judged
		// under others is not reused.
		if src.heads, err = c.values().OnTenant(st).DefaceMaskedPictures(ctx); err != nil {
			return c.failIn(d, st, err)
		}
		limit, err := c.values().HeaderLimit(ctx)
		if err != nil {
			return c.failIn(d, st, err)
		}
		src.bound = headerBoundOf(limit)
	}
	key := layoutKey{id: pk.ID, part: part, etag: pk.ETag, heads: src.heads, bound: src.bound}
	cont, err := c.layouts.get(key, func() (*pack.Container, error) { return src.layout(ctx, part) })
	if err != nil {
		return c.failIn(d, st, err)
	}
	// What ends this transfer is judged while it runs, not only before it
	// starts: a key or grant that no longer reads, and a package that is
	// revoked, ended or past its expiry, cut the connection as a revoked key
	// does. Only a definite end cuts it: a lookup that fails for another
	// reason (a database briefly unreachable) is asked again at the next
	// check, so a passing fault never ends a transfer the link still allows.
	ctx, stop := c.watchKey(ctx, d, func(ctx context.Context) error {
		cur, err := p.Package(ctx, pk.ID)
		if f := c.seams.packageLookupFails; f != nil {
			if ferr := f(); ferr != nil {
				err = ferr
			}
		}
		if err != nil {
			if fault.KindOf(err) == fault.NotFound {
				return errPackageEnded{"this package is gone"}
			}
			return nil
		}
		if reason, status := packageEnded(cur, c.now()); status != 0 {
			return errPackageEnded{reason}
		}
		return nil
	})
	defer stop()
	ctx = context.WithValue(ctx, packageSourceKey{}, src)
	rd := cont.NewReader(ctx)
	defer func() { _ = rd.Close() }() // Only read from.

	hd := w.Header()
	ctype, ext := "application/x-tar", ".tar"
	if pk.Format == tenant.PackageZip {
		ctype, ext = "application/zip", ".zip"
	}
	hd.Set("Content-Type", ctype)
	hd.Set("Content-Disposition", `attachment; filename="`+pk.ID+"-part-"+strconv.Itoa(part)+ext+`"`)
	hd.Set("ETag", packaging.PartTag(pk.ETag, part))
	hd.Set("Cache-Control", "private, no-store")
	hd.Set("Referrer-Policy", "no-referrer")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Accept-Ranges", "bytes")
	cw := &countingWriter{ResponseWriter: w, rc: http.NewResponseController(w)}
	http.ServeContent(cw, onePackageRange(r.WithContext(ctx)), "", pk.FixedTime, rd)

	sent := func() access.Facts {
		return access.Facts{Details: withDetails(details, map[string]string{
			detailBytes: strconv.FormatInt(cw.n, 10),
			detailPart:  strconv.Itoa(part),
		})}
	}
	// A transfer cut because its package ended is recorded with that end
	// (revoked, expired, gone), not with the canceled read it caused; one
	// cut because the key or grant no longer reads was recorded by Confirm.
	if refusal, refused := refusedWhileOpen(ctx); refused {
		var ended errPackageEnded
		if errors.As(refusal, &ended) {
			c.record(d, st, master.OutcomeFailed, ended.reason, sent())
		}
		if cw.n > 0 || cw.status != 0 {
			abortAnswer(r, refusal, fault.Message(refusal))
		}
		return refusal
	}
	// Whatever ServeContent could not say (a member that could not be read,
	// bytes that did not match, a client that went away) is told here.
	if rerr := src.failure(); rerr != nil {
		c.record(d, st, master.OutcomeFailed, fault.Message(rerr), sent())
		if cw.n > 0 || cw.status != 0 {
			abortAnswer(r, rerr, fault.Message(rerr))
		}
		return rerr
	}
	if cw.err != nil || ctx.Err() != nil {
		c.record(d, st, master.OutcomeFailed, "the download ended before its last byte: the client went away or stalled, or the server stopped", sent())
		return nil
	}
	c.record(d, st, master.OutcomeDone, "", sent())
	return nil
}

// errPackageEnded ends a transfer whose package stopped being served while
// it ran, with the reason in words, which the transfer's audit entry
// records.
type errPackageEnded struct{ reason string }

// Error returns the reason.
func (e errPackageEnded) Error() string { return e.reason }

// packageEnded says whether pk is no longer served at now, and why: the
// status of the answer (410, or 503 for a package still being written) and
// the reason in words. Zero status means the package is served.
func packageEnded(pk tenant.Package, now time.Time) (reason string, status int) {
	switch {
	case !pk.Revoked.IsZero():
		return "this link was revoked", http.StatusGone
	case pk.State == tenant.PackageGone:
		return "this package is gone: " + pk.GoneReason, http.StatusGone
	case !now.Before(pk.Expires):
		return "this link expired", http.StatusGone
	case pk.State == tenant.PackagePreparing:
		return "this package is being prepared; ask again shortly", http.StatusServiceUnavailable
	}
	return "", 0
}

// answerEnded answers a request for a package that is not served (RFC 9110
// 15.5.11: 410 Gone is for a resource that is intentionally not coming back;
// 15.6.4: 503 with Retry-After while the package is prepared) and records
// it as failed, with the package's id and nothing of its content.
func (c *core) answerEnded(w http.ResponseWriter, d access.Decision, st tenant.Store, details map[string]string, pk tenant.Package, status int, reason string) error {
	hd := w.Header()
	hd.Set("Content-Type", "text/plain; charset=utf-8")
	hd.Set("Cache-Control", "private, no-store")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Referrer-Policy", "no-referrer")
	if status == http.StatusServiceUnavailable {
		hd.Set("Retry-After", strconv.FormatInt(int64(retryPreparing/time.Second), 10))
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, reason+"\n") //nolint:gosec // G705: plain text with nosniff; the reason is one of the port's fixed words.
	c.record(d, st, master.OutcomeFailed, reason, access.Facts{Details: withDetails(details, map[string]string{detailPackage: pk.ID})})
	return nil
}

// countingWriter counts the body bytes written and remembers the status and
// the first write error, and gives every write a deadline: a client that
// reads nothing for StallTimeout is let go (a Range request can wait as long
// as it likes between requests, never within one).
type countingWriter struct {
	http.ResponseWriter
	rc     *http.ResponseController
	n      int64
	status int
	err    error
}

// WriteHeader remembers the status.
func (w *countingWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

// Write counts what was written.
func (w *countingWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	_ = w.rc.SetWriteDeadline(time.Now().Add(StallTimeout))
	n, err := w.ResponseWriter.Write(b)
	w.n += int64(n)
	if err != nil && w.err == nil {
		w.err = err
	}
	return n, err
}

// Unwrap lets http.ResponseController reach the connection.
func (w *countingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// packageSource reads the members of one part of a package from the
// tenant's storages.
type packageSource struct {
	c      *core
	d      access.Decision
	p      tenant.Pipeline
	st     tenant.Store
	stores *checkedread.Stores
	name   string
	pk     tenant.Package
	// heads is the tenant's deface.masked-pictures and bound the bound of a
	// header read (headerBoundOf) as the request began, for a masked key's
	// package (judgeMasked); false and 0 for another.
	heads bool
	bound int64

	mu    sync.Mutex
	err   error
	paths map[string]label.Path
	held  map[string]tenant.SeriesInstance
}

// failure returns the first error a read of a member met, or nil.
func (s *packageSource) failure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// fail remembers the first error and returns it.
func (s *packageSource) fail(err error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err == nil {
		s.err = err
	}
	return err
}

// packageSourceKey is the context value that carries a request's source to
// the members of a layout shared between requests: a member's Open is made
// once with the layout, and reads through the source of the request that
// reads it, so one request's storages, decision and failure never reach
// another's.
type packageSourceKey struct{}

// layout lays out part (from 1) of the package: every member of it, in
// order, each opening its bytes from the storage of the request that reads
// it. A part holds at most tenant.MaxPartMembers members. A masked key's
// part is refused when a member's pixels are no longer known clean
// (judgeMasked), so a layout kept is one judged.
func (s *packageSource) layout(ctx context.Context, part int) (*pack.Container, error) {
	if f := s.c.seams.layoutBuilt; f != nil {
		f()
	}
	var rows []tenant.PackageMember
	for cursor := ""; ; {
		page, next, err := s.p.PackageMembers(ctx, s.pk.ID, part-1, master.Page{Cursor: cursor, Limit: master.MaxPageLimit})
		if err != nil {
			return nil, err
		}
		rows = append(rows, page...)
		if next == "" {
			break
		}
		cursor = next
	}
	if len(rows) == 0 {
		return nil, fault.New(fault.NotFound, "not found")
	}
	if err := s.judgeMasked(ctx, rows); err != nil {
		return nil, err
	}
	payload := make([]pack.Member, len(rows))
	for i, m := range rows {
		payload[i] = pack.Member{Path: m.Path, Size: m.Size, SHA256: m.SHA256, CRC32: m.CRC32.Sum, HasCRC32: m.CRC32.Known,
			Open: func(ctx context.Context, offset, length int64) (io.ReadCloser, error) {
				src, ok := ctx.Value(packageSourceKey{}).(*packageSource)
				if !ok {
					return nil, fault.New(fault.Internal, "api: a package member was opened without its request")
				}
				rc, err := src.open(ctx, m, offset, length)
				if err != nil {
					return nil, src.fail(err)
				}
				return rc, nil
			}}
	}
	// The files the archive writes itself were made when its bytes were fixed
	// and are read as they were kept, never made again.
	files, err := s.p.PackageFiles(ctx, s.pk.ID, part-1)
	if err != nil {
		return nil, err
	}
	shape := packaging.Shape{ID: s.pk.ID, Format: s.pk.Format, Layout: s.pk.Layout, Metadata: s.pk.Metadata, PartBytes: s.pk.PartBytes, FixedTime: s.pk.FixedTime, SafePathVersion: s.pk.SafePathVersion}
	cont, err := shape.Container(payload, part, s.pk.Parts, packaging.ExtraMembers(files, part-1))
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "api: a package's part cannot be laid out")
	}
	return cont, nil
}

// onePackageRange returns r without its Range header when it names more than
// one range: a server may ignore Range (RFC 9110 14.2) and answer the whole
// part, and a resumed download asks one range. Each range of a multi-range
// request would reopen a member in the storage, so a few hundred tiny ranges
// in one request would cost the storage far more than the request's bytes
// (OWASP API4:2023).
func onePackageRange(r *http.Request) *http.Request {
	if strings.Contains(r.Header.Get("Range"), ",") {
		r = r.Clone(r.Context())
		r.Header.Del("Range")
	}
	return r
}

// instance returns the instance of a member as the catalog holds it now,
// once for the request, and refuses one that is no longer what the package
// recorded: the package ends whole when that happens, so a mismatch here
// is the moment before the sweep of that change.
func (s *packageSource) instance(ctx context.Context, m tenant.PackageMember) (tenant.SeriesInstance, label.Path, error) {
	s.mu.Lock()
	path, known := s.paths[m.SOPInstanceUID]
	in, held := s.held[m.SOPInstanceUID]
	s.mu.Unlock()
	if !known {
		got, err := s.p.InstanceSeriesPaths(ctx, []string{m.SOPInstanceUID})
		if err != nil {
			return in, path, err
		}
		if path, known = got[m.SOPInstanceUID]; !known {
			return in, path, fault.New(fault.DataLoss, "an instance of the package is no longer in the catalog")
		}
		s.mu.Lock()
		if s.paths == nil {
			s.paths = map[string]label.Path{}
		}
		s.paths[m.SOPInstanceUID] = path
		s.mu.Unlock()
	}
	if !held {
		var err error
		if in, err = s.p.HeldInstance(ctx, path, m.SOPInstanceUID); err != nil {
			return in, path, instanceFailure(err, path)
		}
		if in.ArchivedSHA256 != m.SHA256 || in.Length != m.Size {
			return in, path, fault.New(fault.DataLoss, "an instance of the package is no longer as it was archived")
		}
		if err := refuseAsReceived(s.d, in); err != nil {
			return in, path, err
		}
		s.mu.Lock()
		if s.held == nil {
			s.held = map[string]tenant.SeriesInstance{}
		}
		s.held[m.SOPInstanceUID] = in
		s.mu.Unlock()
	}
	return in, path, nil
}

// open reads length bytes of a member from offset, from the storage that
// serves the instance. A read of the whole member is checked against its
// SHA-256 as it is sent (the reader opens a member entered in order whole);
// a range that starts inside a member is checked for its length only, and
// the client checks what it assembles against the manifest.
func (s *packageSource) open(ctx context.Context, m tenant.PackageMember, offset, length int64) (io.ReadCloser, error) {
	if s.pk.TransferSyntax != "" {
		return s.openPrepared(ctx, m, offset, length)
	}
	in, path, err := s.instance(ctx, m)
	if err != nil {
		return nil, err
	}
	obj := checkedread.InstanceObject(in, "", path)
	opened, err := s.stores.Open(ctx, obj, in.Offset+offset, length)
	if err != nil {
		return nil, instanceFailure(err, path)
	}
	rc := &checkedBody{src: s, ctx: ctx, opened: opened, want: length, path: path}
	if offset == 0 && length == m.Size {
		rc.sum, rc.hash = m.SHA256, sha256.New()
	}
	return rc, nil
}

// checkedBody is a member's bytes as the storage gives them, held to the
// length asked for and, for a whole member, to its SHA-256, so bytes other
// than the archived ones end the answer instead of reaching the client as a
// whole member.
type checkedBody struct {
	src    *packageSource
	ctx    context.Context
	opened checkedread.Opened
	path   label.Path
	want   int64
	got    int64
	// prepared says the bytes are a package's own converted copy, not an
	// archived instance: a mismatch is not recorded as damage of the catalog.
	prepared bool
	hash     interface {
		io.Writer
		Sum([]byte) []byte
	}
	sum tenant.SHA256
}

// Read passes the storage's bytes and judges them at the end.
func (b *checkedBody) Read(p []byte) (int, error) {
	if f := b.src.c.seams.packageRead; f != nil {
		f(b.ctx)
	}
	n, err := b.opened.Body.Read(p)
	if b.hash != nil {
		_, _ = b.hash.Write(p[:n])
	}
	b.got += int64(n)
	switch {
	case b.got > b.want:
		err = checkedread.ErrLong
	case errors.Is(err, io.EOF) && b.got < b.want:
		err = checkedread.ErrShort
	case (err == nil || errors.Is(err, io.EOF)) && b.got == b.want && b.hash != nil:
		// The pack reader asks for exactly the bytes a member holds and
		// closes the stream at the last one, never reading on to the end of
		// the stream, so the bytes are judged when the last arrives.
		if string(b.hash.Sum(nil)) != string(b.sum[:]) {
			// The last bytes are not passed on: a member whose bytes are not
			// the archived ones never ends as if it were whole.
			n, err = 0, checkedread.ErrChecksum
		}
		b.hash = nil
	}
	if err != nil && !errors.Is(err, io.EOF) {
		s := b.src
		if b.prepared {
			err = s.fail(preparedFailure(err))
		} else {
			s.c.mismatched(context.Background(), func(ctx context.Context, e error) error { return s.stores.Mismatch(ctx, b.opened, e) }, err)
			err = s.fail(instanceFailure(err, b.path))
		}
	}
	return n, err
}

// Close closes the storage's stream.
func (b *checkedBody) Close() error { return b.opened.Body.Close() }

// PackageLinkShaped reports whether s has the exact form of the token of a
// package's link, judged on its characters alone, so a value that cannot be
// one is answered as not found without a read of the database: the prefix
// and the secret, or the secret alone, as the links made before the prefix
// are, which work until they end.
func PackageLinkShaped(s string) bool {
	return secret.LinkSecretShaped(strings.TrimPrefix(s, secret.PackageLinkPrefix))
}
