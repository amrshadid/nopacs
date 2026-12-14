// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/download"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/mcp"
)

// toolSendData is the tool that sends archived data to a sender the tenant
// lists for masked keys.
const toolSendData = "send_data"

// mcpSendMaxTargets bounds the targets one send_data makes: one send job
// each, and the rows a search may give. A larger set is the person's to send
// from the command line (nopacs job create --from-search).
const mcpSendMaxTargets = 1000

// sendTools is the tool that sends to a listed destination.
func (t *mcpTools) sendTools() []mcp.Tool {
	return []mcp.Tool{{
		Name: toolSendData, Title: "Send data to a listed destination",
		Description: "Send archived data to one of the tenant's senders (another archive, a research platform) that an administrator listed for this key in the tenant's setting mask.send-to; every other sender is refused, and so is a listed sender marked allow-identified. What leaves is what the sender sends to anyone: the instances archived de-identified; any archived as received is refused by the sender and counted as refused, never sent, and this key never reads the files. Name the set by refs (each patient, patient/study or patient/study/series, by label, as list_patients, list_studies, list_series and search answer them) or by search, a condition of the search tool with level (series, study or patient), never both; one send job is made per ref or row, at most 1,000. A change takes two calls: the first answers the plan (the sender, patients, studies, series, files and bytes the key may read) and a confirm_token and sends nothing; show it to the person, and only if they approve call again with the same arguments and confirm_token (single-use, 5 minutes). Where the client can ask the person itself, the confirmed call also asks them in the client's window, and a decline sends nothing. A set that changed since the preview is refused and asks for a new preview. The answer holds the jobs' ids, never a value the mask withholds.",
		InputSchema: schema([]string{"tenant", "sender"}, schemaTenant,
			`"sender": {"type": "string", "description": "The sender to send to, as the tenant's setting mask.send-to lists it. Example: \"research\"."}`,
			`"refs": {"type": "array", "items": {"type": "string"}, "maxItems": 100, "description": "What to send, each patient[/study[/series]] by label. Example: [\"pat-01/stu-01\"]. Give refs or search."}`,
			`"search": {"type": "string", "description": "Send every row a search condition finds (written as in the search tool; read nopacs://guide/conditions). Give refs or search."}`,
			`"level": {"type": "string", "enum": ["series", "study", "patient"], "description": "With search: what each row is, series when not given; one send job per row."}`,
			`"confirm_token": {"type": "string", "description": "The confirm_token of this send's preview, given only after the person approved it. Leave it out to get the plan."}`),
		OutputSchema: outputSchema(boolMember("preview"), boolMember("sent"), textMember("tenant"), textMember("sender"), objectMember("plan"),
			arrayMember("jobs"), textMember("confirmToken"), textMember("expiresAt"), textMember("next")),
		OwnMembers: []string{"next", "confirmToken", "expiresAt"},
		Changes:    true, Idempotent: false,
		Timeout: mcpLongCall,
		Call:    t.sendData,
	}}
}

// sendAsk is a send as the assistant asked for it, checked.
type sendAsk struct {
	tenant, sender, search, level, confirm string
	refs                                   [][]string
}

// readSend reads and checks the arguments of send_data.
func readSend(args mcp.Args) (sendAsk, error) {
	var s sendAsk
	var err error
	if s.tenant, s.sender, err = tenantAnd(args, "sender"); err != nil {
		return s, err
	}
	if s.sender == "" {
		return s, mcpInvalid(`"sender" must name one of the tenant's senders, as its setting mask.send-to lists them`)
	}
	if s.search, err = mcpText(args, "search"); err != nil {
		return s, err
	}
	s.search = strings.TrimSpace(s.search)
	if s.level, err = mcpText(args, "level"); err != nil {
		return s, err
	}
	if s.confirm, err = mcpText(args, "confirm_token"); err != nil {
		return s, err
	}
	items, err := args.Strings("refs", 100, 256)
	if err != nil {
		return s, mcpInvalid("%s", err.Error())
	}
	for _, it := range items {
		ref, err := download.ParseRef(it)
		if err != nil {
			return s, mcpInvalid("%q: %s", "refs", fault.Message(err))
		}
		if len(ref) > 3 {
			return s, mcpInvalid(`"refs": %q names an instance; a send job sends a patient, a study or a series whole`, it)
		}
		s.refs = append(s.refs, ref)
	}
	switch {
	case len(s.refs) > 0 && s.search != "":
		return s, mcpInvalid(`give "refs" or "search", not both`)
	case len(s.refs) == 0 && s.search == "":
		return s, mcpInvalid(`name what to send: "refs" (patient[/study[/series]] by label) or "search" (a condition); list_series and search show what exists`)
	case s.level != "" && s.search == "":
		return s, mcpInvalid(`"level" says what a search lists: give "search" too`)
	}
	if s.search != "" {
		if s.level == "" {
			s.level = "series"
		}
		if s.level == "instance" {
			return s, mcpInvalid(`"level" is series, study or patient: a send job sends a series whole`)
		}
		if _, ok := searchLevels[s.level]; !ok {
			return s, mcpInvalid(`"level" is series, study or patient`)
		}
	}
	return s, nil
}

