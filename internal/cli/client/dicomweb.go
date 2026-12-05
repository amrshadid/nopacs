// SPDX-License-Identifier: Apache-2.0

package client

import (
	"net/http"
	"net/url"

	"github.com/amrshadid/go-dicom/dicomweb"

	"github.com/amrshadid/nopacs/internal/fault"
)

// DICOMweb returns a client of a tenant's DICOMweb service
// (<server>/tenants/<tenant>/dicom-web, PS3.18 10), which go-dicom's
// client drives: the same connection, authorities and client certificate
// as every call of c, the key sent in the Authorization header only, no
// redirect followed (the key would go with it), and an answer read to at
// most maxAnswer bytes. wrap, when not nil, wraps the transport, so a
// caller can read the headers of each answer (Retry-After, Date), which
// go-dicom's client does not hand back. The client has no deadline of its
// own: each request is bounded by the context it is given.
func (c *Client) DICOMweb(tenant string, wrap func(http.RoundTripper) http.RoundTripper, maxAnswer int64) (*dicomweb.Client, error) {
	tr := c.http.Transport
	if tr == nil {
		tr = http.DefaultTransport
	}
	if wrap != nil {
		tr = wrap(tr)
	}
	hc := &http.Client{Transport: tr, CheckRedirect: noRedirect}
	opts := []dicomweb.Option{dicomweb.WithHTTPClient(hc), dicomweb.WithMaxResponseBytes(maxAnswer)}
	if c.key != "" {
		opts = append(opts, dicomweb.WithBearerToken(c.key))
	}
	dc, err := dicomweb.NewClient(c.base+"/tenants/"+url.PathEscape(tenant)+"/dicom-web", opts...)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot make the DICOMweb client of tenant "+tenant)
	}
	return dc, nil
}
