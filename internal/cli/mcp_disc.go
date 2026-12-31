// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/amrshadid/nopacs/internal/mcp"
	"github.com/amrshadid/nopacs/internal/upload"
)

// The tools that read a disc of this computer and upload part of it.
const (
	toolDicomdirTree    = "dicomdir_tree"
	toolUploadSelection = "upload_selection"
)

// The bounds of an upload an assistant starts: it answers within one call's
// time, and a larger one is the person's to run from the command line, which
// follows the receptions and may take as long as it takes.
const (
	mcpUploadMaxFiles = 2_000
	mcpUploadMaxBytes = 1 << 30
)

// discTools are the two tools that work on a disc inside the folder this
// server was started with (nopacs mcp --folder). A disc is identified data:
// its index and its files hold the patient's names and IDs, original UIDs and
// dates, and what the assistant reads goes to the model's provider. So
// neither tool answers a name, an ID, a description, a UID, a date, a file
// name or a path read from the disc: records are named by the tree's
// ordinals, a modality only as a defined term of PS3.3 C.7.3.1.1.1, and the
// rest is counts and sizes.
func (t *mcpTools) discTools() []mcp.Tool {
	pathProp := `"path": {"type": "string", "description": "The disc's folder, relative to the folder this server was started with (nopacs mcp --folder); leave it out for that folder itself. No .., no drive and no symbolic link on the way. Example: \"cd-01\"."}`
	return []mcp.Tool{
		{
			Name: toolDicomdirTree, Title: "A disc's DICOMDIR tree",
			Description: "Read the DICOMDIR of a disc or a folder of DICOM files on the computer that runs this server, inside the folder it was started with (nopacs mcp --folder), and answer its patients, studies and series by the ordinal to select each by (P1, P1.ST2, P1.ST2.SE3), with the modality (a term the DICOM standard defines, or \"other\"), how many image records each holds, how many files the disc has for them and their size; and, as counts, files the index names that the disc lacks, records whose File ID PS3.10 8.5 does not allow, links not followed, records marked deleted or nested too deep, and DICOM files the index does not name. It answers no name, ID, description, UID, date or path from the disc: a disc is the patient's identified data, and what you read goes to the model's provider. Reads only; nothing is sent. Use it first when a person has a disc to bring into the archive; next call upload_selection with the ordinals the person chose (its first call previews the plan and sends nothing). The command line's equivalent is nopacs upload TENANT PATH --tree, which also shows the UIDs and dates to the person.",
			InputSchema: schema(nil, pathProp),
			OwnMembers:  []string{"next"},
			Call:        t.dicomdirTree,
		},
		{
			Name: toolUploadSelection, Title: "Upload a disc or a selection of it",
			Description: "Upload the DICOM files of a disc inside the folder this server was started with (nopacs mcp --folder) to a tenant through one of its STOW-RS receivers, all of the disc or only the records chosen with select: ordinals of dicomdir_tree (P1, P1.ST2, P1.ST2.SE3). Call dicomdir_tree first. The rest of the folder is walked as the command line does (any depth, files found by their DICM prefix, not their name); the DICOM files the index does not name are sent when select is left out and left out when it is given. This key must be listed by a receiver of the tenant that de-identifies. A change takes two calls: the first answers the plan (each study by the ordinals of the disc's studies its files belong to, its modalities, series, files and size; what is left out, counted by reason; the receiver with what it does to what it receives) and a confirm_token; show it to the person, and only if they approve call again with the same arguments and confirm_token (single-use, 5 minutes). The token is bound to each file as the preview saw it (path, size and time of change): a disc changed in between asks for a new preview. The upload is bounded to 2,000 files and 1 GiB a call, and runs for at most 10 minutes: a larger one is the person's to run from the command line (nopacs upload TENANT PATH --select ...). The confirmed call answers how many files the server took and the receptions the upload opened (their ids, steps, counts and, once filed, the patient and study labels); next, call study_completion with a reception's patient and study labels to see when its arrival has settled and what the archive did with it (list_studies lists the studies once filed). No name, ID, description, UID, date or path from the disc is answered. The command line's equivalent is nopacs upload TENANT PATH --select ... (--dry-run for the plan).",
			InputSchema: schema([]string{"tenant"}, schemaTenant, pathProp,
				`"select": {"type": "array", "items": {"type": "string"}, "maxItems": 1000, "description": "The records to upload: ordinals of dicomdir_tree. Leave it out for the whole disc. Example: [\"P1.ST2\", \"P2\"]."}`,
				`"receiver": {"type": "string", "description": "The STOW-RS receiver to go through, when more than one lists this key."}`,
				`"confirm_token": {"type": "string", "description": "The confirm_token of this upload's preview, given only after the person approved it. Leave it out to get the preview."}`),
			OwnMembers: []string{"next", "confirmToken", "expiresAt", "preview", "receiver"},
			Changes:    true, Idempotent: true,
			Timeout: mcpLongCall,
			Call:    t.uploadSelection,
		},
	}
}

