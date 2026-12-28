// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// DICOMwebPattern is the route of a tenant's DICOMweb services, QIDO-RS
// (PS3.18 10.6) and WADO-RS (PS3.18 10.4), as an http.ServeMux pattern:
// one route for the subtree, whose handler reads the resource from the
// rest of the path (package dicomweb). It is also what the audit entry and
// the log line name as the method, never the request's path, which holds
// UIDs.
const DICOMwebPattern = "GET /tenants/{tenant}/dicom-web/{rest...}"

// The details of a DICOMweb request's audit entry.
const (
	// detailResource is the shape of the resource asked for, its UIDs
	// replaced by what each is (dicomweb.ShapeOf).
	detailResource = "resource"
	// detailKeys are the keywords of the attributes a search matched,
	// never their values.
	detailKeys = "keys"
	// detailResults counts the results a search answered, or the
	// instances, frames or bulk values a retrieve sent.
	detailResults = "results"
	// detailTranscodedTo lists the transfer syntaxes the instances of an
	// answer were converted into, with how many.
	detailTranscodedTo = "transcoded_to"
)

// The messages of what a DICOMweb request finds missing.
const (
	messageNoStudy         = "the tenant holds no such study"
	messageNoSeries        = "the tenant holds no such series"
	messageNoWebInstance   = "the tenant holds no such instance"
	messageServedMediaType = "the archive holds none of the instances in a form the request accepts"
)

// DICOMwebNeed is the requirement and the audit facts of a request to
// DICOMwebPattern, read from the path values the server sets before the
// check: reader on the tenant the path names (on the installation for a
// malformed name, as for every method), with the resource's shape in the
// details. It reads nothing else of the request, so a refusal says
// nothing of what the tenant holds.
func DICOMwebNeed(r *http.Request) (access.Requirement, access.Request) {
	return onTenantNamed(r.PathValue("tenant"), master.RoleReader),
		access.Request{Details: markDownload(map[string]string{detailResource: dicomweb.ShapeOf(r.PathValue("rest"))}, r.Header)}
}

// DICOMweb serves DICOMwebPattern once the server's check has allowed the
// request and every value of its path has passed the server's rule of a
// segment: a search answered from the catalog with real paging and from
// the series' metadata files for the page returned; a retrieve of
// instances as they are stored, each checked against its SHA-256 as it is
// sent; their metadata from the metadata files; frames and bulk values by
// ranged reads of the stored file, or decoded when the request accepts
// only that; rendered pictures and thumbnails drawn from those frames. Its
// errors before the answer starts are
// returned for the server to write, as for every route; a refusal of the
// protocol (400, 406, 413) is written here with its message.
func (h Handlers) DICOMweb(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
	return h.c.dicomweb(ctx, w, r)
}

// webRequest is one request to a tenant's DICOMweb services, once its
// tenant is in hand.
type webRequest struct {
	c      *core
	d      access.Decision
	st     tenant.Store
	p      tenant.Pipeline
	w      http.ResponseWriter
	r      *http.Request
	res    dicomweb.Resource
	tenant string
	// baseURL is the tenant's DICOMweb root, set once baseKnown (base).
	baseURL   string
	baseKnown bool
	// details are the audit details of the check, which every entry of
	// the request carries.
	details map[string]string
	// object is the path of labels the request reached, once known.
	object string
	// release ends the open read the request holds, nil before it holds
	// one (holdRead).
	release func()
	// stores opens the storages the request reads, each once, and names
	// those that served (a replica's when a primary could not).
	stores *checkedread.Stores
	// transcoded counts the instances the answer converted, by the
	// transfer syntax they were converted into.
	transcoded map[string]int
	// pixels judges, for a masked key, the instances whose pixels the
	// request would draw or hand out (pixelGateFor), made when first asked;
	// nil before.
	pixels *pixelGate
	// link is the one study the request may read when it came by a study
	// link, nil for a request by a key (bindLink).
	link *linkedStudy
	// uri is what a request of the URI service asked beyond the resource
	// it was read as (wadoURI), nil for a request of the DICOMweb services.
	uri *uriAsked
}

// holdRead takes one of the caller's open reads for the rest of the
// request, once however often it is asked: a search, a frame's plan and a
// streamed answer each read the storage, and a request counts as one open
// read for all of them, so a caller cannot read past MaxOpenReads by
// asking for what does not stream. A read by a study link is counted apart
// from the key's that made it, under smaller bounds (checkedread.LinkBounds):
// its holder is another person, who must not be able to stop the key's own
// reads.
//
// A read past its bound waits a short while for one to end
// (checkedread.ReadWait), since a viewer asks for a series' frames all at
// once; one still refused is answered 429 with Retry-After (RFC 6585 4,
// RFC 9110 10.2.3), so a viewer that retries learns when.
func (x *webRequest) holdRead() error {
	if x.release != nil {
		return nil
	}
	ctx, wait := x.r.Context(), checkedread.ReadWait
	if x.c.seams.readWait != 0 {
		wait = x.c.seams.readWait
	}
	take := func() (func(), error) {
		return x.c.reads.TakeWaiting(ctx, ownerOf(x.d), wait)
	}
	if l, linked := x.d.Principal().StudyLink(); linked {
		take = func() (func(), error) {
			return x.c.reads.TakeLinkWaiting(ctx, l.ID, x.d.Principal().KeyID(), wait)
		}
	}
	release, err := take()
	if err != nil {
		if fault.KindOf(err) == fault.Exhausted {
			x.w.Header().Set("Retry-After", "1")
		}
		return err
	}
	x.release = release
	return nil
}

