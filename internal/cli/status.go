// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// newTenantStatus builds "tenant status".
func (a *app) newTenantStatus() *cobra.Command {
	return &cobra.Command{
		Use:   "status <tenant>",
		Short: "Show a tenant's state now: receivers, storages, jobs and senders",
		Long: `Show one tenant as it stands now, in one call: whether its database answers,
what its catalog holds, the receptions and jobs in progress by step and state,
each receiver with its health, each storage with its space, and each sender
with its health and the associations it holds open. The counts come from one
snapshot of the tenant's database; the receivers' and senders' health from the
server's memory, so they are shown also when the database does not answer.
Its Search line says whether a search can name every attribute now, or what is
still being filled for the files archived before (after an upgrade, the
instance rows; the server queues their backfill by itself).

It needs the reader role on the tenant. With --json the answer is the status
as the API gives it, the position of the tenant's event feed included, from
which "nopacs tenant watch" can follow what changes next.`,
		Example: `  nopacs tenant status lab1
  nopacs tenant status lab1 --json`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetStatusResponse, error) {
				return c.Monitor.GetStatus(ctx, &v1.GetStatusRequest{Scope: optionalScope(args[0])})
			})
			if err != nil {
				return err
			}
			if len(res.GetTenants()) == 0 {
				return fmt.Errorf("the server answered no status for tenant %s", output.Clean(args[0]))
			}
			var rd *readiness
			if !a.opts.json {
				rd = a.readReadiness(ctx, c, cmd, args[0], res.GetTenants()[0])
			}
			return messageOut(a, res, func(w io.Writer) error { return a.tenantStatusText(w, res.GetTenants()[0], rd) })
		}),
	}
}

// tenantStatusText writes one tenant's status: its labeled lines, then a
// table each of its receivers, storages and senders.
func (a *app) tenantStatusText(w io.Writer, st *v1.TenantStatus, rd *readiness) error {
	if rd != nil {
		if err := a.readyText(w, rd); err != nil {
			return err
		}
	}
	pairs := []output.Pair{
		{Label: "Tenant", Value: st.GetTenant()},
		{Label: "Database", Value: stateText(st.GetDatabaseState()) + " since " + a.when(st.GetDatabaseStateTime())},
	}
	if cn := st.GetCounts(); cn != nil {
		receptions := make([]string, 0, len(cn.GetReceptionsInProgress()))
		for _, r := range cn.GetReceptionsInProgress() {
			receptions = append(receptions, strconv.FormatInt(r.GetReceptions(), 10)+" "+output.ReceptionStep(r.GetStep()))
		}
		jobs := make([]string, 0, len(cn.GetJobsInProgress()))
		for _, j := range cn.GetJobsInProgress() {
			jobs = append(jobs, strconv.FormatInt(j.GetJobs(), 10)+" "+output.JobState(j.GetState()))
		}
		incoming := output.Human(cn.GetIncomingBytes())
		if st.GetIncomingLimitBytes() > 0 {
			incoming += " of " + output.Human(st.GetIncomingLimitBytes()) + " allowed"
		}
		catalog := fmt.Sprintf("%d patients, %d studies, %d series, %d instances", cn.GetPatients(), cn.GetStudies(), cn.GetSeries(), cn.GetInstances())
		if cn.GetCountsWithheld() {
			catalog = output.CountsWithheld
		}
		pairs = append(pairs,
			output.Pair{Label: "Catalog", Value: catalog},
			output.Pair{Label: "Receptions", Value: orNone(receptions, "none in progress")},
			output.Pair{Label: "Jobs", Value: orNone(jobs, "none in progress")},
			output.Pair{Label: "Quarantined", Value: nounCount(cn.GetQuarantinedFiles(), "file", "files") + ", " + output.Human(cn.GetQuarantinedBytes())},
			output.Pair{Label: "Incoming", Value: incoming})
	} else {
		pairs = append(pairs, output.Pair{Label: "Counts", Value: "unknown: the tenant's database did not answer"})
	}
	if warn := output.QuarantineWarning(st.GetQuarantine()); warn != "" {
		pairs = append(pairs, output.Pair{Label: "Warning", Value: warn})
	}
	pairs = append(pairs, quotaPairs(st.GetQuota())...)
	if rd != nil {
		for _, r := range rd.receivers {
			if rc := r.GetRefusedLately(); rc != nil {
				pairs = append(pairs, output.Pair{Label: "Refused lately", Value: output.Clean(r.GetName()) + ": " + a.refusedText(st.GetTenant(), r.GetName(), rc)})
			}
		}
		for _, warn := range identifyingWarnings(rd.receivers) {
			pairs = append(pairs, output.Pair{Label: "Warning", Value: warn})
		}
		if rd.search != nil {
			pairs = append(pairs, output.Pair{Label: "Search", Value: searchState(st.GetTenant(), rd.search)})
		}
	}
	if err := output.Details(w, a.style(), pairs); err != nil {
		return err
	}
	var receivers, storages, senders [][]string
	for _, r := range st.GetReceivers() {
		callers := "listed"
		if r.GetAnyCaller() {
			callers = "any"
		}
		port, store, prof := "-", "-", "-"
		if rd != nil {
			callers = callersWord(rd.receivers, r.GetReceiver(), callers)
			port, store, prof = receiverFacts(rd.receivers, r.GetReceiver())
		}
		receivers = append(receivers, []string{r.GetReceiver(), output.ReceiverHealth(r.GetHealth()), port, store, prof, callers})
	}
	for _, s := range st.GetStorages() {
		free := "unknown"
		if s.FreeBytes != nil {
			free = output.Human(s.GetFreeBytes())
		}
		capacity := "-"
		if s.GetCapacityBytes() > 0 {
			capacity = output.Human(s.GetCapacityBytes())
		}
		used := output.Human(s.GetUsedBytes())
		if s.GetCountsWithheld() {
			used, free = output.Withheld, output.Withheld
		}
		storages = append(storages, []string{s.GetStorage(), used, free, capacity, yesNo(s.GetNearlyFull())})
	}
	for _, s := range st.GetSenders() {
		senders = append(senders, []string{s.GetSender(), output.SenderHealth(s.GetHealth()), strconv.Itoa(int(s.GetOpenAssociations()))})
	}
	for _, t := range []struct {
		header []string
		rows   [][]string
		none   string
	}{
		{[]string{"RECEIVER", "HEALTH", "PORT", "STORAGE", "PROFILE", "CALLERS"}, receivers, "no receiver"},
		{[]string{"STORAGE", "USED", "FREE", "CAPACITY", "NEARLY FULL"}, storages, "no storage"},
		{[]string{"SENDER", "HEALTH", "OPEN"}, senders, "no sender"},
	} {
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
		if len(t.rows) == 0 {
			if _, err := fmt.Fprintln(w, t.none); err != nil {
				return err
			}
			continue
		}
		if err := output.Table(w, a.style(), t.header, t.rows); err != nil {
			return err
		}
	}
	return nil
}

