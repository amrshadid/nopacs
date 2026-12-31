// SPDX-License-Identifier: Apache-2.0

package send

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/url"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A tenant's nodes (tenant.Nodes) are reached as its senders are: the host
// resolved once at each connection and the connection made only to an
// address the installation's sender.destinations allows, the one list of
// where outbound DICOM may go; TLS from the tenant's TLS files; plain http
// only while sender.allow-plain-http is true; no redirect followed and no
// proxy. Only the connections are made here; what is said on them is the
// node client's.

// NodeDial returns how an association to the DIMSE node n of the tenant
// named tenantName is opened: a connection to its host and port through
// sender.destinations, with the TLS handshake its TLS files ask for, and a
// write that makes no progress within its response timeout cut. A DICOMweb
// node is refused.
func (s *Supervisor) NodeDial(tenantName string, n tenant.Node) (func(ctx context.Context) (net.Conn, error), error) {
	if n.Type != tenant.NodeDIMSE {
		return nil, fault.New(fault.Internal, "send: a dicomweb node takes no association")
	}
	d := n.DIMSE
	return func(ctx context.Context) (net.Conn, error) {
		nd := &net.Dialer{Timeout: n.ConnectTimeout}
		raw, err := s.dial(ctx, d.Host, d.Port, nd, nil)
		if err != nil {
			return nil, err
		}
		var conn net.Conn = &stallConn{Conn: raw, timeout: n.ResponseTimeout}
		if d.TLS == nil {
			return conn, nil
		}
		cfg, err := tlsConfig(s.cfg.TLSDir(tenantName), d.TLS, d.Host)
		if err != nil {
			_ = raw.Close()
			return nil, err
		}
		tc := tls.Client(conn, cfg)
		hctx, cancel := context.WithTimeout(ctx, n.ConnectTimeout)
		defer cancel()
		if err := tc.HandshakeContext(hctx); err != nil {
			_ = raw.Close()
			phrase, ok := tlsFailure(err)
			if !ok {
				phrase = phraseTLSHandshake
			}
			return nil, &connectError{fault: tenant.SenderFaultTLSFailed, detail: phrase, err: err}
		}
		return tc, nil
	}, nil
}

// NodeHTTP returns the HTTP client of the DICOMweb node n of the tenant
// named tenantName: every connection through sender.destinations, plain
// http only while the installation allows it, TLS verified against the
// system roots or the node's CA file, redirects never followed (the 3xx is
// the answer), no proxy, and the node's timeouts, an answer that brings
// nothing for its response timeout cut. A DIMSE node is refused.
func (s *Supervisor) NodeHTTP(ctx context.Context, tenantName string, n tenant.Node) (*http.Client, error) {
	if n.Type != tenant.NodeDICOMweb {
		return nil, fault.New(fault.Internal, "send: a dimse node is not reached over HTTP")
	}
	host, port, err := n.Endpoint()
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(n.Web.URL)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "a stored node's URL does not parse")
	}
	if base.Scheme == "http" {
		allow, err := s.cfg.Installation.AllowPlainHTTP(ctx)
		if err != nil || !allow {
			return nil, &connectError{fault: tenant.SenderFaultAddressNotAllowed, detail: phrasePlainHTTP, err: err}
		}
	}
	rec := &connRecord{}
	d := &net.Dialer{Timeout: n.ConnectTimeout}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           s.dialContext(host, port, d, n.ResponseTimeout, rec),
		TLSHandshakeTimeout:   n.ConnectTimeout,
		ResponseHeaderTimeout: n.ResponseTimeout,
		DisableCompression:    true,
		MaxIdleConnsPerHost:   n.MaxAssociations,
	}
	if base.Scheme == "https" {
		cfg, err := tlsConfig(s.cfg.TLSDir(tenantName), n.Web.TLS, host)
		if err != nil {
			return nil, err
		}
		tr.DialTLSContext = s.dialTLSContext(host, port, d, cfg, n.ResponseTimeout, rec)
	}
	return &http.Client{Transport: stallTransport{next: tr, timeout: n.ResponseTimeout}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

// ConnectPhrase returns the fixed phrase of a connection that failed before
// anything was said on it (the host did not resolve, no address
// sender.destinations allows, a TLS handshake or certificate that failed),
// and false for any other error. The phrase names a fact, never the cause's
// own words, so it may be answered and logged. It also returns the fault the
// failure is, so a caller can tell a connection that was not made (a try
// again may mend it) from a destination the installation's rules refuse or a
// TLS failure (it does not mend by itself).
func ConnectPhrase(err error) (string, tenant.SenderFault, bool) {
	var ce *connectError
	if errors.As(err, &ce) {
		return ce.detail, ce.fault, true
	}
	return "", "", false
}
