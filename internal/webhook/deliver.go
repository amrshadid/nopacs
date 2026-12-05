// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base32"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/dialer"
	"github.com/amrshadid/nopacs/internal/retryafter"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The fixed phrases of a delivery's outcome (tenant.Webhook.LastPhrase):
// words for a person, never a value the endpoint sent.
const (
	phraseDelivered      = "delivered"
	phraseError          = "the endpoint answered an error"
	phraseRedirect       = "the endpoint answered a redirect, which is not followed"
	phraseGone           = "the endpoint answered 410 Gone"
	phraseNoResolve      = "the host name did not resolve"
	phraseNotAllowed     = "the host resolves to no address webhook.destinations allows"
	phraseNoDestinations = "webhook.destinations cannot be read"
	phrasePlainHTTP      = "plain http is not allowed by webhook.allow-plain-http"
	phraseUnreachable    = "the endpoint could not be reached in time"
	phraseRefused        = "the endpoint refused the connection: nothing accepts connections at that address and port"
	phraseTLS            = "the TLS handshake failed, or the endpoint's certificate does not verify"
	phraseNoAnswer       = "the endpoint did not answer in time"
	phraseSecret         = "the webhook's secret cannot be opened" //nolint:gosec // G101: a phrase for a person, not a credential.
	phraseBodyTooLarge   = "the event's request body would pass 64 KiB"
	phraseBadURL         = "the webhook's URL is not one a webhook may have"
)

// result is what one request was answered, or why none was.
type result struct {
	// code is the HTTP status; 0 for no answer.
	code int
	// phrase is the outcome's fixed phrase.
	phrase string
	// retryAfter is the answer's Retry-After, 0 for none.
	retryAfter time.Duration
	// absent says a DELETE was answered 404 Not Found or 410 Gone: the
	// resource was not there, which is the state the delete asks for (RFC
	// 9110 9.3.5).
	absent bool
}

// delivered reports a 2xx answer, the only success (Standard Webhooks:
// anything else, a redirect included, is a failure), or a delete that found
// nothing to delete.
func (r result) delivered() bool { return r.absent || (r.code >= 200 && r.code < 300) }

// unreachable reports that no connection was made: the name did not resolve,
// the endpoint refused the connection, or it did not answer in time. A try
// again later may succeed; a configuration the server refuses to dial, a TLS
// failure and an answer of any status are not this.
func (r result) unreachable() bool {
	return r.code == 0 && (r.phrase == phraseNoResolve || r.phrase == phraseRefused || r.phrase == phraseUnreachable || r.phrase == phraseNoAnswer)
}

// refused reports that the installation's rules did not allow the delivery,
// so nothing was sent: the host resolves to no address webhook.destinations
// allows, plain http is not allowed, or the URL is not one a webhook may
// have. A person changes the webhook or the setting; a try again does not
// help. A setting the server cannot read is not this: the fault is the
// server's, not the webhook's (see unreadable).
func (r result) refused() bool {
	return r.code == 0 && (r.phrase == phraseNotAllowed || r.phrase == phrasePlainHTTP || r.phrase == phraseBadURL)
}

// unreadable reports that the delivery was not made because the server could
// not read webhook.destinations: a failure of the server, which changing the
// webhook does not mend and a try again may.
func (r result) unreadable() bool {
	return r.code == 0 && r.phrase == phraseNoDestinations
}

// gone reports 410 Gone: the endpoint asks for no more deliveries. A delete
// answered 410 is not one: the resource it names is gone, which it asked for.
func (r result) gone() bool { return r.code == http.StatusGone && !r.absent }

// counts reports whether the failure counts toward the schedule.
func (r result) counts() bool { return r.code == 0 || counted(r.code) }

// dialFault is a connection the dial refused or could not make, with its
// phrase.
type dialFault struct {
	phrase string
	err    error
}

// Error says the phrase and the cause.
func (e *dialFault) Error() string {
	if e.err == nil {
		return "webhook: " + e.phrase
	}
	return "webhook: " + e.phrase + ": " + e.err.Error()
}

// Unwrap returns the cause.
func (e *dialFault) Unwrap() error { return e.err }

// messageID returns a delivery's webhook-id: "evt_" and the first 26
// characters of the base32 (RFC 4648, in lowercase) of SHA-256 over the
// feed's history and the event's cursor. It is the same on every attempt
// and after a restart, which is what a platform deduplicates by, and the
// same for every webhook of the tenant that delivers the event.
func messageID(history, cursor string) string {
	sum := sha256.Sum256([]byte(history + "\n" + cursor))
	return "evt_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:]))[:26]
}

// bodyOf returns a delivery's body: the Standard Webhooks envelope,
// {"type": "nopacs.<event type>", "timestamp": <the event's time, RFC
// 3339>, "data": {"tenant", "history", "event": <the event as the API's
// JSON>}}. Events carry labels, ids and counts only, so the body carries
// archive identifiers only.
func bodyOf(eventType, tenantName, history string, at time.Time, event []byte) ([]byte, error) {
	return json.Marshal(struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		Data      struct {
			Tenant  string          `json:"tenant"`
			History string          `json:"history"`
			Event   json.RawMessage `json:"event"`
		} `json:"data"`
	}{
		Type:      "nopacs." + eventType,
		Timestamp: at.UTC().Format(time.RFC3339Nano),
		Data: struct {
			Tenant  string          `json:"tenant"`
			History string          `json:"history"`
			Event   json.RawMessage `json:"event"`
		}{Tenant: tenantName, History: history, Event: event},
	})
}

