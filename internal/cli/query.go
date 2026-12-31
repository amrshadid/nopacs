// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newQuery builds "node query".
func (a *app) newQuery() *cobra.Command {
	var level string
	var fields, hide []string
	var limit int64
	cmd := &cobra.Command{
		Use:   "query <tenant> <node> ['<condition>'] [--level study|series|image] [--fields K,...] [--limit N] [--hide K,...]",
		Short: "Ask a node which studies, series or instances match; its answers are original values",
		Long: `Ask one of the tenant's nodes which studies, series or instances match a
condition, and show the matches as the node answers them: original values, the
node's own names and identifiers, never de-identified. They are shown to you
and kept nowhere: not stored, logged, put in an event or in the audit, whose
entry names the node, the level, the tags asked and the count. This needs the
operator role on the tenant, and a masked key is refused.

The condition is the language of routing and search, restricted to what a
query identifier can say (PS3.4 C.2.2.2): an "and" of attributes, each with
"=" or "==", "in" (UIDs or codes), ">=", "<=" or "between" on a date or time,
"like" (wildcards * and ?), or "present" (asked for, matching every value).
"or", "not" and catalog fields are refused, with the attribute named. A SERIES
query names its study with StudyInstanceUID ==, an IMAGE query its series too.
A DICOMweb node is asked the same keys as QIDO-RS parameters.

--fields asks for more attributes, by keyword; --hide blanks attributes in
the table and the JSON (the matches still came to this machine).`,
		Example: `  nopacs node query lab1 pacs 'PatientID == "P-0042" and StudyDate >= 2024-01-01'
  nopacs node query lab1 pacs 'ModalitiesInStudy in ("CT", "MR") and StudyDate between 2024-01-01 and 2024-03-31' --limit 50
  nopacs node query lab1 pacs 'StudyInstanceUID == "1.2.3"' --level series
  nopacs node query lab1 pacs 'PatientName like "DOE^*"' --hide PatientName --json`,
		Args: rangeArgs(2, 3),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			req := &v1.QueryRequest{Tenant: args[0], Node: args[1], Fields: fields}
			if len(args) == 3 {
				req.Condition = args[2]
			}
			if level != "" {
				l, err := parseEnum[v1.QueryLevel]("level", level, v1.QueryLevel_name, "QUERY_LEVEL_")
				if err != nil {
					return err
				}
				req.Level = l
			}
			var err error
			if cmd.Flags().Changed("limit") {
				if req.Limit, err = boundedInt32("limit", limit, 1, 10000); err != nil {
					return err
				}
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			out := &v1.QueryResponse{}
			if err := c.Query(ctx, req, func(m *v1.QueryResponse) error {
				for _, match := range m.GetMatches() {
					hideIn(match, hide)
				}
				out.Matches = append(out.Matches, m.GetMatches()...)
				if m.GetLast() {
					out.Last, out.Total, out.Truncated, out.KeysNotSupported = true, m.GetTotal(), m.GetTruncated(), m.GetKeysNotSupported()
				}
				return nil
			}); err != nil {
				return err
			}
			return messageOut(a, out, func(w io.Writer) error { return queryTable(w, a, out) })
		}),
	}
	cmd.Flags().StringVar(&level, "level", "", "the level asked: study (default), series or image")
	enumCompletion(cmd, "level", v1.QueryLevel_name, "QUERY_LEVEL_")
	cmd.Flags().StringSliceVar(&fields, "fields", nil, "more attributes to ask for, by keyword, separated by commas")
	cmd.Flags().StringSliceVar(&hide, "hide", nil, "attributes to blank in what is shown, by keyword, separated by commas")
	cmd.Flags().Int64Var(&limit, "limit", 0, "the most matches, from 1 to 10000 (default 1000); past it the query is canceled")
	return cmd
}

// hideIn blanks the attributes of m named by keyword.
func hideIn(m *v1.QueryMatch, hide []string) {
	for _, at := range m.GetAttributes() {
		if slices.ContainsFunc(hide, func(h string) bool { return strings.EqualFold(h, at.GetKeyword()) || strings.EqualFold(h, at.GetTag()) }) {
			at.Value = ""
		}
	}
}

