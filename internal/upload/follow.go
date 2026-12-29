// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"slices"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// The bounds of following.
const (
	// DefaultPoll is how often the receptions are read again.
	DefaultPoll = 2 * time.Second
	// followMargin is how long, past the receiver's quiet period, the
	// receptions are followed after the last file was sent before the
	// follow gives up and reports what is still being handled: the
	// pipeline archives a study in moments once it is complete.
	followMargin = 10 * time.Minute
	// receptionPage is the receptions asked for in one page, the most
	// ListReceptions answers.
	receptionPage = 1000
	// receptionMargin is how many receptions past one for each study the
	// follow reads each time before it stops paging: a study sent in two
	// arrivals, or a reception reopened, takes more than one, and the
	// key filter keeps other keys' receptions out of the count.
	receptionMargin = 1000
	// maxHeldPages bounds the pages of a reception's held files read.
	maxHeldPages = 20
)

// Held is a file of a reception the server holds in quarantine.
type Held struct {
	// ID is the quarantine record's id.
	ID string `json:"id"`
	// Reason is the reason's word (QuarantineReason) and Words says it.
	Reason string `json:"reason"`
	Words  string `json:"words"`
	// Path is the file on this machine, when the record's SOP Instance UID
	// is one the upload sent; empty at a receiver that de-identifies,
	// whose records hold remapped UIDs.
	Path string `json:"path,omitempty"`
	// Show is the command that shows the record; Next says what to do.
	Show string `json:"show"`
	Next string `json:"next"`
	// Files, set only for a key that may not read the quarantine (an
	// uploader), is how many of the reception's files are held for Reason:
	// such a key is told a count by reason (GetReception's
	// quarantine_reasons), never a record, so ID, Path and Show are empty.
	Files int64 `json:"files,omitempty"`
}

// Reception is one reception the upload made, as the server tells it.
type Reception struct {
	ID string `json:"id"`
	// Receiver is the receiver it arrived at.
	Receiver string `json:"receiver"`
	// StudyUID is its Study Instance UID as received: one of the plan's at
	// a receiver that archives as received, a remapped one at a receiver
	// that de-identifies, empty for a masked key.
	StudyUID string `json:"studyInstanceUid,omitempty"`
	// Step is its step's word, and Ended says it reached an end (done,
	// quarantined or failed).
	Step  string `json:"step"`
	Ended bool   `json:"ended"`
	// The counts of its files.
	Received    int64 `json:"received"`
	Archived    int64 `json:"archived"`
	Duplicate   int64 `json:"duplicate"`
	Quarantined int64 `json:"quarantined"`
	// PatientLabel and StudyLabel are where it was filed, after
	// de-identification; empty until it is identified.
	PatientLabel string `json:"patientLabel,omitempty"`
	StudyLabel   string `json:"studyLabel,omitempty"`
	Storage      string `json:"storage,omitempty"`
	// Failure says why a failed reception failed.
	Failure string `json:"failure,omitempty"`
	// Held are its files in quarantine.
	Held []Held `json:"held"`
	// Started is when its first file arrived, by the server's clock.
	Started time.Time `json:"started"`
	// KeyIDs are the ids of the keys whose requests brought its files
	// (Reception.key_ids), used to tell the upload's own receptions from
	// another key's; not in the report.
	KeyIDs []string `json:"-"`
}

