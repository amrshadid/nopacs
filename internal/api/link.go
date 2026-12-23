// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The details of the entry of MakeLinks and of a link's fetch.
const (
	// detailLinks is how many links one MakeLinks made.
	detailLinks = "links"
	// detailLifetime is their lifetime, in whole seconds.
	detailLifetime = "lifetime_seconds"
	// detailLink records a download that presented a link, as present.
	detailLink = "link"
	// detailDirect records a link's fetch answered by a redirect to the
	// instance's storage.
	detailDirect = "direct"
)

// The page sizes of MakeLinks for a series (data.proto).
const (
	defaultLinkPage = 100
	maxLinkPage     = master.MaxPageLimit
)

// linkParam is the query parameter a link's token travels in, the one the
// server reads it from (server.LinkParam, the same text: package server is
// not imported here).
const linkParam = "link"

// makeLinksDetails is the audit details MakeLinks opens with: whether an
// instance was named.
func makeLinksDetails(r *v1.MakeLinksRequest) map[string]string {
	d := map[string]string{}
	if r.GetInstanceId() != "" {
		d[detailInstance] = presentValue
	}
	return d
}

// MakeLinks makes the download links of an instance or of a page of a
// series' instances (data.proto, MakeLinks): each signed for the caller's
// key by access.MintLink, to end at one moment the tenant's
// download.link-lifetime bounds.
func (s dataService) MakeLinks(ctx context.Context, req *v1.MakeLinksRequest) (*v1.MakeLinksResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.DataServiceMakeLinksProcedure)
	if err != nil {
		return nil, err
	}
	details := makeLinksDetails(req)
	name := req.GetTenant()
	// Making a link only reads, so a moved or fenced tenant answers it as
	// it answers a download.
	p, st, err := c.inTenant(readingOnly(ctx), d, name, details)
	if err != nil {
		return nil, err
	}
	if req.GetId() != "" {
		levels := anyLevel
		if req.GetInstanceId() != "" {
			levels = seriesLevel
		}
		req = proto.CloneOf(req)
		if err := fillLabels(ctx, p, "id", &req.Id, &req.PatientLabel, &req.StudyLabel, &req.SeriesLabel, levels...); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	path := label.Path{Patient: req.GetPatientLabel(), Study: req.GetStudyLabel(), Series: req.GetSeriesLabel()}
	if err := linkRequestValid(req); err != nil {
		return nil, c.failIn(d, st, err)
	}
	values := c.values().OnTenant(st)
	most, err := values.DownloadLinkLifetime(ctx)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	life := most
	if req.GetLifetime() != nil {
		life = req.GetLifetime().AsDuration()
		if !req.GetLifetime().IsValid() || life < time.Second || life > most {
			return nil, c.failIn(d, st, invalid("lifetime", "is from 1s to the tenant's download.link-lifetime, "+most.String()))
		}
	}
	size := int(req.GetPageSize())
	if size < 0 || size > maxLinkPage {
		return nil, c.failIn(d, st, invalid("page_size", "is from 0 to "+strconv.Itoa(maxLinkPage)))
	}
	if size == 0 {
		size = defaultLinkPage
	}
	direct, err := values.DownloadDirect(ctx)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	series, err := lookupSeries(ctx, p, path)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if d.Masked() && series.AsReceived && req.GetInstanceId() == "" {
		return nil, c.failIn(d, st, d.RefuseOriginals())
	}
	var (
		ins  []tenant.SeriesInstance
		next string
	)
	if id := req.GetInstanceId(); id != "" {
		in, err := p.HeldInstance(ctx, path, id)
		if fault.KindOf(err) == fault.NotFound {
			err = fault.Wrap(fault.NotFound, err, messageNoInstance)
		}
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		ins = []tenant.SeriesInstance{in}
	} else {
		ins, next, err = p.ListHeldInstances(ctx, path, master.Page{Cursor: req.GetPageToken(), Limit: size})
		if fault.KindOf(err) == fault.Invalid {
			err = invalid("page_token", "is not one this request returned")
		}
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	for _, in := range ins {
		if err := refuseAsReceived(d, in); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	if err := c.refuseMaskedLinks(ctx, d, p, st, name, series.SeriesUID, path, ins); err != nil {
		return nil, c.failIn(d, st, err)
	}
	// One end for every link of the answer, in whole seconds as a link
	// carries it, at least a second away.
	expires := c.now().Add(life).Truncate(time.Second)
	s3s := map[string]bool{}
	out := &v1.MakeLinksResponse{ExpireTime: timestamppb.New(expires), NextPageToken: next}
	for _, in := range ins {
		target := access.LinkTarget{Tenant: name, Path: path.Patient + "/" + path.Study + "/" + path.Series,
			Instance: in.SOPInstanceUID, SHA256: in.ArchivedSHA256.String(), Method: DownloadPattern}
		tok, err := c.access.MintLink(d, target, expires)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		isS3, seen := s3s[in.Storage]
		if !seen && direct {
			row, err := p.Storage(ctx, in.Storage)
			if err != nil {
				return nil, c.failIn(d, st, err)
			}
			isS3 = row.Type == tenant.StorageS3
			s3s[in.Storage] = isS3
		}
		out.Links = append(out.Links, &v1.DownloadLink{
			InstanceId: in.SOPInstanceUID,
			Url:        linkURL(name, path, in.SOPInstanceUID, tok),
			Length:     in.Length,
			Sha256:     in.ArchivedSHA256.String(),
			Direct:     direct && isS3 && !in.Profile.IsZero() && !in.Damaged,
		})
	}
	c.record(d, st, master.OutcomeDone, "", access.Facts{Details: withDetails(details, map[string]string{
		detailLinks: strconv.Itoa(len(out.Links)), detailLifetime: strconv.FormatInt(int64(life/time.Second), 10),
	})})
	return out, nil
}

// linkRequestValid checks the labels and the instance id of a request for
// links: each a label, and the id the rule of a UID.
func linkRequestValid(req *v1.MakeLinksRequest) error {
	for _, f := range []struct{ field, value string }{
		{"patient_label", req.GetPatientLabel()}, {"study_label", req.GetStudyLabel()}, {"series_label", req.GetSeriesLabel()},
	} {
		if f.value == "" {
			return invalid(f.field, "is required")
		}
		if err := labelField(f.field, f.value); err != nil {
			return err
		}
	}
	if id := req.GetInstanceId(); id != "" {
		if err := tenant.ValidateInstanceUID(id); err != nil {
			return fieldOf("instance_id", err)
		}
	}
	return nil
}

// linkURL is the path and query of a link: the instance's download path,
// whose every segment is a name or id that a path carries as it is, and the
// token, which is base64url and needs no escaping either.
func linkURL(tenantName string, path label.Path, instance, token string) string {
	return "/tenants/" + tenantName + "/instances/" + path.Patient + "/" + path.Study + "/" + path.Series + "/" + instance + "?" + linkParam + "=" + token
}

// linkInstance refuses a link's fetch of another instance than the one the
// link names, as the check refuses another series: before the instance is
// looked up, so the answer says nothing of the series' other instances.
func linkInstance(l access.Link, instance string) error {
	if l.Target.Instance != instance {
		return fault.New(fault.Denied, access.MessageDenied)
	}
	return nil
}

// linkBytes answers a link's instance as not found when its bytes are no
// longer those the link was made for (a replace or an edit gave it others
// since), as the download answers an instance not held: the link named
// those bytes, which the tenant no longer holds at the path.
func linkBytes(l access.Link, in tenant.SeriesInstance) error {
	if l.Target.SHA256 != in.ArchivedSHA256.String() {
		return fault.New(fault.NotFound, messageNoDownload)
	}
	return nil
}

// setLinkCaching marks the answer to a link's fetch (200, 206 or 304) as
// its holder's alone: no shared cache keeps it, and none answers it again to
// a later holder of the same URL after the link ended or its key was
// revoked (RFC 9111 5.2.2.3, 5.2.2.7). An answer to a key is left as it is.
func setLinkCaching(h http.Header, isLink bool) {
	if isLink {
		h.Set("Cache-Control", "private, no-store")
	}
}

// isLinkPart reports whether one "&"-separated part of a raw query is the
// link parameter: its key is linkParam exactly as sent, the one way the
// server reads it too (a key that only decodes to it is refused there).
func isLinkPart(part string) bool {
	k, _, _ := strings.Cut(part, "=")
	return k == linkParam
}

// hasLink reports whether a raw query holds the link parameter.
func hasLink(raw string) bool {
	if raw == "" {
		return false
	}
	for part := range strings.SplitSeq(raw, "&") {
		if isLinkPart(part) {
			return true
		}
	}
	return false
}

// withoutLink returns a download's raw query without its link parameter, so
// the rest is read as a download's query is (windowOf): a link adds no
// other meaning to the query.
func withoutLink(raw string) string {
	if raw == "" {
		return raw
	}
	parts := strings.Split(raw, "&")
	kept := parts[:0]
	for _, p := range parts {
		if !isLinkPart(p) {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "&")
}