// queryTable writes a node's matches as a table, one column per attribute
// any match carries, in tag order, then a line of how many and whether cut.
func queryTable(w io.Writer, a *app, out *v1.QueryResponse) error {
	var cols []string
	names := map[string]string{}
	for _, m := range out.GetMatches() {
		for _, at := range m.GetAttributes() {
			if _, ok := names[at.GetTag()]; !ok {
				cols = append(cols, at.GetTag())
				name := at.GetKeyword()
				if name == "" {
					name = at.GetTag()
				}
				names[at.GetTag()] = name
			}
		}
	}
	slices.Sort(cols)
	head := make([]string, len(cols))
	for i, t := range cols {
		head[i] = names[t]
	}
	rows := make([][]string, 0, len(out.GetMatches()))
	for _, m := range out.GetMatches() {
		row := make([]string, len(cols))
		for i, t := range cols {
			row[i] = "-"
			for _, at := range m.GetAttributes() {
				if at.GetTag() == t && at.GetValue() != "" {
					row[i] = output.Clean(at.GetValue())
				}
			}
		}
		rows = append(rows, row)
	}
	if len(rows) > 0 {
		if err := output.Table(w, a.style(), head, rows); err != nil {
			return err
		}
	}
	note := fmt.Sprintf("%d matches", out.GetTotal())
	if out.GetTruncated() {
		note += "; cut at the limit (--limit)"
	}
	if out.GetKeysNotSupported() {
		note += "; the node said some keys were not supported for some matches"
	}
	_, err := fmt.Fprintln(w, note)
	return err
}

