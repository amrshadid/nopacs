// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// maxBulkFiles bounds how many files one "--all" decides: every id is held
// in memory while the files are listed, and the person confirms a count
// they can take in. More than that is narrowed with the filters.
const maxBulkFiles = 100000

// bulkPage is the page size a bulk decision lists with: the contract's most.
const bulkPage = 1000

// bulkFailureRun is how many files in a row may fail with an error that is
// not a refusal before the command stops: a server that fails every call
// is not asked for the rest of a hundred thousand.
const bulkFailureRun = 10

// bulkReasonKinds bounds the refusal reasons a summary lists, so a server
// whose messages differ per file cannot make a summary of a thousand lines.
const bulkReasonKinds = 20

// bulkProgressEvery is how many files are decided between the progress
// lines a command writes to standard error.
const bulkProgressEvery = 100

// bulkKind is one decision a command makes on many files: how it is worded
// and the call that decides one file.
type bulkKind struct {
	// verb and done word the decision: "release" and "released".
	verb, done string
	// effect says what the confirmed command does to n files of a tenant
	// that are in state ("held", "released" or "rejected"), for the
	// confirmation.
	effect func(n int, tenant, state string) string
	// decide asks the server to decide the file with the id.
	decide func(ctx context.Context, c *client.Client, cmd *cobra.Command, id string) error
	// server, when set, is the decision the server makes on every held
	// file the filter selects (DecideQuarantinedFiles), in calls of up to
	// 1000 files instead of one call a file; reason is the reason it
	// carries. Unset for a decision the server's bulk call does not take,
	// such as a release that names a storage or a profile version.
	server v1.QuarantineDecision
	reason string
}

// bulkRefusal is a reason the server gave for refusing files, and how many
// it refused for it.
type bulkRefusal struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

// bulkSummary is what a bulk decision did, as the command prints it and as
// --json answers it.
type bulkSummary struct {
	// Tenant is the tenant the files are of; Matched how many the filters
	// selected.
	Tenant  string `json:"tenant"`
	Matched int    `json:"matched"`
	// Done is the files decided, those already decided included, which the
	// server answers as they stand.
	Done int `json:"done"`
	// Refused are the files the server refused, by its reason, most first;
	// they were left as they were.
	Refused []bulkRefusal `json:"refused"`
	// Failed are the files whose call failed with an error that is not a
	// refusal.
	Failed int `json:"failed"`
	// NotDecided are the files the command did not decide because it
	// stopped; Stopped says why, empty when it did not stop.
	NotDecided int    `json:"notDecided"`
	Stopped    string `json:"stopped,omitempty"`
}

// refusedTotal returns how many files the server refused.
func (s bulkSummary) refusedTotal() int {
	n := 0
	for _, r := range s.Refused {
		n += r.Count
	}
	return n
}

// refuses reports whether the kind is a refusal of one file that leaves the
// others to be asked: the file is in a state the decision does not apply to,
// or is gone.
func refuses(k fault.Kind) bool {
	switch k {
	case fault.Precondition, fault.NotFound, fault.Conflict, fault.OutOfRange:
		return true
	}
	return false
}

// stops reports whether the kind says the next file would be answered the
// same: the server cannot be reached, will not know the caller, refuses the
// role, is overloaded, or finds the request itself wrong (a storage or
// profile named for every file). The command stops, and says how many it
// left.
func stops(k fault.Kind) bool {
	switch k {
	case fault.Unavailable, fault.Unauthenticated, fault.Denied, fault.Exhausted, fault.Invalid:
		return true
	}
	return false
}

// tenantStopped reports whether err, a precondition failure, says the tenant
// itself cannot be changed (moved to another installation, or fenced): every
// further file would be answered the same, so it is no refusal of one file.
func tenantStopped(err error) bool {
	reason, _ := client.ReasonOf(err)
	return reason == fault.ReasonTenantMoved || reason == fault.ReasonTenantFenced
}