// discFolder opens the folder rel names inside the folder the server was
// started with, through the handle opened then: it refuses an absolute path,
// a "..", and a symbolic link, a junction or anything not a folder on the way
// (each component is looked at with Lstat), and the open itself cannot leave
// the folder (os.Root), so a link swapped in between the look and the open
// still cannot lead out. It returns the folder, held open, and its name as
// given. Its errors name no path of this computer.
func (t *mcpTools) discFolder(rel string) (*os.Root, string, error) {
	base := t.a.mcpFolder
	if base == nil {
		return nil, "", errors.New("FAILED_PRECONDITION: this server reads no disc: the person starts it with a folder (nopacs mcp --folder FOLDER), and only that folder and what is inside it can be read")
	}
	if rel == "" {
		rel = "."
	}
	rel = filepath.FromSlash(rel)
	if filepath.IsAbs(rel) || !filepath.IsLocal(rel) {
		return nil, "", mcpInvalid(`"path" is inside the folder this server was started with: relative, with no ".." and no drive`)
	}
	rel = filepath.Clean(rel)
	cur := ""
	for _, c := range strings.Split(rel, string(filepath.Separator)) {
		if c == "." {
			continue
		}
		cur = filepath.Join(cur, c)
		info, err := base.Lstat(cur)
		switch {
		case err != nil:
			return nil, "", errors.New("NOT_FOUND: no such folder inside the folder this server was started with")
		case info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0:
			return nil, "", mcpInvalid(`"path" leads through a symbolic link or a junction, which is not followed: name the folder itself`)
		case !info.IsDir():
			return nil, "", errors.New("NOT_FOUND: that is not a folder inside the folder this server was started with")
		}
	}
	r, err := base.OpenRoot(rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, "", errors.New("NOT_FOUND: no such folder inside the folder this server was started with")
	case errors.Is(err, syscall.ENOTDIR):
		return nil, "", errors.New("NOT_FOUND: that is not a folder inside the folder this server was started with")
	case err != nil:
		return nil, "", mcpInvalid(`"path" leads out of the folder this server was started with, or cannot be read`)
	}
	return r, filepath.ToSlash(rel), nil
}

// openDisc opens the disc at the folder an argument names.
func (t *mcpTools) openDisc(ctx context.Context, rel string) (*upload.Disc, error) {
	r, name, err := t.discFolder(rel)
	if err != nil {
		return nil, err
	}
	d, err := upload.OpenDiscRoot(ctx, r, name, "")
	if err != nil {
		return nil, errors.New("INVALID_ARGUMENT: no disc can be read there: " + discWhy(err))
	}
	return d, nil
}

// discWhy words why a disc could not be read without a path of this computer
// or text of the disc: only the fixed words of the reason.
func discWhy(err error) string {
	msg := err.Error()
	for _, known := range []string{"holds no DICOMDIR", "symbolic link", "larger than", "more than", "not a regular file", "cannot be read as one", "changed"} {
		if strings.Contains(msg, known) {
			return "the DICOMDIR is missing, a link, not a DICOMDIR, changed, or past the bounds (" + known + ")"
		}
	}
	return "the folder holds no readable DICOMDIR"
}

// dicomdirTree answers dicomdir_tree.
func (t *mcpTools) dicomdirTree(ctx context.Context, args mcp.Args) (string, error) {
	rel, err := mcpText(args, "path")
	if err != nil {
		return "", err
	}
	d, err := t.openDisc(ctx, rel)
	if err != nil {
		return "", err
	}
	defer func() { _ = d.Close() }()
	b, err := json.Marshal(map[string]any{
		"tree": d.Ordinals(),
		"next": "Ask the person which patients, studies or series to bring in, then call upload_selection with the tenant, this path and select set to their ordinals (leave select out for the whole disc). Its first call shows the plan and sends nothing.",
	})
	if err != nil {
		return "", errors.New("INTERNAL: an answer could not be written as JSON")
	}
	if len(b) > mcpMaxResult-1024 {
		return "", errors.New("RESOURCE_EXHAUSTED: the tree is larger than one answer holds; name a smaller folder")
	}
	return string(b), nil
}

