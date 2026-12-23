// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/amrshadid/nopacs/internal/fault"
)

// OpenInstance sends the plain HTTP GET of one archived instance (the route
// the Data service describes) and returns the open response, which the caller
// closes. The request carries the key as every call does, and, when from is
// above zero, a Range of "bytes=<from>-" with If-Range set to etag, so a
// download resumed after the instance changed is answered whole instead of
// joining the bytes of two versions (RFC 9110 13.1.5, 14.2). The response is
// returned whatever its status: the caller reads 200, 206 and 416 for itself.
// A failure to reach the server is a fault error that says where.
func (c *Client) OpenInstance(ctx context.Context, tenant, patient, study, series, instance string, from int64, etag string) (*http.Response, error) {
	path := "/tenants/" + url.PathEscape(tenant) + "/instances/" + url.PathEscape(patient) + "/" +
		url.PathEscape(study) + "/" + url.PathEscape(series) + "/" + url.PathEscape(instance)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot make the download request")
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	markHTTP(ctx, req.Header)
	if from > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(from, 10)+"-")
		req.Header.Set("If-Range", etag)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, c.classify(ctx, err)
	}
	return res, nil
}

// StreamError turns the error a server stream ended with into a *CallError,
// as Call does for a unary call: an API error maps through the codes table,
// and a connection that failed or a deadline is said in words. what names the
// stream, such as "download".
func (c *Client) StreamError(ctx context.Context, what string, err error) error {
	return &CallError{What: what, err: c.classify(ctx, err)}
}

// OpenWADOInstance sends the WADO-RS retrieve of one instance by its UIDs
// (PS3.18 10.4.1.1.1) with the Accept header given, and returns the open
// response, which the caller closes. It is how a download asks for a copy in
// another transfer syntax than the stored one: the answer is
// multipart/related with one application/dicom part, or a status that says
// the copy cannot be made. The response is returned whatever its status.
func (c *Client) OpenWADOInstance(ctx context.Context, tenant, studyUID, seriesUID, instanceUID, accept string) (*http.Response, error) {
	path := "/tenants/" + url.PathEscape(tenant) + "/dicom-web/studies/" + url.PathEscape(studyUID) + "/series/" +
		url.PathEscape(seriesUID) + "/instances/" + url.PathEscape(instanceUID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot make the retrieve request")
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	req.Header.Set("Accept", accept)
	markHTTP(ctx, req.Header)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, c.classify(ctx, err)
	}
	return res, nil
}
