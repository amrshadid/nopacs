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
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newSession builds the session noun.
func (a *app) newSession() *cobra.Command {
	return group("session", "Show a session, and how its study arrived",
		`A session is one study of one subject; "session show" shows its catalog row
with its counts. Its study arrives in one or more
arrivals: the files that came together, ended when the sender went quiet for the
receiver's quiet period. A later file of the same study starts another arrival.
Every command takes the tenant first and needs the reader role on the tenant; a
key that sees only masked values may use them, since they show labels and counts
only.`,
		a.newSessionShow(), a.newSessionIngest())
}

// sessionPath reads a session given as <subject>/<session>.
func sessionPath(arg string) (subject, session string, err error) {
	ref, err := splitRef(arg, 2, 2, "a session: use <subject>/<session>")
	if err != nil {
		return "", "", err
	}
	for _, p := range ref {
		if err := label.Check(p); err != nil {
			return "", "", fault.New(fault.Invalid, fmt.Sprintf("%q is not a label: %s", output.Clean(p), err))
		}
	}
	return ref[0], ref[1], nil
}

// newSessionIngest builds "session ingest".
func (a *app) newSessionIngest() *cobra.Command {
	return &cobra.Command{
		Use:   "ingest <tenant> <subject>/<session>",
		Short: "List every arrival of a session, with its step and what it brought",
		Long: `List every arrival of a session, the earliest first: its reception, its step, its
counts, and what it brought, the scans it archived into and the files it
quarantined by reason. It is what the session_settled event says, read at any
time: a platform that missed the event, or started after it, reads the same
facts here. "Settled" means quiet, not whole: a sender that pauses past the
receiver's quiet period makes another arrival.

The session is found by its present labels; its arrivals are those of its study.
An arrival that failed before anything was archived has no session to name: find
it with "reception list --step failed".`,
		Example: `  nopacs session ingest lab1 sub-01/ses-01
  nopacs session ingest lab1 sub-01/ses-01 --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			subject, session, err := sessionPath(args[1])
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetSessionIngestResponse, error) {
				return c.Receptions.GetSessionIngest(ctx, &v1.GetSessionIngestRequest{Tenant: args[0], SubjectLabel: subject, SessionLabel: session})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error { return a.writeIngest(w, res) })
		}),
	}
}

// writeIngest writes a session's arrivals for a person: a table of them, then
// each one's scans and quarantined files.
func (a *app) writeIngest(w io.Writer, res *v1.GetSessionIngestResponse) error {
	rows := make([][]string, 0, len(res.GetArrivals()))
	for _, r := range res.GetArrivals() {
		cn := r.GetCounts()
		rows = append(rows, []string{
			strconv.Itoa(int(r.GetArrival())), r.GetReception(), output.ReceptionStep(r.GetStep()),
			strconv.FormatInt(cn.GetFilesReceived(), 10), strconv.FormatInt(cn.GetFilesArchived(), 10),
			strconv.FormatInt(cn.GetFilesDuplicate(), 10), strconv.FormatInt(cn.GetFilesQuarantined(), 10),
			strconv.Itoa(len(r.GetSummary().GetScans())), a.when(r.GetStartTime()), a.whenOr(r.GetEndTime(), "-"),
		})
	}
	if err := output.Table(w, a.style(), []string{"ARRIVAL", "RECEPTION", "STEP", "RECEIVED", "ARCHIVED", "DUPLICATE", "QUARANTINED", "SCANS", "STARTED", "ENDED"}, rows); err != nil {
		return err
	}
	for _, r := range res.GetArrivals() {
		s := r.GetSummary()
		if len(s.GetScans()) == 0 && len(s.GetQuarantined()) == 0 && r.GetFailure() == "" {
			continue
		}
		if _, err := fmt.Fprintf(w, "\nArrival %d (%s):\n", r.GetArrival(), r.GetReception()); err != nil {
			return err
		}
		if r.GetFailure() != "" {
			if _, err := fmt.Fprintf(w, "  failed: %s\n", output.Clean(r.GetFailure())); err != nil {
				return err
			}
		}
		for _, sc := range s.GetScans() {
			if _, err := fmt.Fprintf(w, "  scan %s: %d instances now, %d bytes\n", output.Clean(sc.GetLabel()), sc.GetInstancesArchivedNow(), sc.GetBytes()); err != nil {
				return err
			}
		}
		if s.GetScansTruncated() {
			if _, err := fmt.Fprintln(w, "  (only the first scans are listed)"); err != nil {
				return err
			}
		}
		for _, q := range s.GetQuarantined() {
			if _, err := fmt.Fprintf(w, "  quarantined for %s: %d files\n", enumWord(q.GetCode().String(), "QUARANTINE_REASON_"), q.GetFiles()); err != nil {
				return err
			}
		}
	}
	if res.GetArrivalsTruncated() {
		if _, err := fmt.Fprintln(w, "\n(only the first arrivals are listed)"); err != nil {
			return err
		}
	}
	state := "every arrival has ended"
	if !res.GetSettled() {
		state = "an arrival is still in progress"
	}
	_, err := fmt.Fprintln(w, "\n"+strings.ToUpper(state[:1])+state[1:]+".")
	return err
}