// uploadSelection answers upload_selection: the preview, or, with its token,
// the upload.
func (t *mcpTools) uploadSelection(ctx context.Context, args mcp.Args) (string, error) {
	tenant, rel, err := tenantAnd(args, "path")
	if err != nil {
		return "", err
	}
	tokens, err := args.Strings("select", 1000, 128)
	if err != nil {
		return "", mcpInvalid("%s", err.Error())
	}
	receiver, err := mcpText(args, "receiver")
	if err != nil {
		return "", err
	}
	confirm, err := mcpText(args, "confirm_token")
	if err != nil {
		return "", err
	}
	d, err := t.openDisc(ctx, rel)
	if err != nil {
		return "", err
	}
	defer func() { _ = d.Close() }()
	var sel *upload.Selection
	if len(tokens) > 0 {
		if sel, err = d.Select(tokens); err != nil {
			return "", mcpInvalid("%s", discSelectWhy(err))
		}
	}
	who, err := upload.Who(ctx, t.c)
	if err != nil {
		return "", t.fail(err)
	}
	receivers, err := upload.Receivers(ctx, t.c, tenant, who.KeyID)
	if err != nil {
		return "", t.fail(err)
	}
	rc, err := upload.Choose(receivers, receiver, tenant, who)
	if err != nil {
		return "", t.fail(err)
	}
	plan, err := upload.ScanDiscs(ctx, nil, []*upload.Disc{d}, sel, upload.ScanOptions{})
	if err != nil {
		return "", errors.New("INVALID_ARGUMENT: the disc cannot be planned: " + discWhy(err))
	}
	plan.Fit(rc.FileBound())
	switch {
	case plan.Files() == 0:
		return "", errors.New("FAILED_PRECONDITION: the selection holds no DICOM file the disc has to upload; dicomdir_tree shows what the disc holds")
	case plan.Files() > mcpUploadMaxFiles || plan.Bytes() > mcpUploadMaxBytes:
		return "", fmt.Errorf("RESOURCE_EXHAUSTED: the plan is %d files and %d MiB; one call uploads at most %d files and %d MiB: select less, or the person runs nopacs upload from the command line",
			plan.Files(), plan.Bytes()>>20, mcpUploadMaxFiles, mcpUploadMaxBytes>>20)
	}
	change := uploadChange(toolUploadSelection, tenant, rc.Name, d.Root, tokens, plan)
	if confirm == "" {
		return t.uploadPreview(tenant, rc, d, plan, change)
	}
	if _, err := t.redeemApproved(ctx, confirm, change, "FAILED_PRECONDITION", func(string) (string, error) {
		return uploadMessage(tenant, rc.Name, plan), nil
	}); err != nil {
		return "", err
	}
	return t.uploadRun(ctx, tenant, rc, who, d, plan)
}

// discSelectWhy words a refused selection: the token is the assistant's own.
func discSelectWhy(err error) string {
	return strings.TrimPrefix(err.Error(), "INVALID_ARGUMENT: ")
}

// uploadChange is the change a token binds: the tenant, the receiver, the
// disc's folder as the assistant named it, the selection, and every file the
// plan sends by path, size and time of change, so what is uploaded is what
// the preview showed and a disc that changed in between, even a file
// rewritten at its old size, asks for a new preview. tool names the tool the
// token is for, so a token of one upload tool is no token of another.
func uploadChange(tool, tenant, receiver, dir string, tokens []string, plan *upload.Plan) string {
	h := sha256.New()
	for _, s := range plan.Studies {
		for _, f := range s.Files {
			fmt.Fprintf(h, "%s\x00%d\x00%d\n", f.Path, f.Size, f.ModTime().UnixNano())
		}
	}
	sorted := slices.Clone(tokens)
	for i := range sorted {
		sorted[i] = strings.ToUpper(strings.TrimSpace(sorted[i]))
	}
	sort.Strings(sorted)
	return fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n%s", tool, tenant, receiver, dir, strings.Join(sorted, ","), hex.EncodeToString(h.Sum(nil)))
}