// sendChange is the change a token's MAC binds: the tool, the tenant, the
// sender and the set as asked. What the set came to is kept with the token
// (downloadSeen), so the confirmed call checks it again.
func sendChange(ask sendAsk) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s", ask.search, ask.level, strings.Join(sortedRefs(ask.refs), "\n"))
	return fmt.Sprintf("%s\n%s\n%s\n%s", toolSendData, ask.tenant, ask.sender, hex.EncodeToString(h.Sum(nil)))
}

// sendData answers send_data: the plan, or, with its token, the send.
func (t *mcpTools) sendData(ctx context.Context, args mcp.Args) (string, error) {
	ask, err := readSend(args)
	if err != nil {
		return "", err
	}
	opts, err := t.sendOptions(ctx, ask)
	if err != nil {
		return "", err
	}
	p, err := t.sendPlan(ctx, opts)
	if err != nil {
		return "", err
	}
	if ask.confirm == "" {
		return t.sendPreview(ask, opts, p)
	}
	_, err = t.redeemApproved(ctx, ask.confirm, sendChange(ask), "FAILED_PRECONDITION", func(kept string) (string, error) {
		var seen downloadSeen
		if json.Unmarshal([]byte(kept), &seen) != nil || seen.Name != ask.sender {
			return "", errors.New("INTERNAL: the preview of this token was not kept; preview the send again")
		}
		if seen.Rows != rowsDigest(opts) || !seen.matches(p) {
			return "", fmt.Errorf("FAILED_PRECONDITION: the set changed since the preview (it showed %d files and %d bytes; it now holds %d files and %d bytes, or other files or rows); nothing was sent: preview the send again",
				seen.Files, seen.Bytes, p.Files, p.Bytes)
		}
		return sendMessage(ask, p), nil
	})
	if err != nil {
		return "", err
	}
	return t.sendRun(ctx, ask, opts, p)
}

// sendOptions makes the options of a plan of the set: the references, or
// the rows a search finds, read no further than one past the bound of
// targets.
func (t *mcpTools) sendOptions(ctx context.Context, ask sendAsk) (download.Options, error) {
	opts := download.Options{Client: t.c, Tenant: ask.tenant, Refs: ask.refs, Digest: true}
	if ask.search == "" {
		return opts, nil
	}
	rows, err := t.a.searchRows(ctx, t.root, t.c, ask.tenant, searchLevels[ask.level], ask.search, mcpSendMaxTargets+1)
	if err != nil {
		return opts, t.fail(err)
	}
	switch {
	case len(rows) == 0:
		return opts, errors.New("NOT_FOUND: the search finds no " + ask.level)
	case len(rows) > mcpSendMaxTargets:
		return opts, fmt.Errorf("RESOURCE_EXHAUSTED: the search finds more than %d rows, the most one call sends: name less, or the person runs nopacs job create --from-search from the command line", mcpSendMaxTargets)
	}
	opts.Refs = rows
	opts.Search = &download.SearchRecord{Level: ask.level, Condition: ask.search, At: t.a.env.Now()}
	return opts, nil
}

// sendPlan lists the set as the key reads it, as a download's plan does,
// without fetching or writing anything: what a masked key reads of it is
// what was archived de-identified, which is what the sender sends.
func (t *mcpTools) sendPlan(ctx context.Context, opts download.Options) (download.Plan, error) {
	opts.PlanOnly = true
	// A plan makes no folder; it names one that is not there, so nothing
	// is counted as already held here.
	opts.Dir = filepath.Join(os.TempDir(), newStageName())
	planned, err := download.Run(ctx, opts)
	if err != nil {
		return download.Plan{}, t.fail(err)
	}
	return planned.Plan, nil
}

