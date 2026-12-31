// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"context"
	"io"
	"net/http"

	"github.com/amrshadid/nopacs/internal/pace"
)

// paced returns the node's HTTP client with the answers it reads held to
// the node's rate (Config.Pace), or the client itself when it has none. What
// is not read stays with the node: its writes wait on the connection, so the
// rate holds on the wire, but for the little the two ends buffer.
func (c *Client) paced(ctx context.Context) *http.Client {
	if c.cfg.Pace == nil {
		return c.cfg.HTTP
	}
	p, rate := c.cfg.Pace(ctx)
	if p == nil || rate <= 0 {
		return c.cfg.HTTP
	}
	hc := *c.cfg.HTTP
	base := hc.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	hc.Transport = pacedTransport{base: base, p: p, rate: rate}
	return &hc
}

// pacedTransport paces the bodies of the answers base gives.
type pacedTransport struct {
	base http.RoundTripper
	p    *pace.Pacer
	rate int64
}

// RoundTrip implements http.RoundTripper.
func (t pacedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return resp, err
	}
	resp.Body = pacedBody{Reader: &pace.Reader{Ctx: req.Context(), R: smallReads{r: resp.Body, most: t.rate}, P: t.p, Rate: t.rate}, Closer: resp.Body}
	return resp, nil
}

// pacedBody is an answer's body read through a pacer.
type pacedBody struct {
	io.Reader
	io.Closer
}

// smallReads reads at most most bytes at a time: a second's worth, so a
// large buffer does not make one read wait, and the retrieves sharing the
// rate behind it, for long.
type smallReads struct {
	r    io.Reader
	most int64
}

// Read implements io.Reader.
func (s smallReads) Read(b []byte) (int, error) {
	if int64(len(b)) > s.most {
		b = b[:s.most]
	}
	return s.r.Read(b)
}