// bulkIDs lists the ids of the files the request selects, newest first,
// with how many there are of each reason, and refuses past maxBulkFiles. A
// file that appears on two pages (one decided between the calls moves the
// pages) is counted once.
func (a *app) bulkIDs(ctx context.Context, c *client.Client, cmd *cobra.Command, req *v1.ListQuarantinedFilesRequest) ([]string, map[v1.QuarantineReason]int, error) {
	got := newBulkCollector()
	token := ""
	for {
		res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListQuarantinedFilesResponse, error) {
			return c.Quarantine.ListQuarantinedFiles(ctx, quarantinePage(req, bulkPage, token))
		})
		if err != nil {
			return nil, nil, err
		}
		for _, f := range res.GetFiles() {
			got.add(f)
		}
		if len(got.ids) > maxBulkFiles {
			return nil, nil, fault.New(fault.Invalid, fmt.Sprintf("more than %d files match; narrow the filters (--since, --until, --quarantine-reason, --from-receiver, --reception) and run the command again", maxBulkFiles))
		}
		if token = res.GetNextPageToken(); token == "" {
			return got.ids, got.byReason, nil
		}
	}
}

// bulkCollector gathers the files of the pages a bulk decision lists: each
// id once, in the order met, and how many there are of each reason.
type bulkCollector struct {
	ids      []string
	seen     map[string]bool
	byReason map[v1.QuarantineReason]int
}

// newBulkCollector returns an empty collector.
func newBulkCollector() *bulkCollector {
	return &bulkCollector{seen: map[string]bool{}, byReason: map[v1.QuarantineReason]int{}}
}

// add keeps f unless a file of its id was kept: a file on two pages (one the
// server moved between the calls) is decided once, so the summary's done
// count never passes its matched count.
func (b *bulkCollector) add(f *v1.QuarantinedFile) {
	if b.seen[f.GetId()] {
		return
	}
	b.seen[f.GetId()] = true
	b.ids = append(b.ids, f.GetId())
	b.byReason[f.GetReason()]++
}

// quarantineAll decides every file the filter selects in the tenant, each by
// the kind's own call for one file, after showing how many there are of each
// reason and asking for the tenant's name to be typed. The files are listed
// first and then decided, so a file the decision makes a new record of (a
// release whose cause remains is quarantined again) is not met again. It
// writes the summary, and returns an error when any file was refused or
// failed or the command stopped, so the exit status says so. An unset state
// is held: only a held file can be decided.
func (a *app) quarantineAll(ctx context.Context, cmd *cobra.Command, tenant string, f *quarantineFilter, yes bool, k bulkKind) error {
	req, err := f.request(a, tenant, v1.QuarantineState_QUARANTINE_STATE_HELD)
	if err != nil {
		return err
	}
	c, closeClient, err := a.open(cmd)
	if err != nil {
		return err
	}
	defer closeClient()
	ids, byReason, err := a.bulkIDs(ctx, c, cmd, req)
	if err != nil {
		return err
	}
	sum := bulkSummary{Tenant: tenant, Matched: len(ids), Refused: []bulkRefusal{}}
	if len(ids) == 0 {
		return a.bulkOut(sum, k)
	}
	if !yes && !a.opts.json {
		if err := a.write(func(w io.Writer) error { return bulkReasons(w, a, byReason) }); err != nil {
			return err
		}
	}
	if err := a.confirmTypedNamed(yes, "the name of tenant", tenant, k.done, k.effect(len(ids), tenant, output.QuarantineState(req.GetState()))); err != nil {
		return err
	}
	if k.server != v1.QuarantineDecision_QUARANTINE_DECISION_UNSPECIFIED && req.GetState() == v1.QuarantineState_QUARANTINE_STATE_HELD {
		return a.decideOnServer(ctx, cmd, c, req, k, sum)
	}
	refused := map[string]int{}
	var stop error
	run := 0
	for i, id := range ids {
		if err := ctx.Err(); err != nil {
			stop = fault.Wrap(fault.Unavailable, err, "stopped: the command was interrupted")
			sum.NotDecided = len(ids) - i
			break
		}
		err := k.decide(ctx, c, cmd, id)
		kind := fault.KindOf(err)
		switch {
		case err == nil:
			sum.Done++
			run = 0
		case kind == fault.Precondition && tenantStopped(err):
			stop, sum.NotDecided = err, len(ids)-i
		case refuses(kind):
			refused[fault.Message(err)]++
			run = 0
		case stops(kind):
			stop, sum.NotDecided = err, len(ids)-i
		default:
			sum.Failed++
			if run++; run >= bulkFailureRun {
				stop, sum.NotDecided = err, len(ids)-i-1
			}
		}
		if stop != nil {
			break
		}
		if !a.opts.json && len(ids) > bulkProgressEvery && (i+1)%bulkProgressEvery == 0 {
			_, _ = fmt.Fprintf(a.env.Stderr, "%d of %d files asked\n", i+1, len(ids))
		}
	}
	if stop != nil {
		sum.Stopped = fault.Message(stop)
	}
	sum.Refused = refusalList(refused)
	if err := a.bulkOut(sum, k); err != nil {
		return err
	}
	switch {
	case stop != nil:
		return stop
	case sum.refusedTotal() > 0:
		return fault.New(fault.Precondition, fmt.Sprintf("%d of %d files were refused and left as they were; the summary says why", sum.refusedTotal(), sum.Matched))
	case sum.Failed > 0:
		return fault.New(fault.Internal, fmt.Sprintf("%d of %d files failed; the server's log says why", sum.Failed, sum.Matched))
	}
	return nil
}