// newRetrieve builds "node retrieve".
func (a *app) newRetrieve() *cobra.Command {
	var studyUIDs []string
	var fromQuery, reason, idempotencyKey string
	var verify, wait, dryRun bool
	var labels labelFlags
	cmd := &cobra.Command{
		Use:   "retrieve <tenant> <node> (--study UID ... | --from-query '<condition>' | --labels FILE) --reason TEXT [--patient-label LABEL [--study-label LABEL]] [--verify-instances] [--dry-run] [--wait] [--idempotency-key KEY]",
		Short: "Pull whole studies in from a node, as a job",
		Long: `Pull whole studies in from one of the tenant's nodes, as a job (kind
retrieve) of one unit per study, at most the node's max associations at once.
The studies are those named by --study, the node's Study Instance UIDs, or
those a STUDY-level query of --from-query matches now (at most 1000).

A DICOM node retrieves by C-MOVE to the tenant's DIMSE receiver, or by C-GET; a
DICOMweb node by WADO-RS. Every file comes in through the node's receiver, so
routing, de-identification, quarantine and checksums apply. Each study waits
until its receptions end (the receiver's quiet period), then what arrived is
counted; --verify-instances also asks the node for each study's instances and
lists, by archived UID, those the catalog does not hold. "job report" shows
it study by study; "job watch" follows the job, and --wait follows it here,
with the exit codes of "job watch".

The receiver's naming rule makes the labels the studies are archived under,
unless they are given: --patient-label and --study-label for one study, or
--labels with a CSV file whose first line is
study_instance_uid,patient_label,study_label and which holds at most 200 studies:
split a longer one. The study label may be empty: the naming rule makes it, but
a study that has one already, waiting or archived, keeps it. The node's receiver
must accept given labels (--accept-given-labels). One label refused, such as one
another study has, refuses the whole pull, and names the line of the file. The
labels last as long as the pull waits. The file is read here; the server keeps
no list of the node's UIDs beside the labels. A label whose study does not
arrive waits, as a prepared study, until it expires or is removed with
"nopacs prepared study remove". --dry-run shows the labels by line and sends
nothing. Pulled again with the same labels, a study keeps them; with others it
is refused.

The originals the job asks for are kept sealed and deleted when it ends, so a
retrieve job is never retried: a new one asks again. Run again with the same
--idempotency-key after a lost answer, the command answers the job the first
run made instead of asking the node twice. Needs the operator role, never a
masked key.`,
		Example: `  nopacs node retrieve lab1 pacs --study 1.2.840.113619.2.55.3.4 --reason "second reading"
  nopacs node retrieve lab1 pacs --from-query 'PatientID == "P-0042"' --verify-instances --reason "trial intake" --wait
  nopacs node retrieve lab1 pacs --study 1.2.840.113619.2.55.3.4 --patient-label P-001 --study-label V1 --reason "trial intake"
  nopacs node retrieve lab1 pacs --labels labels.csv --reason "trial intake" --dry-run`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := checkReason(reason); err != nil {
				return err
			}
			given, err := labels.read(cmd, studyUIDs)
			if err != nil {
				return err
			}
			if labels.file != "" && len(studyUIDs) == 0 && fromQuery == "" {
				for _, l := range given.labels {
					studyUIDs = append(studyUIDs, l.StudyUID)
				}
			}
			if (len(studyUIDs) == 0) == (fromQuery == "") {
				return fault.New(fault.Invalid, "name the studies with --study, a query with --from-query, or a file with --labels")
			}
			if dryRun {
				return a.retrievePlan(args[1], len(studyUIDs), given)
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			cursor := ""
			if wait {
				// The feed's place before the job is made, so no event of it
				// is missed.
				if cursor, err = a.feedCursor(ctx, c, cmd, args[0]); err != nil {
					return err
				}
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.RetrieveResponse, error) {
				return c.Nodes.Retrieve(ctx, &v1.RetrieveRequest{Tenant: args[0], Node: args[1], StudyInstanceUids: studyUIDs, Condition: fromQuery,
					VerifyInstances: verify, Reason: reason, IdempotencyKey: idempotencyKey,
					Labels: given.messages()})
			})
			if err != nil {
				return given.placed(err)
			}
			if wait {
				return a.followJob(ctx, c, cmd, args[0], res.GetJob().GetId(), cursor)
			}
			return messageOut(a, res, func(w io.Writer) error {
				if why := res.GetJob().GetReason(); why != "" {
					until := ""
					if u := res.GetJob().GetRetrieve().GetWaitsUntil(); u != nil {
						until = ", until " + a.when(u)
					}
					if _, err := fmt.Fprintf(w, "the studies are %s%s\n", output.Clean(why), until); err != nil {
						return err
					}
				}
				if n := res.GetLabeled(); n > 0 {
					if _, err := fmt.Fprintf(w, "%d of them will be archived under the labels given; a label whose study does not arrive waits until it expires: nopacs prepared study list %s\n",
						n, output.Clean(args[0])); err != nil {
						return err
					}
				}
				_, err := fmt.Fprintf(w, "retrieve %s is %s: %d studies from node %s\nfollow it with: nopacs job watch %s %s\nwhat arrived: nopacs job report %s %s\n",
					output.Clean(res.GetJob().GetId()), output.JobState(res.GetJob().GetState()), res.GetStudies(), output.Clean(args[1]),
					output.Clean(args[0]), output.Clean(res.GetJob().GetId()), output.Clean(args[0]), output.Clean(res.GetJob().GetId()))
				return err
			})
		}),
	}
	cmd.Flags().StringSliceVar(&studyUIDs, "study", nil, "a Study Instance UID as the node holds it; repeat, or separate by commas")
	cmd.Flags().StringVar(&fromQuery, "from-query", "", "a STUDY-level condition, as \"node query\" takes; the studies it matches now")
	cmd.Flags().StringVar(&reason, "reason", "", "why, in your own words, kept with the job (required)")
	cmd.Flags().BoolVar(&verify, "verify-instances", false, "ask the node for each study's instances and list those the catalog lacks")
	cmd.Flags().BoolVar(&wait, "wait", false, `follow the job until it ends, as "job watch" does, with its exit codes`)
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show how many studies would be pulled and the labels each line gives; nothing is sent and the node is not asked")
	labels.add(cmd)
	addIdempotencyKeyFlag(cmd, &idempotencyKey)
	cmd.MarkFlagsMutuallyExclusive("study", "from-query")
	cmd.MarkFlagsMutuallyExclusive("dry-run", "wait")
	return cmd
}