// client returns an HTTP client for an endpoint at host and port: every
// connection resolved once and checked against webhook.destinations as it
// stands (package dialer), the checked address dialed, TLS 1.2 or later
// verified for host, no proxy from the environment, no redirect followed.
func (s *Supervisor) client(host string, port int) *http.Client {
	d := &net.Dialer{Timeout: ConnectTimeout}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if s.cfg.seams.tls != nil {
		cfg = s.cfg.seams.tls.Clone()
		cfg.MinVersion = tls.VersionTLS12
	}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			dests, err := s.cfg.Installation.WebhookDestinations(ctx)
			if err != nil {
				return nil, &dialFault{phrase: phraseNoDestinations, err: err}
			}
			aps, err := dialer.Resolve(ctx, dests, s.cfg.seams.lookup, host, port)
			if err != nil {
				var de *dialer.Error
				if errors.As(err, &de) && de.Kind == dialer.Unresolved {
					return nil, &dialFault{phrase: phraseNoResolve, err: err}
				}
				return nil, &dialFault{phrase: phraseNotAllowed, err: err}
			}
			conn, err := dialer.Dial(ctx, d, aps)
			if err != nil {
				if dialer.IsRefused(err) {
					return nil, &dialFault{phrase: phraseRefused, err: err}
				}
				return nil, &dialFault{phrase: phraseUnreachable, err: err}
			}
			return conn, nil
		},
		TLSClientConfig:        cfg,
		TLSHandshakeTimeout:    ConnectTimeout,
		MaxResponseHeaderBytes: MaxAnswer,
		DisableCompression:     true,
		MaxIdleConnsPerHost:    1,
		IdleConnTimeout:        time.Minute,
	}
	return &http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// post makes one delivery request of out with the Standard Webhooks
// headers, and reads at most MaxAnswer of the answer.
func (s *Supervisor) post(ctx context.Context, c *http.Client, out outgoing, id string, ts int64, sig string) result {
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	method, contentType := out.method, out.contentType
	if method == "" {
		method = http.MethodPost
	}
	if contentType == "" {
		contentType = "application/json"
	}
	var body io.Reader
	if out.body != nil {
		body = bytes.NewReader(out.body)
	}
	req, err := http.NewRequestWithContext(ctx, method, out.url, body)
	if err != nil {
		return result{phrase: phraseBadURL}
	}
	if out.body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("User-Agent", s.cfg.UserAgent)
	req.Header.Set("Webhook-Id", id)
	req.Header.Set("Webhook-Timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("Webhook-Signature", sig)
	out.header(req.Header)
	resp, err := c.Do(req)
	if err != nil {
		return result{phrase: transportPhrase(ctx, err)}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, MaxAnswer))
	_ = resp.Body.Close()
	r := result{code: resp.StatusCode, phrase: phraseError}
	// A base URL that is wrong for DELETE alone (a path the server answers 404
	// only for that method) would be taken for a resource already gone and hide
	// every removal, as the same answer to a PUT would not.
	r.absent = method == http.MethodDelete && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone)
	switch {
	case r.delivered():
		r.phrase = phraseDelivered
	case r.gone():
		r.phrase = phraseGone
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		r.phrase = phraseRedirect
	}
	r.retryAfter = retryafter.Read(resp.Header.Get("Retry-After"), s.cfg.seams.now(), MaxRetryAfter)
	return r
}

// transportPhrase returns the phrase of a request that got no answer.
func transportPhrase(ctx context.Context, err error) string {
	var df *dialFault
	if errors.As(err, &df) {
		return df.phrase
	}
	var verify *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	switch {
	case errors.As(err, &verify), errors.As(err, &unknown), errors.As(err, &hostname), errors.As(err, &invalid),
		errors.As(err, &record), errors.As(err, &alert):
		return phraseTLS
	case ctx.Err() != nil:
		return phraseNoAnswer
	}
	return phraseUnreachable
}

// signed returns the webhook-signature of a delivery under the webhook's
// secrets that sign now, opened with the installation key.
func (s *Supervisor) signed(ctx context.Context, tenantName string, st Store, w tenant.Webhook, id string, ts int64, body []byte) (string, error) {
	sealed, err := st.WebhookSecrets(ctx, w.Name, s.cfg.seams.now())
	if err != nil {
		return "", err
	}
	tenantID, err := s.tenantID(ctx, tenantName)
	if err != nil {
		return "", err
	}
	secrets := make([]secret.WebhookSecret, 0, len(sealed))
	for _, x := range sealed {
		sec, err := openSecret(s.cfg.Keys, tenantID, w.Name, x)
		if err != nil {
			return "", err
		}
		secrets = append(secrets, sec)
	}
	if len(secrets) == 0 {
		return "", errors.New("webhook: the webhook has no secret that signs now")
	}
	return secret.SignWebhook(secrets, id, ts, body), nil
}