// dicomweb is DICOMweb.
func (c *core) dicomweb(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
	_, facts := DICOMwebNeed(r)
	return c.serveWeb(ctx, w, r, DICOMwebPattern, facts.Details, func(x *webRequest) error {
		res, perr := dicomweb.ParseResource(r.PathValue("rest"))
		if perr != nil {
			return x.refuse(perr)
		}
		x.res = res
		if err := x.bindLink(ctx); err != nil {
			return x.fail(err)
		}
		switch res.Kind {
		case dicomweb.Search:
			return x.search(ctx)
		case dicomweb.Retrieve:
			return x.retrieve(ctx)
		case dicomweb.Metadata:
			return x.metadata(ctx)
		case dicomweb.Frames:
			return x.frames(ctx)
		case dicomweb.BulkData:
			return x.bulkData(ctx)
		case dicomweb.Rendered, dicomweb.Thumbnail:
			return x.pictures(ctx)
		}
		return x.refuse(&dicomweb.Error{Status: http.StatusNotFound, Message: "there is no such DICOMweb resource"})
	})
}

// serveWeb opens the tenant of a DICOMweb read the check allowed under
// method, with the audit details of its check, and has serve answer it
// over a webRequest whose storages and open read are given back when it
// returns. The DICOMweb services and the URI service start every request
// here, so a read by either is held to the same tenant states, link headers
// and bounds.
func (c *core) serveWeb(ctx context.Context, w http.ResponseWriter, r *http.Request, method string, details map[string]string, serve func(*webRequest) error) error {
	d, err := c.decision(ctx, method)
	if err != nil {
		return err
	}
	if _, linked := d.Principal().StudyLink(); linked {
		linkHeaders(w.Header())
	}
	name := r.PathValue("tenant")
	// Searches and retrievals only read (a store is the STOW route's), so a
	// moved or fenced tenant serves them.
	p, st, err := c.inTenant(readingOnly(ctx), d, name, details)
	if err != nil {
		return err
	}
	x := &webRequest{c: c, d: d, st: st, p: p, w: w, r: r, tenant: name, details: details, stores: c.newReadStores(p, name)}
	defer func() {
		x.stores.Close()
		if x.release != nil {
			x.release()
		}
	}()
	// A response is data for a program; a browser that guessed its type
	// could run what a stored value holds.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	return serve(x)
}

// facts returns the audit facts of the request with more details added,
// and the storages that served its reads.
func (x *webRequest) facts(more map[string]string) access.Facts {
	details := withDetails(withDetails(x.details, more), servedDetails(x.stores))
	if len(x.transcoded) > 0 {
		details = withDetails(details, map[string]string{detailTranscodedTo: transcodedDetail(x.transcoded)})
	}
	return access.Facts{Object: x.object, Details: details}
}

// refuse answers a request the protocol refuses with its status and
// message as plain text, and records it with that message: refused when
// the status is 403, a denial of what the key may see, as outcomeOf
// records a denied call; failed otherwise, a request the caller was
// allowed to try.
func (x *webRequest) refuse(e *dicomweb.Error) error {
	h, message := x.w.Header(), x.withoutToken(e.Message)
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(message)+1))
	if e.RetryAfter > 0 {
		// RFC 9110 10.2.3: whole seconds, rounded up.
		h.Set("Retry-After", strconv.FormatInt(int64((e.RetryAfter+time.Second-1)/time.Second), 10))
	}
	x.w.WriteHeader(e.Status)
	_, _ = x.w.Write([]byte(message + "\n")) // #nosec G705 -- plain text with nosniff, never HTML.
	outcome := master.OutcomeFailed
	if e.Status == http.StatusForbidden {
		outcome = master.OutcomeRefused
	}
	x.c.record(x.d, x.st, outcome, message, x.facts(nil))
	return nil
}

// fail records a request that did not complete with err, before its
// answer began, and returns the API error for the server to write.
func (x *webRequest) fail(err error) error {
	return x.c.failWith(x.d, x.st, x.facts(nil), err)
}

// done records a request answered.
func (x *webRequest) done(results int) {
	x.c.record(x.d, x.st, master.OutcomeDone, "", x.facts(map[string]string{detailResults: strconv.Itoa(results)}))
}

