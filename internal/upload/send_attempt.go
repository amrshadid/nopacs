// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/amrshadid/nopacs/internal/fault"
)

// attempt is what one request said: the files to send again, and why.
type attempt struct {
	again []int
	// waitFor is the wait a 429 or 503 asked for.
	waitFor time.Duration
	status  int
	// lost says why the request got no usable answer, empty when it got one.
	lost  string
	fatal error
	// whole says why the server refused the request's study with no part of
	// it read, empty when it did not: every file of the request, those never
	// reached too, is refused for it, since the same request is refused again.
	whole string
	// split says the request was too large for the server (413): its files
	// go again in smaller requests.
	split bool
}

// request sends one request of a study's files and gives each file the
// answer has an outcome for its outcome.
func (s *sender) request(study int, files []int) attempt {
	st := s.plan.Studies[study]
	ctx, cancel := context.WithCancel(s.hard)
	defer cancel()
	var bound *time.Timer
	defer func() {
		if bound != nil {
			bound.Stop()
		}
	}()
	var opened []int
	var changed []int
	i := 0
	next := func() (io.Reader, error) {
		for i < len(files) {
			idx := files[i]
			i++
			r, err := s.open(st.Files[idx], study)
			if err != nil {
				changed = append(changed, idx)
				continue
			}
			opened = append(opened, idx)
			return r, nil
		}
		if bound == nil {
			bound = time.AfterFunc(answerBound, cancel)
		}
		return nil, io.EOF
	}
	started := time.Now()
	s.began(started)
	ans, err := s.store.Store(ctx, st.UID, next)
	for _, idx := range changed {
		s.settle(study, []int{idx}, FileResult{Outcome: NotSent, Detail: "it changed on this machine after the scan, or could not be read: scan again"})
	}
	// The files the request never reached (it ended before asking for
	// them: a cut, an early refusal, a busy answer) were not sent: they go
	// back with whatever the request's end says, so a wait or a retry sends
	// them and a refused key settles them with its reason.
	unreached := append([]int(nil), files[i:]...)
	res := s.outcome(study, opened, started, ans, err)
	if res.whole != "" {
		s.settle(study, append(opened, unreached...), FileResult{Outcome: Refused, Detail: res.whole})
		return attempt{}
	}
	if ans.LabelsIgnored {
		// Every further request would put its files there too.
		s.settle(study, res.again, FileResult{Outcome: Unconfirmed, Detail: labelsIgnored})
		return attempt{again: unreached, fatal: fault.New(fault.Precondition, labelsIgnored)}
	}
	res.again = append(res.again, unreached...)
	if len(opened) == 0 && len(unreached) > 0 && res.waitFor == 0 && res.lost == "" && res.fatal == nil && !res.split {
		res.lost = "the server answered before any file was sent"
	}
	return res
}

// outcome reads how one request ended for the files it opened.
func (s *sender) outcome(study int, opened []int, started time.Time, ans Answer, err error) attempt {
	st := s.plan.Studies[study]
	if len(opened) == 0 {
		switch {
		case err == nil:
			s.clock(ans.Date, started)
			return s.answered(study, opened, ans)
		case s.hard.Err() != nil || s.soft.Err() != nil:
			return attempt{}
		}
		return attempt{lost: "the connection was lost"}
	}
	s.counted()
	var ce *changedError
	switch {
	case errors.As(err, &ce):
		// A file changed while it was sent: the request was cut there; it
		// is set aside and the others are sent again.
		s.settle(study, []int{ce.index(opened, st.Files)}, FileResult{Outcome: NotSent, Detail: "it changed on this machine while it was sent: scan again"})
		return attempt{again: without(opened, ce.index(opened, st.Files)), lost: "a file changed while it was sent"}
	case errors.Is(err, errUnreadableAnswer):
		s.clock(ans.Date, started)
		return attempt{again: opened, lost: "the server's answer could not be read"}
	case err != nil:
		if s.hard.Err() != nil || s.soft.Err() != nil {
			s.settle(study, opened, FileResult{Outcome: Unconfirmed, Detail: "the upload stopped while it was being sent; running it again sends it again"})
			return attempt{}
		}
		return attempt{again: opened, lost: "the connection was lost"}
	}
	s.clock(ans.Date, started)
	return s.answered(study, opened, ans)
}