// leftOut counts the plan's skipped files by reason: the reasons are fixed
// words, never a path.
func leftOut(plan *upload.Plan) map[string]int {
	out := map[string]int{}
	for r, n := range plan.SkippedBy() {
		out[string(r)] = n
	}
	return out
}

// uploadPreview answers the first call: the plan by the tree's ordinals, with
// no value or path of the disc, and a token for the change.
func (t *mcpTools) uploadPreview(tenant string, rc upload.Receiver, d *upload.Disc, plan *upload.Plan, change string) (string, error) {
	token, exp, err := t.confirms.Issue(change)
	if err != nil {
		return "", errors.New("RESOURCE_EXHAUSTED: " + err.Error())
	}
	return boundedAnswer(map[string]any{
		"preview":  true,
		"tenant":   tenant,
		"receiver": receiverLine(rc),
		"plan": map[string]any{
			"files": plan.Files(), "bytes": plan.Bytes(), "studies": d.PlannedStudies(plan), "leftOut": leftOut(plan), "disc": plan.Planned(),
		},
		"confirmToken": token,
		"expiresAt":    exp.UTC().Format(time.RFC3339),
		"next":         "Show this plan to the person (what would be sent, by the disc's study ordinals, and what is left out by reason). Only if they approve, call upload_selection again with the same tenant, path, select and receiver and confirm_token set to confirmToken. Nothing has been sent.",
	})
}

// uploadRun sends the plan, looks once at the receptions it opened, and
// answers what the server took and those receptions. It does not wait for the
// archive to finish with the files: the assistant follows the receptions. d is
// the disc the plan came from, nil for a plain folder.
func (t *mcpTools) uploadRun(ctx context.Context, tenant string, rc upload.Receiver, who upload.Caller, d *upload.Disc, plan *upload.Plan) (string, error) {
	store, err := upload.NewSTOW(t.c, tenant, upload.Labels{})
	if err != nil {
		return "", t.fail(err)
	}
	rep, runErr := upload.Run(ctx, t.c, store, plan, upload.RunOptions{
		Tenant: tenant, Receiver: rc, Caller: who, Glance: true,
		Send: upload.SendOptions{Parallel: upload.DefaultParallel},
	})
	if rep == nil {
		return "", t.fail(runErr)
	}
	var planned []upload.PlannedStudy
	if d != nil {
		planned = d.PlannedStudies(plan)
	}
	studies := make([]map[string]any, 0, len(rep.Studies))
	for i, s := range rep.Studies {
		st := map[string]any{"files": s.Files, "stored": s.Stored, "refused": s.Refused, "dropped": s.Dropped, "notConfirmed": s.Unconfirmed + s.NotSent}
		if i < len(planned) {
			st["dicomdirStudies"] = planned[i].Ordinals
		}
		studies = append(studies, st)
	}
	receptions := make([]map[string]any, 0, len(rep.Receptions))
	for _, r := range rep.Receptions {
		receptions = append(receptions, map[string]any{
			"id": r.ID, "step": r.Step, "ended": r.Ended, "received": r.Received, "archived": r.Archived,
			"duplicate": r.Duplicate, "quarantined": r.Quarantined, "patientLabel": r.PatientLabel, "studyLabel": r.StudyLabel,
		})
	}
	doc := map[string]any{
		"uploaded": true, "tenant": tenant, "receiver": receiverLine(rc),
		"files": rep.Totals.Files, "stored": rep.Totals.Stored, "refused": rep.Totals.Refused, "dropped": rep.Totals.Dropped,
		"notConfirmed": rep.Totals.Unconfirmed + rep.Totals.NotSent, "stopped": rep.Stopped, "studies": studies,
		"receptions": receptions,
		"next": fmt.Sprintf("The server took the stored files; the archive handles them once no file has come for the receiver's quiet period (%s), "+
			"then archives, quarantines or ignores each as a duplicate. The receptions listed are this upload's arrivals as they stood just after the send. "+
			"To follow one, call study_completion with the tenant and its patientLabel and studyLabel once they are set (a reception still receiving has none yet; "+
			"list_studies lists the studies once filed). If any file was refused or not confirmed, the person runs the same upload again: "+
			"files the archive already holds come back as duplicates. A dropped file is one a rule of the receiver does not keep: sending it again changes nothing.", rc.QuietPeriod),
	}
	if runErr != nil {
		doc["error"] = t.fail(runErr).Error()
	}
	return boundedAnswer(doc)
}