// decideOnServer decides the held files req selects by the server's bulk
// call: a preview and its confirm, again while more files match, each
// round deciding up to 1000. A file the server refuses stays held and is
// met again by the next preview, so the rounds stop once one decides
// nothing new. It writes the summary and returns an error when any file
// was refused, as the per-file loop does.
func (a *app) decideOnServer(ctx context.Context, cmd *cobra.Command, c *client.Client, req *v1.ListQuarantinedFilesRequest, k bulkKind, sum bulkSummary) error {
	filter := &v1.ListQuarantinedFilesRequest{Reason: req.GetReason(), Receiver: req.GetReceiver(), Reception: req.GetReception(),
		StartTime: req.GetStartTime(), EndTime: req.GetEndTime(), StudyInstanceUid: req.GetStudyInstanceUid(), SopInstanceUid: req.GetSopInstanceUid()}
	refusedBy := map[string]string{}
	var stop error
	for range maxBulkFiles/bulkPage + 1 {
		if err := ctx.Err(); err != nil {
			stop = fault.Wrap(fault.Unavailable, err, "stopped: the command was interrupted")
			break
		}
		ask := &v1.DecideQuarantinedFilesRequest{Tenant: req.GetTenant(), Filter: filter, Decision: k.server, Reason: k.reason, ValidateOnly: true}
		pv, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.DecideQuarantinedFilesResponse, error) {
			return c.Quarantine.DecideQuarantinedFiles(ctx, ask)
		})
		if err != nil {
			stop = err
			break
		}
		if pv.GetFiles() == 0 {
			break
		}
		ask.ValidateOnly, ask.Confirm = false, pv.GetConfirm()
		res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.DecideQuarantinedFilesResponse, error) {
			return c.Quarantine.DecideQuarantinedFiles(ctx, ask)
		})
		if fault.KindOf(err) == fault.Precondition && !tenantStopped(err) {
			// Files changed between the preview and its confirm: preview
			// again.
			continue
		}
		if err != nil {
			stop = err
			break
		}
		sum.Done += int(res.GetDecided())
		fresh := 0
		for _, f := range res.GetFailures() {
			if _, seen := refusedBy[f.GetId()]; !seen {
				fresh++
			}
			refusedBy[f.GetId()] = f.GetMessage()
		}
		if !res.GetMore() || (res.GetDecided() == 0 && fresh == 0) {
			break
		}
	}
	refused := map[string]int{}
	for _, m := range refusedBy {
		refused[m]++
	}
	sum.Refused = refusalList(refused)
	if stop != nil {
		sum.Stopped = fault.Message(stop)
		if sum.NotDecided = sum.Matched - sum.Done - len(refusedBy); sum.NotDecided < 0 {
			sum.NotDecided = 0
		}
	}
	if err := a.bulkOut(sum, k); err != nil {
		return err
	}
	switch {
	case stop != nil:
		return stop
	case sum.refusedTotal() > 0:
		return fault.New(fault.Precondition, fmt.Sprintf("%d of %d files were refused and left as they were; the summary says why", sum.refusedTotal(), sum.Matched))
	}
	return nil
}