// answered reads one answer: a status that refuses the request whole, or
// the account of each instance (PS3.18 10.5.3).
func (s *sender) answered(study int, opened []int, ans Answer) attempt {
	st := s.plan.Studies[study]
	switch code := ans.Status; {
	case code == http.StatusServiceUnavailable && (ans.Reason == reasonStorageNearlyFull || ans.Reason == reasonIncomingNearlyFull):
		// A disk below its reserve stays so until someone acts: waiting up to
		// an hour for it would only hide why the upload does not move.
		what := "the archive's storage is below its free-space reserve; free space or raise the reserve, then run the upload again"
		if ans.Reason == reasonIncomingNearlyFull {
			what = "the archive's incoming area is below its free-space reserve; free space or raise the reserve, then run the upload again"
		}
		return attempt{again: opened, fatal: fault.New(fault.Precondition, what)}
	case code == http.StatusTooManyRequests || code == http.StatusServiceUnavailable:
		wait := ans.RetryAfter
		if wait <= 0 {
			wait = defaultWait
		}
		return attempt{again: opened, waitFor: min(wait, s.o.MaxWait), status: code}
	case code == http.StatusUnauthorized || code == http.StatusForbidden || code == http.StatusProxyAuthRequired:
		return attempt{again: opened, fatal: fault.New(fault.Denied, fmt.Sprintf("the server refused the key (HTTP %d): the receiver %s must be enabled and list it, and the key must hold writer or more on the tenant", code, s.o.Receiver.Name))}
	case code == http.StatusNotFound:
		return attempt{again: opened, fatal: fault.New(fault.NotFound, "the server has no STOW-RS service for the tenant at this address (HTTP 404)")}
	case code >= 300 && code < 400:
		return attempt{again: opened, fatal: fault.New(fault.Invalid, fmt.Sprintf("the server answered a redirect (HTTP %d), which is not followed: check the server address", code))}
	case code == http.StatusRequestEntityTooLarge:
		// The server keeps what it held whole before its bound, so the
		// request is sent again in halves; what it already has comes back
		// as duplicates.
		return attempt{again: opened, split: true, status: code}
	case code == http.StatusRequestTimeout || code >= 500:
		return attempt{again: opened, lost: fmt.Sprintf("the server failed the request (HTTP %d)", code)}
	}
	if ans.Result == nil || len(ans.Result.Stored)+len(ans.Result.Failed) == 0 {
		if ans.Status == http.StatusConflict {
			// No instance is named, so none was judged: what the request asks
			// for the study, its labels, is in the way.
			return attempt{whole: "the server refused the request (HTTP 409)" + refusalWords(ans.Body)}
		}
		if ans.Status >= 200 && ans.Status < 300 {
			// Stored, and the server said no more.
			s.settle(study, opened, FileResult{Outcome: Stored})
			return attempt{}
		}
		s.settle(study, opened, FileResult{Outcome: Refused, Detail: fmt.Sprintf("the request was refused whole (HTTP %d)%s", ans.Status, refusalWords(ans.Body))})
		return attempt{}
	}
	stored := map[string]uint16{}
	failed := map[string]uint16{}
	for _, x := range ans.Result.Stored {
		stored[strings.TrimSpace(x.SOPInstanceUID)] = x.WarningReason
	}
	for _, x := range ans.Result.Failed {
		failed[strings.TrimSpace(x.SOPInstanceUID)] = x.FailureReason
	}
	var again []int
	for _, idx := range opened {
		u := st.Files[idx].SOPInstanceUID
		if w, ok := stored[u]; ok {
			r := FileResult{Outcome: Stored}
			if w != 0 {
				r = FileResult{Outcome: Warned, Reason: w, Detail: WarningWords(w)}
			}
			s.settle(study, []int{idx}, r)
			continue
		}
		if f, ok := failed[u]; ok {
			r := FileResult{Outcome: Refused, Reason: f, Detail: FailureWords(f)}
			if f == reasonDropped {
				r.Outcome = Dropped
			}
			s.settle(study, []int{idx}, r)
			continue
		}
		again = append(again, idx)
	}
	return attempt{again: again}
}

// refusalWords is the start of the server's own words for a refusal, on
// one line, for the detail: at most 200 characters, but the message of an
// error the API answers (a JSON object with one) up to 400.
func refusalWords(body string) string {
	most := 200
	var said struct {
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(body), &said) == nil && said.Message != "" {
		body, most = said.Message, 400
	}
	body = strings.Join(strings.Fields(body), " ")
	if body == "" {
		return ""
	}
	if len(body) > most {
		cut := most
		for cut > 0 && !utf8.RuneStart(body[cut]) {
			cut--
		}
		body = body[:cut] + "..."
	}
	return ": " + body
}

// reasonDropped (D001H) is the archive's own Failure Reason for an instance
// a rule of the receiver drops; the standard leaves the number to a server
// that has a reason of its own (PS3.18 I.2.2).
const reasonDropped = 0xD001

// FailureWords says a Failure Reason of a refused instance (PS3.18 Table
// I.2-2, PS3.4 Annex B) in words, with its number.
func FailureWords(code uint16) string {
	var w string
	switch {
	case code == 0x0110:
		w = "processing failure"
	case code == 0x0111:
		w = "duplicate SOP instance: the archive holds this instance as another file, or under another study or series; the file is held in quarantine"
	case code == 0x0112:
		w = "no such object instance"
	case code == 0x0117:
		w = "invalid object instance"
	case code == 0x0122:
		w = "SOP class not supported"
	case code == 0x0124:
		w = "not authorized"
	case code == 0xC122:
		w = "transfer syntax not supported"
	case code == reasonDropped:
		w = "dropped by a rule of the receiver: not stored, and sending it again changes nothing"
	case code&0xFF00 == 0xA700:
		w = "refused, out of resources: the archive cannot take it now, or it is larger than the receiver takes; send it again later"
	case code&0xFF00 == 0xA900:
		w = "the file is not of the study the request named"
	case code&0xF000 == 0xC000:
		w = "the server cannot understand it as a DICOM file"
	default:
		w = "refused"
	}
	return fmt.Sprintf("%s (%04XH)", w, code)
}

// WarningWords says a Warning Reason of a stored instance (PS3.18 Table
// I.2-3) in words, with its number.
func WarningWords(code uint16) string {
	var w string
	switch code {
	case 0xB000:
		w = "stored with attributes coerced"
	case 0xB006:
		w = "stored with elements discarded"
	case 0xB007:
		w = "stored, though it does not match its SOP class"
	default:
		w = "stored with a warning"
	}
	return fmt.Sprintf("%s (%04XH)", w, code)
}