// FollowOptions are what Follow follows.
type FollowOptions struct {
	Tenant   string
	Receiver Receiver
	// Since is the server's clock before the upload's first file arrived
	// (Sent.Since): the receptions it opened started after it. A
	// reception still open from before (a study sent again within the
	// quiet period, or an earlier run cut part way) is found among those
	// in progress.
	Since time.Time
	// KeyID is the id of the key the upload sent with: only receptions
	// whose files that key brought (Reception.KeyIDs) are taken, so
	// another person's upload to the same receiver is never counted as
	// this one's. Empty takes every reception the rules below allow.
	KeyID string
	// Studies are the Study Instance UIDs of the studies a file of which
	// the server stored. At a receiver that archives as received, for a
	// key that is not masked, receptions are matched to them by UID and
	// any other reception is not the upload's; otherwise every reception
	// of the receiver the key brought files to is taken.
	Studies []string
	// MatchUID says receptions are matched by UID (see Studies).
	MatchUID bool
	// Paths maps a SOP Instance UID the upload sent to its file on this
	// machine, so a held file is named by its path where the record holds
	// the UID as sent.
	Paths map[string]string
	// Poll is how often the receptions are read; zero is DefaultPoll.
	Poll time.Duration
	// Timeout is how long to follow before giving up; zero is the
	// receiver's quiet period and ten minutes.
	Timeout time.Duration
	// OnUpdate, when set, is told the receptions after each reading.
	OnUpdate func([]Reception)
	// UntilFound ends the follow once every study has a reception, ended or
	// not: the server opens a reception as it handles a request, a moment
	// after answering it, so a caller that answers at once waits this long
	// to name them.
	UntilFound bool

	// test holds what a test changes.
	test followSeams
}

// followSeams are what a test of this package changes about a follow.
type followSeams struct {
	// wait waits d or until ctx ends; nil waits on a timer.
	wait func(ctx context.Context, d time.Duration) error
}

// Followed is what Follow found.
type Followed struct {
	Receptions []Reception `json:"receptions"`
	// TimedOut says the follow gave up with a reception still being
	// handled, or a study whose reception it never saw.
	TimedOut bool `json:"timedOut"`
}

// Follow reads the receiver's receptions since the upload began and those
// still in progress (ReceptionService.ListReceptions, by receiver, start
// time and in progress; one taken before and since gone from both lists is
// read again by id) until each study the upload stored has a reception and
// every reception taken has ended, or the timeout passes, and then reads
// each one's held files (QuarantineService.ListQuarantinedFiles, by
// reception; for a key the quarantine is refused to, such as an
// uploader's, their count by reason). Both need reader on the tenant, or
// the uploader role for the key's own receptions. A study sent in two arrivals
// (a pause past the quiet period) may be followed in its first only.
func Follow(ctx context.Context, cl *client.Client, o FollowOptions) (*Followed, error) {
	if o.Poll <= 0 {
		o.Poll = DefaultPoll
	}
	if o.Timeout <= 0 {
		o.Timeout = o.Receiver.QuietPeriod + followMargin
	}
	deadline := time.Now().Add(o.Timeout)
	want := map[string]bool{}
	for _, u := range o.Studies {
		want[u] = true
	}
	out := &Followed{}
	known := map[string]bool{}
	for {
		found, err := o.receptions(ctx, cl, known)
		if err != nil {
			return nil, err
		}
		var taken []Reception
		seen := map[string]bool{}
		for _, r := range found {
			if !o.takes(r, want) {
				continue
			}
			seen[r.StudyUID] = true
			known[r.ID] = true
			taken = append(taken, r)
		}
		slices.SortFunc(taken, func(a, b Reception) int { return a.Started.Compare(b.Started) })
		if o.OnUpdate != nil {
			o.OnUpdate(taken)
		}
		allEnded := true
		for _, r := range taken {
			allEnded = allEnded && r.Ended
		}
		complete := len(taken) >= len(want)
		if o.MatchUID {
			for u := range want {
				complete = complete && seen[u]
			}
		}
		if complete && (allEnded || o.UntilFound) {
			out.Receptions = taken
			break
		}
		if time.Now().After(deadline) {
			out.Receptions, out.TimedOut = taken, true
			break
		}
		if err := o.wait(ctx); err != nil {
			return nil, err
		}
	}
	for i := range out.Receptions {
		if !out.Receptions[i].Ended && out.Receptions[i].Quarantined == 0 {
			continue
		}
		held, err := heldOf(ctx, cl, o.Tenant, out.Receptions[i].ID, o.Paths)
		if fault.KindOf(err) == fault.Denied {
			held, err = heldReasons(ctx, cl, o.Tenant, out.Receptions[i].ID)
		}
		if err != nil {
			return nil, err
		}
		out.Receptions[i].Held = held
	}
	return out, nil
}