// refusalList returns the refusals by reason, most first and the reasons of
// a count in alphabetical order, with the reasons past bulkReasonKinds
// counted together as "other reasons".
func refusalList(refused map[string]int) []bulkRefusal {
	out := make([]bulkRefusal, 0, len(refused))
	for reason, n := range refused {
		out = append(out, bulkRefusal{Reason: reason, Count: n})
	}
	slices.SortFunc(out, func(x, y bulkRefusal) int {
		if x.Count != y.Count {
			return y.Count - x.Count
		}
		switch {
		case x.Reason < y.Reason:
			return -1
		case x.Reason > y.Reason:
			return 1
		}
		return 0
	})
	if len(out) > bulkReasonKinds {
		rest := 0
		for _, r := range out[bulkReasonKinds:] {
			rest += r.Count
		}
		out = append(out[:bulkReasonKinds], bulkRefusal{Reason: "other reasons", Count: rest})
	}
	return out
}

// bulkReasons writes how many files of each reason are about to be decided.
func bulkReasons(w io.Writer, a *app, byReason map[v1.QuarantineReason]int) error {
	reasons := make([]v1.QuarantineReason, 0, len(byReason))
	for r := range byReason {
		reasons = append(reasons, r)
	}
	slices.SortFunc(reasons, func(x, y v1.QuarantineReason) int {
		if byReason[x] != byReason[y] {
			return byReason[y] - byReason[x]
		}
		return int(x) - int(y)
	})
	rows := make([][]string, 0, len(reasons))
	for _, r := range reasons {
		rows = append(rows, []string{output.QuarantineReason(r), strconv.Itoa(byReason[r])})
	}
	return output.Table(w, a.style(), []string{"REASON", "FILES"}, rows)
}

// bulkOut writes a bulk decision's summary: the JSON document with --json,
// and otherwise what was done, what was refused and why, and what was left.
func (a *app) bulkOut(s bulkSummary, k bulkKind) error {
	if a.opts.json {
		return a.write(func(w io.Writer) error { return output.JSONValue(w, s) })
	}
	return a.write(func(w io.Writer) error {
		if s.Matched == 0 {
			_, err := fmt.Fprintf(w, "no quarantined file of tenant %s matches; nothing was %s\n", output.Clean(s.Tenant), k.done)
			return err
		}
		if _, err := fmt.Fprintf(w, "%s %d of %d files of tenant %s\n", k.done, s.Done, s.Matched, output.Clean(s.Tenant)); err != nil {
			return err
		}
		if n := s.refusedTotal(); n > 0 {
			if _, err := fmt.Fprintf(w, "refused %d, left as they were:\n", n); err != nil {
				return err
			}
			for _, r := range s.Refused {
				if _, err := fmt.Fprintf(w, "  %d  %s\n", r.Count, output.Clean(r.Reason)); err != nil {
					return err
				}
			}
		}
		if s.Failed > 0 {
			if _, err := fmt.Fprintf(w, "failed %d: the server answered with an error that is not a refusal\n", s.Failed); err != nil {
				return err
			}
		}
		if s.NotDecided > 0 {
			_, err := fmt.Fprintf(w, "not asked %d: stopped (%s); the files not asked are still held, so run the command again to go on\n",
				s.NotDecided, output.Clean(s.Stopped))
			return err
		}
		return nil
	})
}

// refuseFilterWithoutAll refuses a filter flag given to a command that
// decides one file: the filters select files for --all, and a filter beside
// an id would be taken for a check that the file matches, which it is not.
func refuseFilterWithoutAll(cmd *cobra.Command, names ...string) error {
	for _, n := range names {
		if cmd.Flags().Changed(n) {
			return fault.New(fault.Invalid, fmt.Sprintf("--%s selects files for --all; a file named by its id is decided without a filter", n))
		}
	}
	return nil
}

// bulkArgs checks the arguments of a decision command that takes a file's id
// or --all: --all with the tenant alone, an id with no --all.
func bulkArgs(cmd *cobra.Command, args []string, all bool) error {
	switch {
	case all && len(args) != 1:
		return fault.New(fault.Invalid, "--all decides every file the filters select: give the tenant alone, with no file's id")
	case !all && len(args) != 2:
		return fault.New(fault.Invalid, fmt.Sprintf("wrong number of arguments (want the tenant and the file's id, or the tenant with --all, got %d); usage: %s", len(args), cmd.UseLine()))
	}
	return nil
}
