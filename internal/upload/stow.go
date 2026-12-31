// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/amrshadid/go-dicom/dicomweb"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/retryafter"
)

// MaxAnswer bounds the body of the server's answer to one request: an
// account of up to MaxParts instances is a few hundred KiB, and a server
// that sends more than 4 MiB is not read further.
const MaxAnswer = 4 << 20

// maxRetryAfter is the longest Retry-After read from an answer; the send
// waits at most SendOptions.MaxWait of it.
const maxRetryAfter = 24 * time.Hour

// Answer is the server's answer to one STOW-RS request (PS3.18 10.5.3).
type Answer struct {
	// Status is the HTTP status.
	Status int
	// Result is the account of each instance, when the server gave one.
	Result *dicomweb.StoreResult
	// RetryAfter is how long the server asked to wait before a request
	// again (RFC 9110 10.2.3), zero when it did not say.
	RetryAfter time.Duration
	// Date is the server's clock when it answered (RFC 9110 6.6.1), zero
	// when it did not say: the receptions the upload made are found from
	// it, so a client clock that runs fast or slow loses none.
	Date time.Time
	// Body is the start of the text of a refusal, the server's own words.
	Body string
	// Reason is the token the server's Nopacs-Refusal-Reason header gives
	// for a 503, empty when it sent none: it tells a disk below its free-space
	// reserve, which does not clear by itself, from a wait that does.
	Reason string
	// LabelsIgnored says the request gave labels and an answer that keeps its
	// files does not say they were taken.
	LabelsIgnored bool
}

// refusalReasonHeader is the response header that carries the gate behind a
// 503. The tokens below are the server's; a test holds them to its list.
const refusalReasonHeader = "Nopacs-Refusal-Reason"

// The reasons for which waiting is useless: the disk stays below its
// reserve until someone frees space or lowers the reserve.
const (
	reasonStorageNearlyFull  = "storage_nearly_full"
	reasonIncomingNearlyFull = "incoming_nearly_full"
)

// Store sends one STOW-RS request: the instances next gives, in turn, as
// the parts of one multipart/related body, into the study studyUID. It
// returns the answer whenever an HTTP status came back, whatever the
// status, and an error only when none did (a connection refused or lost, a
// deadline) or the answer could not be read.
type Store interface {
	Store(ctx context.Context, studyUID string, next func() (io.Reader, error)) (Answer, error)
}

// errUnreadableAnswer is an answer that came back and could not be read:
// past MaxAnswer, or not the account PS3.18 10.5.3 describes.
var errUnreadableAnswer = errors.New("upload: the server's answer could not be read")

// stowStore is Store over go-dicom's DICOMweb client.
type stowStore struct{ c *dicomweb.Client }

// NewSTOW returns the Store of a tenant's STOW-RS service through the
// client's connection and key (client.DICOMweb), each request giving the
// labels.
func NewSTOW(cl *client.Client, tenant string, labels Labels) (Store, error) {
	given := labels.headers()
	dc, err := cl.DICOMweb(tenant, func(next http.RoundTripper) http.RoundTripper { return headerMark{next: next, given: given} }, MaxAnswer)
	if err != nil {
		return nil, err
	}
	return stowStore{c: dc}, nil
}

// answerHeadersKey marks a request's context with where its answer's
// headers are kept.
type answerHeadersKey struct{}

// answerHeaders are the headers of one answer that go-dicom's client does
// not hand back.
type answerHeaders struct {
	status           int
	retryAfter, date string
	reason           string
	labelsIgnored    bool
	answered         bool
}

// headerMark is a transport that keeps, for a request whose context asks
// (answerHeadersKey), the status and the Retry-After and Date headers of
// its answer, and adds the headers given to every request.
type headerMark struct {
	next  http.RoundTripper
	given http.Header
}

// RoundTrip sends the request and keeps its answer's headers.
func (h headerMark) RoundTrip(r *http.Request) (*http.Response, error) {
	if len(h.given) > 0 {
		// A RoundTripper does not change the request it is handed.
		r = r.Clone(r.Context())
		maps.Copy(r.Header, h.given)
	}
	resp, err := h.next.RoundTrip(r)
	if err == nil {
		if a, ok := r.Context().Value(answerHeadersKey{}).(*answerHeaders); ok {
			a.answered, a.status = true, resp.StatusCode
			a.retryAfter, a.date = resp.Header.Get("Retry-After"), resp.Header.Get("Date")
			a.reason = strings.TrimSpace(resp.Header.Get(refusalReasonHeader))
			a.labelsIgnored = len(h.given) > 0 && resp.StatusCode/100 == 2 && !strings.EqualFold(strings.TrimSpace(resp.Header.Get(labelsHeader)), labelsAccepted)
		}
	}
	return resp, err
}

// CloseIdleConnections lets the transport's idle connections go.
func (h headerMark) CloseIdleConnections() {
	if c, ok := h.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// Store sends the request (dicomweb.Client.StoreStream).
func (s stowStore) Store(ctx context.Context, studyUID string, next func() (io.Reader, error)) (Answer, error) {
	h := &answerHeaders{}
	res, err := s.c.StoreStream(context.WithValue(ctx, answerHeadersKey{}, h), studyUID, next)
	ans := Answer{Status: h.status, Result: res, RetryAfter: retryafter.Read(h.retryAfter, time.Now(), maxRetryAfter), Date: httpDate(h.date), Reason: h.reason, LabelsIgnored: h.labelsIgnored}
	var se *dicomweb.StatusError
	switch {
	case errors.As(err, &se):
		ans.Status, ans.Body = se.StatusCode, strings.TrimSpace(se.Body)
		return ans, nil
	case err != nil && h.answered:
		return ans, fmt.Errorf("%w: %w", errUnreadableAnswer, err)
	case err != nil:
		return Answer{}, err
	}
	return ans, nil
}

// httpDate reads an HTTP date (RFC 9110 5.6.7), zero when it is not one.
func httpDate(v string) time.Time {
	t, err := http.ParseTime(strings.TrimSpace(v))
	if err != nil {
		return time.Time{}
	}
	return t
}