// heldReasons reads how many of a reception's files are held, by reason
// (GetReception's quarantine_reasons), for a key the quarantine is refused
// to, such as an uploader's, which may read its own receptions but no
// record of a held file.
func heldReasons(ctx context.Context, cl *client.Client, tenant, reception string) ([]Held, error) {
	res, err := client.Call(ctx, cl, "upload", func(ctx context.Context) (*v1.GetReceptionResponse, error) {
		return cl.Receptions.GetReception(ctx, &v1.GetReceptionRequest{Tenant: tenant, Id: reception})
	})
	if err != nil {
		return nil, err
	}
	out := []Held{}
	for _, r := range res.GetQuarantineReasons() {
		out = append(out, Held{
			Reason: r.GetReason().String(), Words: output.QuarantineReason(r.GetReason()), Files: r.GetFiles(),
			Next: "a reader of tenant " + output.Clean(tenant) + " reads the held files: nopacs quarantine list " + output.Clean(tenant) + " --reception " + output.Clean(reception),
		})
	}
	return out, nil
}

// wait waits one poll, or until ctx ends.
func (o FollowOptions) wait(ctx context.Context) error {
	if o.test.wait != nil {
		return o.test.wait(ctx, o.Poll)
	}
	t := time.NewTimer(o.Poll)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// takes says whether r is one of the upload's receptions: brought by its
// key, when the key is known, and of one of its studies, when receptions
// are matched by UID.
func (o FollowOptions) takes(r Reception, want map[string]bool) bool {
	if o.KeyID != "" && !slices.Contains(r.KeyIDs, o.KeyID) {
		return false
	}
	return !o.MatchUID || want[r.StudyUID]
}

// receptions reads the receiver's receptions that started at or after
// Since and those still in progress whatever their start, each once, only
// those of the key when KeyID is set (the server filters, so other keys'
// receptions take no place in the pages); a
// reception in known that neither list holds any more (one that started
// before Since and has since ended) is read again by its id, so a
// reception the follow took is never lost from it.
func (o FollowOptions) receptions(ctx context.Context, cl *client.Client, known map[string]bool) ([]Reception, error) {
	most := len(o.Studies) + receptionMargin
	since, err := listReceptions(ctx, cl, &v1.ListReceptionsRequest{Tenant: o.Tenant, Receiver: o.Receiver.Name, KeyId: o.KeyID,
		StartTime: timestamppb.New(o.Since)}, most)
	if err != nil {
		return nil, err
	}
	open, err := listReceptions(ctx, cl, &v1.ListReceptionsRequest{Tenant: o.Tenant, Receiver: o.Receiver.Name, KeyId: o.KeyID, InProgress: true}, most)
	if err != nil {
		return nil, err
	}
	var out []Reception
	have := map[string]bool{}
	for _, r := range append(since, open...) {
		if !have[r.ID] {
			have[r.ID] = true
			out = append(out, r)
		}
	}
	for id := range known {
		if have[id] {
			continue
		}
		res, err := client.Call(ctx, cl, "upload", func(ctx context.Context) (*v1.GetReceptionResponse, error) {
			return cl.Receptions.GetReception(ctx, &v1.GetReceptionRequest{Tenant: o.Tenant, Id: id})
		})
		if fault.KindOf(err) == fault.NotFound {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, receptionOf(res.GetReception()))
	}
	return out, nil
}

// listReceptions reads the receptions req asks for, newest first, page by
// page until none is left or most are read.
func listReceptions(ctx context.Context, cl *client.Client, req *v1.ListReceptionsRequest, most int) ([]Reception, error) {
	var out []Reception
	req.PageSize = receptionPage
	for len(out) < most {
		res, err := client.Call(ctx, cl, "upload", func(ctx context.Context) (*v1.ListReceptionsResponse, error) {
			return cl.Receptions.ListReceptions(ctx, req)
		})
		if err != nil {
			return nil, err
		}
		for _, r := range res.GetReceptions() {
			out = append(out, receptionOf(r))
		}
		if req.PageToken = res.GetNextPageToken(); req.PageToken == "" {
			break
		}
	}
	return out, nil
}

// receptionOf is a reception of the API as the upload tells it.
func receptionOf(r *v1.Reception) Reception {
	c := r.GetCounts()
	step := r.GetStep()
	return Reception{
		ID: r.GetId(), Receiver: r.GetReceiver(), StudyUID: r.GetStudyInstanceUid(), Step: output.ReceptionStep(step),
		Ended:    step == v1.ReceptionStep_RECEPTION_STEP_DONE || step == v1.ReceptionStep_RECEPTION_STEP_QUARANTINED || step == v1.ReceptionStep_RECEPTION_STEP_FAILED,
		Received: c.GetFilesReceived(), Archived: c.GetFilesArchived(), Duplicate: c.GetFilesDuplicate(), Quarantined: c.GetFilesQuarantined(),
		PatientLabel: r.GetPatientLabel(), StudyLabel: r.GetStudyLabel(), Storage: r.GetStorage(), Failure: r.GetFailure(),
		Held: []Held{}, Started: r.GetStartTime().AsTime(), KeyIDs: r.GetKeyIds(),
	}
}

// heldOf reads the files of a reception held in quarantine, each with the
// command that shows it and what to do next (output.QuarantineNext, the
// words the quarantine commands use).
func heldOf(ctx context.Context, cl *client.Client, tenant, reception string, paths map[string]string) ([]Held, error) {
	out := []Held{}
	token := ""
	for range maxHeldPages {
		res, err := client.Call(ctx, cl, "upload", func(ctx context.Context) (*v1.ListQuarantinedFilesResponse, error) {
			return cl.Quarantine.ListQuarantinedFiles(ctx, &v1.ListQuarantinedFilesRequest{Tenant: tenant, Reception: reception, PageSize: 100, PageToken: token})
		})
		if err != nil {
			return nil, err
		}
		for _, f := range res.GetFiles() {
			out = append(out, Held{
				ID: f.GetId(), Reason: f.GetReason().String(), Words: output.QuarantineReason(f.GetReason()),
				Path: paths[f.GetSopInstanceUid()],
				Show: "nopacs quarantine show " + output.Clean(tenant) + " " + output.Clean(f.GetId()),
				Next: output.QuarantineNext(tenant, f),
			})
		}
		if token = res.GetNextPageToken(); token == "" {
			break
		}
	}
	return out, nil
}

// Review reads one reception and its held files as the upload's report
// tells them (ReceptionService.GetReception and
// QuarantineService.ListQuarantinedFiles), for a person who comes back to
// an upload later.
func Review(ctx context.Context, cl *client.Client, tenant, id string) (Reception, error) {
	res, err := client.Call(ctx, cl, "upload", func(ctx context.Context) (*v1.GetReceptionResponse, error) {
		return cl.Receptions.GetReception(ctx, &v1.GetReceptionRequest{Tenant: tenant, Id: id})
	})
	if err != nil {
		return Reception{}, err
	}
	r := receptionOf(res.GetReception())
	held, err := heldOf(ctx, cl, tenant, id, nil)
	if err != nil {
		return Reception{}, err
	}
	r.Held = held
	return r, nil
}

// Recent reads the latest receptions of the tenant's STOW-RS receivers,
// newest first, at most limit: the uploads a person can come back to.
func Recent(ctx context.Context, cl *client.Client, tenant string, receivers []Receiver, limit int) ([]Reception, error) {
	var out []Reception
	for _, rc := range receivers {
		res, err := client.Call(ctx, cl, "upload", func(ctx context.Context) (*v1.ListReceptionsResponse, error) {
			return cl.Receptions.ListReceptions(ctx, &v1.ListReceptionsRequest{Tenant: tenant, Receiver: rc.Name, PageSize: int32(min(max(limit, 1), 100))}) // #nosec G115 -- bounded to 1..100.
		})
		if err != nil {
			return nil, err
		}
		for _, r := range res.GetReceptions() {
			out = append(out, receptionOf(r))
		}
	}
	slices.SortFunc(out, func(a, b Reception) int { return b.Started.Compare(a.Started) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