// sendMessage is the preview as the person is asked to approve it: the
// sender, the tenant and the counts, never a label or a value.
func sendMessage(ask sendAsk, p download.Plan) string {
	return fmt.Sprintf("The assistant asks to send, from tenant %s to its sender %s, %d patients, %d studies, %d series: %d files, %d bytes, "+
		"the instances archived de-identified (any archived as received is refused by the sender, never sent). Approve the send?",
		ask.tenant, ask.sender, p.Patients, p.Studies, p.Series, p.Files, p.Bytes)
}

// sendPreview answers the first call: the plan and a token for the change.
// Nothing is sent.
func (t *mcpTools) sendPreview(ask sendAsk, opts download.Options, p download.Plan) (string, error) {
	seen, err := json.Marshal(downloadSeen{Name: ask.sender, Rows: rowsDigest(opts), Patients: p.Patients, Studies: p.Studies, Series: p.Series,
		Files: p.Files, Bytes: p.Bytes, Digest: p.Digest})
	if err != nil {
		return "", errors.New("INTERNAL: the preview could not be kept")
	}
	token, exp, err := t.confirms.IssueKeeping(sendChange(ask), string(seen))
	if err != nil {
		return "", errors.New("RESOURCE_EXHAUSTED: " + err.Error())
	}
	doc := map[string]any{
		"preview": true, "tenant": ask.tenant, "sender": ask.sender,
		"plan":         map[string]any{"targets": len(opts.Refs), "patients": p.Patients, "studies": p.Studies, "series": p.Series, "files": p.Files, "bytes": p.Bytes},
		"confirmToken": token,
		"expiresAt":    exp.UTC().Format(time.RFC3339),
		"next": "Show this plan to the person: the sender it goes to and what would be sent (its counts and size; anything archived as received is refused by the sender, never sent). " +
			"Only if they approve, call send_data again with exactly the same arguments and confirm_token set to confirmToken. Nothing has been sent.",
	}
	if p.Files == 0 {
		doc["next"] = "The set holds no file this key may read, so the sender would send nothing archived de-identified: tell the person, and send nothing. " + doc["next"].(string)
	}
	return boundedAnswer(doc)
}

// sendRun makes one send job per target, in one batch, under an idempotency
// key drawn from the token, so a call the transport sends again makes the
// batch once.
func (t *mcpTools) sendRun(ctx context.Context, ask sendAsk, opts download.Options, p download.Plan) (string, error) {
	targets := make([]*v1.SendTarget, 0, len(opts.Refs))
	for _, r := range opts.Refs {
		st := &v1.SendTarget{PatientLabel: r[0]}
		if len(r) > 1 {
			st.StudyLabel = r[1]
		}
		if len(r) > 2 {
			st.SeriesLabel = r[2]
		}
		targets = append(targets, st)
	}
	sum := sha256.Sum256([]byte(ask.confirm))
	res, err := mcpCall(ctx, t, "send", func(ctx context.Context) (*v1.CreateJobResponse, error) {
		return t.c.Jobs.CreateJob(ctx, &v1.CreateJobRequest{Tenant: ask.tenant, IdempotencyKey: "mcp-send-" + hex.EncodeToString(sum[:16]),
			Kind: &v1.CreateJobRequest_SendBatch{SendBatch: &v1.SendBatchJob{Sender: ask.sender, Targets: targets}}})
	})
	if err != nil {
		return "", err
	}
	jobs := res.GetJobs()
	if len(jobs) == 0 && res.GetJob() != nil {
		jobs = []*v1.Job{res.GetJob()}
	}
	ids := make([]string, 0, len(jobs))
	for _, j := range jobs {
		ids = append(ids, j.GetId())
	}
	return boundedAnswer(map[string]any{
		"sent": true, "tenant": ask.tenant, "sender": ask.sender, "jobs": ids,
		"plan": map[string]any{"targets": len(targets), "patients": p.Patients, "studies": p.Studies, "series": p.Series, "files": p.Files, "bytes": p.Bytes},
		"next": "The send jobs are queued at the archive, which sends them in the background. Follow them with get_job (tenant and each id) or list_jobs; tell the person the sender and the counts.",
	})
}
