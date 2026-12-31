// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"context"
	"errors"
	"net/http"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/dicomweb"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// maxMatchBytes bounds one match of a QIDO-RS answer, read one at a time
// (dicomweb.Client.SearchEach), so memory holds one match whatever the
// answer's length: a study's match of the keys asked is a few KiB, and one
// past a MiB is a node answering what was not asked (errStopSearch ends
// the read once the limit is passed).
const maxMatchBytes = 1 << 20

// errStopSearch ends a streamed search once one match past the limit is
// seen; the matches before it were handed on.
var errStopSearch = errors.New("remote: the search has its matches")

// web returns the DICOMweb client of the node, its credential opened only
// now and held only by the client.
func (c *Client) web(ctx context.Context, maxBytes int64) (*dicomweb.Client, error) {
	return c.webOver(ctx, c.cfg.HTTP, maxBytes)
}

// webOver is web with its requests sent by hc.
func (c *Client) webOver(ctx context.Context, hc *http.Client, maxBytes int64) (*dicomweb.Client, error) {
	w := c.cfg.Node.Web
	opts := []dicomweb.Option{dicomweb.WithHTTPClient(hc)}
	if maxBytes > 0 {
		opts = append(opts, dicomweb.WithMaxResponseBytes(maxBytes))
	}
	if w.Authentication != tenant.StowAuthNone && w.Authentication != "" {
		if c.cfg.Credential == nil {
			return nil, &NodeError{Phrase: PhraseNoCredential}
		}
		plain, err := c.cfg.Credential(ctx)
		if err != nil {
			return nil, &NodeError{Phrase: PhraseNoCredential, err: err}
		}
		switch w.Authentication {
		case tenant.StowAuthBasic:
			opts = append(opts, dicomweb.WithBasicAuth(w.Username, plain))
		case tenant.StowAuthBearer:
			opts = append(opts, dicomweb.WithBearerToken(plain))
		case tenant.StowAuthHeader:
			opts = append(opts, dicomweb.WithHeader(w.HeaderName, plain))
		}
	}
	client, err := dicomweb.NewClient(w.URL, opts...)
	if err != nil {
		return nil, &NodeError{Phrase: PhraseNoService, err: err}
	}
	return client, nil
}

// webError returns the NodeError of a DICOMweb request that failed: an
// HTTP status the node answered (PS3.18 8.6), or a connection that failed.
func (c *Client) webError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var se *dicomweb.StatusError
	if errors.As(err, &se) {
		code := se.StatusCode
		phrase := PhraseWrongAnswer
		switch {
		case code == http.StatusUnauthorized || code == http.StatusForbidden:
			phrase = PhraseNotAuthorized
		case code == http.StatusNotFound:
			phrase = PhraseNoService
		case code >= 300 && code < 400:
			phrase = PhraseRedirect
		case code >= 500:
			phrase = PhraseServerError
		}
		return &NodeError{Phrase: phrase, Status: code, err: err}
	}
	var ne *NodeError
	if errors.As(err, &ne) {
		return err
	}
	if errors.Is(err, dicomweb.ErrMatchTooLarge) {
		// The node answered, with a match far past what the keys asked
		// hold: an answer the search does not take, not a node gone.
		return &NodeError{Phrase: PhraseWrongAnswer, err: err}
	}
	return c.unreachable(err)
}

// echoWeb asks the node a QIDO-RS search for one study (PS3.18 10.6),
// whose matches are dropped: a service that answers it is there and takes
// the credential.
func (c *Client) echoWeb(ctx context.Context) error {
	client, err := c.web(ctx, 1<<20)
	if err != nil {
		return err
	}
	if _, err := client.SearchForStudies(ctx, dicomweb.Query{Limit: 1, IncludeFields: []string{"StudyInstanceUID"}}); err != nil {
		return c.webError(err)
	}
	return nil
}

// qido asks the node r as a QIDO-RS search at its level (PS3.18 10.6),
// handing each match to onMatch up to limit, which the search asks the
// service for.
func (c *Client) qido(ctx context.Context, r Request, limit int, onMatch func(Match) error) (FindResult, error) {
	// No bound on the whole answer: each match is bounded, and the read
	// stops at the first past the limit.
	client, err := c.web(ctx, 0)
	if err != nil {
		return FindResult{}, err
	}
	match, include := r.QIDO()
	studyUID, seriesUID := match["StudyInstanceUID"], match["SeriesInstanceUID"]
	q := dicomweb.Query{Match: match, IncludeFields: include, Limit: limit + 1}
	level := dicomweb.SearchStudies
	switch r.Level {
	case LevelSeries:
		delete(q.Match, "StudyInstanceUID")
		level, seriesUID = dicomweb.SearchSeries, ""
	case LevelImage:
		delete(q.Match, "StudyInstanceUID")
		delete(q.Match, "SeriesInstanceUID")
		level = dicomweb.SearchInstances
	default:
		studyUID, seriesUID = "", ""
	}
	var out FindResult
	var handed error
	err = client.SearchEach(ctx, level, studyUID, seriesUID, q, maxMatchBytes, func(ds *dataset.Dataset) error {
		if out.Total >= int64(limit) {
			out.Truncated = true
			return errStopSearch
		}
		out.Total++
		if handed = onMatch(matchOf(ds, r)); handed != nil {
			return handed
		}
		return nil
	})
	switch {
	case err == nil, errors.Is(err, errStopSearch):
		return out, nil
	case handed != nil:
		return out, handed
	}
	return out, c.webError(err)
}

// ErrStudyTooLarge is a WADO-RS answer longer than the bound a retrieve
// was given (retrieve.max-study-bytes): the parts before it were landed,
// the rest of the study was not read.
var ErrStudyTooLarge = errors.New("remote: the study is larger than the bound")

// WADO retrieves a study from a DICOMweb node by WADO-RS (PS3.18 10.4.1),
// each part handed to land as it is read, at most maxPart bytes each and
// maxStudy bytes in all, so an instance is never held whole and a study
// never read past its bound; the Outcome counts the parts read (completed)
// and those land did not keep or that could not be read (failed). An answer
// longer than maxStudy is ErrStudyTooLarge, with the Outcome of what came
// before it. Only this request is paced (Config.Pace): a query and an echo
// are small and answered at once.
func (c *Client) WADO(ctx context.Context, studyUID string, maxPart, maxStudy int64, land Land) (Outcome, error) {
	client, err := c.webOver(ctx, c.paced(ctx), maxStudy)
	if err != nil {
		return Outcome{}, err
	}
	var out Outcome
	err = client.RetrieveStream(ctx, studyUID, "", "", maxPart, func(p dicomweb.StreamPart) error {
		if land(ctx, Arrival{Body: p.Data}) {
			out.Completed++
		} else {
			out.Failed++
		}
		return nil
	})
	if errors.Is(err, dicomweb.ErrPartTooLarge) {
		// The part past the bound was not landed; the response ends there.
		out.Failed++
		return out, nil
	}
	if errors.Is(err, dicomweb.ErrResponseTooLarge) {
		out.Failed++
		return out, ErrStudyTooLarge
	}
	if err != nil {
		werr := c.webError(err)
		var ne *NodeError
		if errors.As(werr, &ne) {
			out.Status = int32(min(max(ne.Status, 0), 1<<16)) // #nosec G115 -- an HTTP or DIMSE status, within 0 to 65536
		}
		return out, werr
	}
	return out, nil
}