// orNone joins words with commas, or says none.
func orNone(words []string, none string) string {
	if len(words) == 0 {
		return none
	}
	return strings.Join(words, ", ")
}

// receiverFacts returns a receiver's port, storage and de-identification as a
// table shows them, or dashes when the receivers were not listed.
func receiverFacts(receivers []*v1.Receiver, name string) (port, storage, profile string) {
	port, storage, profile = "-", "-", "-"
	for _, r := range receivers {
		if r.GetName() != name {
			continue
		}
		if d := r.GetDimse(); d != nil {
			port = strconv.Itoa(int(d.GetPort()))
		}
		return port, output.Dash(r.GetStorage()), receiverProfileText(r)
	}
	return port, storage, profile
}

// callersWord is word, but for a receiver whose callers say more: "none" for
// a DICOM listener that lists nobody, and a dash for one that takes no
// connection (an import, a job's).
func callersWord(receivers []*v1.Receiver, name, word string) string {
	for _, r := range receivers {
		if r.GetName() != name {
			continue
		}
		switch {
		case r.GetDimse() != nil && !r.GetDimse().GetAnyCaller() && len(r.GetDimse().GetAllowedCallers().GetRules()) == 0:
			return "none"
		case r.GetDimse() == nil && r.GetStow() == nil:
			return "-"
		}
	}
	return word
}

// receiverProfileText names the profile version a receiver runs, "as
// received" for one that archives without de-identifying, or a dash.
func receiverProfileText(r *v1.Receiver) string {
	switch {
	case r.GetProfile() != nil:
		return r.GetProfile().GetName() + "@" + strconv.Itoa(int(r.GetProfile().GetVersion()))
	case r.GetAsReceived() != nil:
		return "as received"
	}
	return "-"
}