// retrieveJobPairs lists a retrieve job's own part as labeled values.
func (a *app) retrieveJobPairs(r *v1.RetrieveJob) []output.Pair {
	method := strings.ToLower(strings.TrimPrefix(r.GetMethod().String(), "NODE_RETRIEVE_METHOD_"))
	pairs := []output.Pair{
		{Label: "Pulls from", Value: "node " + output.Clean(r.GetNode()) + " by " + method},
		{Label: "Through", Value: "receiver " + output.Clean(r.GetReceiver())},
		{Label: "Studies", Value: strconv.FormatInt(r.GetStudies(), 10)},
		{Label: "Verifies instances", Value: strconv.FormatBool(r.GetVerifyInstances())},
		{Label: "Why", Value: output.Dash(output.Clean(r.GetReason()))},
	}
	if r.GetWaitsUntil() != nil {
		pairs = append(pairs, output.Pair{Label: "Waits until", Value: a.when(r.GetWaitsUntil())})
	}
	return pairs
}

// newJobReport builds "job report".
func (a *app) newJobReport() *cobra.Command {
	var l listFlags
	cmd := &cobra.Command{
		Use:   "report <tenant> <id>",
		Short: "Show what a job found: a retrieve job study by study, a send job's replaced instances",
		Long: `For a send job, show the replaced instances it sent and the revision each
send carried (an instance never replaced is not listed; none listed says so).
For a retrieve job, show its report, study by study: the study's archived UID and
where it was filed, what the node said it holds, what the node said it sent
(completed, failed, warning), and what arrived (received, archived, found the
same as held, quarantined by reason), and, with --verify-instances, the
instances the catalog does not hold, by archived UID. A study that differs
from what was expected is marked, with why. The report names nothing by an
original identifier.`,
		Example: "  nopacs job report lab1 job_3Tq9",
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			var job *v1.Job
			var isSend bool
			// A page holds studies (a retrieve job's report) or revisions (a
			// send job's); the first answer says which.
			items, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]proto.Message, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetJobReportResponse, error) {
					return c.Jobs.GetJobReport(ctx, &v1.GetJobReportRequest{Tenant: args[0], Id: args[1], PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				job = res.GetJob()
				var page []proto.Message
				if res.GetSend() != nil {
					isSend = true
					for _, r := range res.GetSend().GetRevisions() {
						page = append(page, r)
					}
					return page, res.GetNextPageToken(), nil
				}
				for _, s := range res.GetRetrieve().GetStudies() {
					page = append(page, s)
				}
				return page, res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			if isSend {
				revisions := make([]*v1.SentRevision, 0, len(items))
				for _, it := range items {
					revisions = append(revisions, it.(*v1.SentRevision))
				}
				return a.sendReport(job, revisions, more)
			}
			studyUIDs := make([]*v1.RetrieveStudyReport, 0, len(items))
			for _, it := range items {
				studyUIDs = append(studyUIDs, it.(*v1.RetrieveStudyReport))
			}
			return listOut(a, "studies", studyUIDs, more, func() error {
				return a.write(func(w io.Writer) error { return a.reportTable(w, job, studyUIDs) })
			})
		}),
	}
	l.add(cmd)
	return cmd
}

// sendReport shows what a send job's sends carried of the instances that were
// replaced: the revision of each, as the server lists them. A job that sent no
// replaced instance says so, and where the job's own counts are.
func (a *app) sendReport(job *v1.Job, revisions []*v1.SentRevision, more bool) error {
	empty := "job " + output.Clean(job.GetId()) + " sent no replaced instance; \"job show\" has its counts"
	return listOutAs(a, "revisions", empty, revisions, more, func() error {
		rows := make([][]string, 0, len(revisions))
		for _, r := range revisions {
			uid := output.Dash(output.Clean(r.GetSopInstanceUid()))
			if r.GetWithheld() {
				uid = "(withheld from a masked key)"
			}
			rows = append(rows, []string{uid, strconv.Itoa(int(r.GetRevision()))})
		}
		return a.write(func(w io.Writer) error {
			if _, err := fmt.Fprintf(w, "job %s is %s; the replaced instances it sent:\n", output.Clean(job.GetId()), output.JobState(job.GetState())); err != nil {
				return err
			}
			return output.Table(w, a.style(), []string{"INSTANCE", "REVISION SENT"}, rows)
		})
	})
}