// base returns the URL of the tenant's DICOMweb root (webBase), reading
// server.public-url once for the request. A setting that cannot be read
// falls back to the address the client called: a link that names the inner
// address is better than an answer lost.
func (x *webRequest) base() string {
	if !x.baseKnown {
		public, _ := x.c.values().PublicURL(x.r.Context())
		x.baseURL, x.baseKnown = webBase(x.r, x.root(), public), true
	}
	return x.baseURL
}

// webBase returns the URL of the DICOMweb root whose path is root, the
// tenant's own (tenantWebPath) or a study link's. A Retrieve URL (0008,1190)
// and a BulkDataURI are absolute (PS3.18 F.2.6), so a client resolves them
// the same however it took the answer. The address is the installation's server.public-url (public)
// when it is set, which is what a client behind a reverse proxy that
// changes the scheme or the host reaches; otherwise the scheme and host of
// the request as the server saw it.
func webBase(r *http.Request, root, public string) string {
	if public != "" {
		return public + root
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host + root
}

// study returns the study of the Study Instance UID, or NotFound. A study a
// masked key does not see (one that holds an instance archived as received,
// whose UID is the sender's) is NotFound too, with the message of a study
// the tenant lacks: any other answer would tell the key that a UID it
// guessed is held.
func (x *webRequest) study(ctx context.Context, studyUID string) (tenant.CatalogStudy, error) {
	s, err := x.studyHeld(ctx, studyUID)
	if err == nil && x.d.Masked() && s.AsReceived {
		return tenant.CatalogStudy{}, fault.New(fault.NotFound, messageNoStudy)
	}
	return s, err
}

// studyHeld returns the study of the Study Instance UID, or NotFound: for
// whoever asks but a study link's holder, to whom every study but the link's
// is one the tenant lacks.
func (x *webRequest) studyHeld(ctx context.Context, studyUID string) (tenant.CatalogStudy, error) {
	if !x.opens(studyUID) {
		return tenant.CatalogStudy{}, fault.New(fault.NotFound, messageNoStudy)
	}
	labels, err := x.p.CatalogLabels(ctx, studyUID, nil)
	if err != nil {
		return tenant.CatalogStudy{}, err
	}
	if labels.Study == nil {
		return tenant.CatalogStudy{}, fault.New(fault.NotFound, messageNoStudy)
	}
	s, err := x.p.CatalogStudy(ctx, labels.Study.PatientLabel, labels.Study.StudyLabel)
	if fault.KindOf(err) == fault.NotFound {
		err = fault.Wrap(fault.NotFound, err, messageNoStudy)
	}
	if err == nil && !x.opensRow(s.ID) {
		return tenant.CatalogStudy{}, fault.New(fault.NotFound, messageNoStudy)
	}
	return s, err
}

// series returns the series of the Series Instance UID of the study, or
// NotFound; a series a masked key does not see (seriesHidden) is NotFound
// with the message of one the tenant lacks, as study answers for a study.
func (x *webRequest) series(ctx context.Context, studyUID, seriesUID string) (tenant.CatalogSeries, error) {
	s, err := x.seriesHeld(ctx, studyUID, seriesUID)
	if err != nil {
		return s, err
	}
	hidden, err := x.seriesHidden(ctx, s)
	if err != nil {
		return tenant.CatalogSeries{}, err
	}
	if hidden {
		return tenant.CatalogSeries{}, fault.New(fault.NotFound, messageNoSeries)
	}
	return s, nil
}

// seriesHeld returns the series of the Series Instance UID of the study
// as studyHeld returns a study, or NotFound.
func (x *webRequest) seriesHeld(ctx context.Context, studyUID, seriesUID string) (tenant.CatalogSeries, error) {
	if !x.opens(studyUID) {
		return tenant.CatalogSeries{}, fault.New(fault.NotFound, messageNoSeries)
	}
	labels, err := x.p.CatalogLabels(ctx, studyUID, []string{seriesUID})
	if err != nil {
		return tenant.CatalogSeries{}, err
	}
	seriesLabel, ok := labels.Series[seriesUID]
	if labels.Study == nil || !ok {
		return tenant.CatalogSeries{}, fault.New(fault.NotFound, messageNoSeries)
	}
	s, err := x.p.CatalogSeries(ctx, label.Path{Patient: labels.Study.PatientLabel, Study: labels.Study.StudyLabel, Series: seriesLabel})
	if fault.KindOf(err) == fault.NotFound {
		err = fault.Wrap(fault.NotFound, err, messageNoSeries)
	}
	if err == nil && !x.opensRow(s.StudyID) {
		return tenant.CatalogSeries{}, fault.New(fault.NotFound, messageNoSeries)
	}
	return s, err
}

// pathOf returns the labels of a series.
func pathOf(s tenant.CatalogSeries) label.Path {
	return label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label}
}