// reportTable writes a retrieve job's state and its studies as a table, and
// each study's detail, files of another study refused, what a masked key
// is not shown, quarantine reasons and missing instances under it.
func (a *app) reportTable(w io.Writer, job *v1.Job, studyUIDs []*v1.RetrieveStudyReport) error {
	if _, err := fmt.Fprintf(w, "job %s is %s", output.Clean(job.GetId()), output.JobState(job.GetState())); err != nil {
		return err
	}
	if job.GetReason() != "" {
		if _, err := fmt.Fprintf(w, ": %s", output.Clean(job.GetReason())); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	num := func(n int64) string { return strconv.FormatInt(n, 10) }
	rows := make([][]string, 0, len(studyUIDs))
	for _, s := range studyUIDs {
		expected := "?"
		if s.GetExpected() >= 0 {
			expected = num(s.GetExpected())
		}
		filed := "-"
		if s.GetPatientLabel() != "" {
			filed = output.Clean(s.GetPatientLabel()) + "/" + output.Clean(s.GetStudyLabel())
		}
		mark := ""
		if s.GetDiffers() {
			mark = "differs"
		}
		state := strings.ToLower(strings.TrimPrefix(s.GetState().String(), "RETRIEVE_STUDY_STATE_"))
		rows = append(rows, []string{strconv.Itoa(int(s.GetUnit())), state, output.Dash(output.Clean(s.GetArchivedStudyInstanceUid())), filed, expected,
			num(s.GetNodeCompleted()) + "/" + num(s.GetNodeFailed()) + "/" + num(s.GetNodeWarning()),
			num(s.GetReceived()), num(s.GetArchived()), num(s.GetDuplicate()), num(s.GetQuarantined()), num(int64(len(s.GetMissingInstanceUids())) + s.GetMissingNotListed()),
			mark})
	}
	if err := output.Table(w, a.style(), []string{"UNIT", "STATE", "ARCHIVED STUDY UID", "FILED AS", "EXPECTED", "NODE SENT/FAILED/WARNED",
		"RECEIVED", "ARCHIVED", "DUPLICATE", "QUARANTINED", "MISSING", ""}, rows); err != nil {
		return err
	}
	for _, s := range studyUIDs {
		if s.GetDetail() != "" {
			if _, err := fmt.Fprintf(w, "study %d: %s\n", s.GetUnit(), output.Clean(s.GetDetail())); err != nil {
				return err
			}
		}
		if s.GetDropped() > 0 {
			if _, err := fmt.Fprintf(w, "study %d: %d files dropped by a discard rule of the receiver, not archived\n", s.GetUnit(), s.GetDropped()); err != nil {
				return err
			}
		}
		if s.GetForeign() > 0 {
			if _, err := fmt.Fprintf(w, "study %d: %d files of another study refused\n", s.GetUnit(), s.GetForeign()); err != nil {
				return err
			}
		}
		if s.GetWithheld() {
			if _, err := fmt.Fprintf(w, "study %d: archived as received; its archived UID and missing instances are not shown to a masked key\n", s.GetUnit()); err != nil {
				return err
			}
		}
		for _, q := range s.GetQuarantinedByReason() {
			if _, err := fmt.Fprintf(w, "study %d: %d quarantined as %s\n", s.GetUnit(), q.GetFiles(),
				strings.ToLower(strings.TrimPrefix(q.GetReason().String(), "QUARANTINE_REASON_"))); err != nil {
				return err
			}
		}
		for _, u := range s.GetMissingInstanceUids() {
			if _, err := fmt.Fprintf(w, "study %d: missing %s\n", s.GetUnit(), output.Clean(u)); err != nil {
				return err
			}
		}
	}
	return nil
}
