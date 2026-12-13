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
	"slices"
	"sort"
	"strings"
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
// server was started with (nopacs mcp --folder). Neither shows an assistant a
// name, an ID or a description read from the disc, or a path on it: the
// disc's index holds the patient's own values, and what the assistant reads
// goes to the model's provider. They answer UIDs, dates, modalities, ordinals,
// counts and sizes.
func (t *mcpTools) discTools() []mcp.Tool {
	pathProp := `"path": {"type": "string", "description": "The disc's folder, relative to the folder this server was started with (nopacs mcp --folder); leave it out for that folder itself. No .. and no link out of it. Example: \"cd-01\"."}`
	return []mcp.Tool{
		{
			Name: toolDicomdirTree, Title: "A disc's DICOMDIR tree",
			Description: "Read the DICOMDIR of a disc or a folder of DICOM files on the computer that runs this server, inside the folder it was started with (nopacs mcp --folder), and answer its patients, studies and series: each with the ordinal to select it by (P1, P1.ST2, P1.ST2.SE3), its UID, study date and modality, how many image records it holds, how many files the disc has for them and their size; what the index names that the disc lacks (counted), records whose File ID PS3.10 8.5 does not allow, links not followed, records marked deleted, and DICOM files the index does not name. It answers no name, ID or description from the disc, and no path: those are the patient's own, and what you read goes to the model's provider. Reads only; nothing is sent. Use it first when a person has a disc to bring into the archive; next call upload_selection with the ordinals or UIDs the person chose (its preview shows the plan before anything is sent). The command line's equivalent is nopacs upload TENANT PATH --tree.",
			InputSchema: schema(nil, pathProp),
			OwnMembers:  []string{"next"},
			Call:        t.dicomdirTree,
		},
		{
			Name: toolUploadSelection, Title: "Upload a disc or a selection of it",
			Description: "Upload the DICOM files of a disc inside the folder this server was started with (nopacs mcp --folder) to a tenant through one of its STOW-RS receivers, all of the disc or only the records chosen with select: ordinals of dicomdir_tree (P1, P1.ST2, P1.ST2.SE3) or Study or Series Instance UIDs. Call dicomdir_tree first. The rest of the folder is walked as the command line does (any depth, files found by their DICM prefix, not their name); the DICOM files the index does not name are sent when select is left out and left out when it is given. This key must be listed by a receiver of the tenant that de-identifies. A change takes two calls: the first answers the plan (studies by UID, date, modality, series, files and size, what is left out and why, in counts, and the receiver with what it does to what it receives) and a confirm_token; show it to the person, and only if they approve call again with the same arguments and confirm_token (single-use, 5 minutes). The upload is bounded to 2,000 files and 1 GiB a call: a larger one is the person's to run from the command line (nopacs upload TENANT PATH --select ...). The answer says how many files the server took and each study's UID; next, find the study with search or list_studies and call study_completion to see when its arrival has settled and what the archive did with it. No name, ID, description or path from the disc is answered. The command line's equivalent is nopacs upload TENANT PATH --select ... (--dry-run for the plan).",
			InputSchema: schema([]string{"tenant"}, schemaTenant, pathProp,
				`"select": {"type": "array", "items": {"type": "string"}, "maxItems": 1000, "description": "The records to upload: ordinals of dicomdir_tree or Study or Series Instance UIDs. Leave it out for the whole disc. Example: [\"P1.ST2\", \"1.2.840.113619.2.55\"]."}`,
				`"receiver": {"type": "string", "description": "The STOW-RS receiver to go through, when more than one lists this key."}`,
				`"confirm_token": {"type": "string", "description": "The confirm_token of this upload's preview, given only after the person approved it. Leave it out to get the preview."}`),
			OwnMembers: []string{"next", "confirmToken", "expiresAt", "preview", "receiver"},
			Changes:    true, Idempotent: true,
			Call: t.uploadSelection,
		},
	}
}

// discFolder finds the folder rel names inside the folder the server was
// started with, links resolved, and refuses what leaves it: an absolute path,
// a ".." and a link that points out. Its errors name no path of this
// computer.
func (t *mcpTools) discFolder(rel string) (string, error) {
	if t.a.mcpFolder == "" {
		return "", errors.New("FAILED_PRECONDITION: this server reads no disc: the person starts it with a folder (nopacs mcp --folder FOLDER), and only that folder and what is inside it can be read")
	}
	if rel == "" {
		rel = "."
	}
	rel = filepath.FromSlash(rel)
	if filepath.IsAbs(rel) || !filepath.IsLocal(rel) {
		return "", mcpInvalid(`"path" is inside the folder this server was started with: relative, with no ".." and no drive`)
	}
	base, err := filepath.EvalSymlinks(t.a.mcpFolder)
	if err != nil {
		return "", errors.New("FAILED_PRECONDITION: the folder this server was started with cannot be read")
	}
	full, err := filepath.EvalSymlinks(filepath.Join(base, rel))
	if err != nil {
		return "", errors.New("NOT_FOUND: no such folder inside the folder this server was started with")
	}
	if back, err := filepath.Rel(base, full); err != nil || !filepath.IsLocal(back) {
		return "", mcpInvalid(`"path" leads out of the folder this server was started with, through a link`)
	}
	if info, err := os.Stat(full); err != nil || !info.IsDir() {
		return "", errors.New("NOT_FOUND: that is not a folder inside the folder this server was started with")
	}
	return full, nil
}

// openDisc opens the disc at the folder an argument names.
func (t *mcpTools) openDisc(ctx context.Context, args mcp.Args) (*upload.Disc, error) {
	rel, err := mcpText(args, "path")
	if err != nil {
		return nil, err
	}
	dir, err := t.discFolder(rel)
	if err != nil {
		return nil, err
	}
	d, err := upload.OpenDisc(ctx, dir, "")
	if err != nil {
		return nil, errors.New("INVALID_ARGUMENT: no disc can be read there: " + discWhy(err))
	}
	return d, nil
}

// discWhy words why a disc could not be read without a path of this computer.
func discWhy(err error) string {
	msg := err.Error()
	for _, known := range []string{"holds no DICOMDIR", "symbolic link", "larger than", "more than", "not a regular file", "cannot be read as one"} {
		if strings.Contains(msg, known) {
			return "the DICOMDIR is missing, a link, not a DICOMDIR, or past the bounds (" + known + ")"
		}
	}
	return "the folder holds no readable DICOMDIR"
}

// dicomdirTree answers dicomdir_tree.
func (t *mcpTools) dicomdirTree(ctx context.Context, args mcp.Args) (string, error) {
	d, err := t.openDisc(ctx, args)
	if err != nil {
		return "", err
	}
	tree := d.Tree
	// The File IDs of files the disc lacks are the index's own text; the
	// assistant is given how many, never what they say.
	tree.Missing = []string{}
	b, err := json.Marshal(map[string]any{
		"tree": tree,
		"next": "Ask the person which patients, studies or series to bring in, then call upload_selection with the tenant and select set to their ordinals or UIDs (leave select out for the whole disc). Its first call shows the plan and sends nothing.",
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
	dir, err := t.discFolder(rel)
	if err != nil {
		return "", err
	}
	d, err := upload.OpenDisc(ctx, dir, "")
	if err != nil {
		return "", errors.New("INVALID_ARGUMENT: no disc can be read there: " + discWhy(err))
	}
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
	plan, err := upload.ScanDiscs(ctx, []string{d.Root}, []*upload.Disc{d}, sel, upload.ScanOptions{})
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
	change := uploadChange(tenant, rc.Name, dir, tokens, plan)
	if confirm == "" {
		return t.uploadPreview(tenant, rc, plan, change)
	}
	if _, err := t.confirms.Redeem(confirm, change); err != nil {
		return "", errors.New("FAILED_PRECONDITION: " + err.Error())
	}
	return t.uploadRun(ctx, tenant, rc, who, plan)
}

// discSelectWhy words a refused selection: the token is the assistant's own.
func discSelectWhy(err error) string {
	return strings.TrimPrefix(err.Error(), "INVALID_ARGUMENT: ")
}

// uploadChange is the change a token binds: the tenant, the receiver, the
// disc's folder as the server was started with it, the selection, and every
// file the plan sends by path and size, so what is uploaded is what the
// preview showed and a disc that changed in between asks for a new preview.
func uploadChange(tenant, receiver, dir string, tokens []string, plan *upload.Plan) string {
	h := sha256.New()
	for _, s := range plan.Studies {
		for _, f := range s.Files {
			fmt.Fprintf(h, "%s\x00%d\n", f.Path, f.Size)
		}
	}
	sorted := slices.Clone(tokens)
	sort.Strings(sorted)
	return fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n%s", toolUploadSelection, tenant, receiver, dir, strings.Join(sorted, ","), hex.EncodeToString(h.Sum(nil)))
}

// discStudy is a study of an upload as an assistant is told it.
type discStudy struct {
	UID        string   `json:"studyInstanceUid"`
	Date       string   `json:"studyDate,omitempty"`
	Modalities []string `json:"modalities"`
	Series     int      `json:"series"`
	Files      int      `json:"files"`
	Bytes      int64    `json:"bytes"`
}

// uploadPreview answers the first call: the plan without any name, ID,
// description or path, and a token for the change.
func (t *mcpTools) uploadPreview(tenant string, rc upload.Receiver, plan *upload.Plan, change string) (string, error) {
	studies := make([]discStudy, 0, len(plan.Studies))
	for _, s := range plan.Studies {
		studies = append(studies, discStudy{UID: s.UID, Date: s.Date, Modalities: s.Modalities, Series: s.Series, Files: len(s.Files), Bytes: s.Bytes})
	}
	skipped := map[string]int{}
	for r, n := range plan.SkippedBy() {
		skipped[string(r)] = n
	}
	token, exp, err := t.confirms.Issue(change)
	if err != nil {
		return "", errors.New("RESOURCE_EXHAUSTED: " + err.Error())
	}
	return boundedAnswer(map[string]any{
		"preview":  true,
		"tenant":   tenant,
		"receiver": receiverLine(rc),
		"plan": map[string]any{
			"files": plan.Files(), "bytes": plan.Bytes(), "studies": studies, "leftOut": skipped, "disc": plan.Disc,
		},
		"confirmToken": token,
		"expiresAt":    exp.UTC().Format(time.RFC3339),
		"next":         "Show this plan to the person (what would be sent, and what is left out by reason). Only if they approve, call upload_selection again with the same tenant, path, select and receiver and confirm_token set to confirmToken. Nothing has been sent.",
	})
}

// uploadRun sends the plan and answers what the server took. It does not wait
// for the archive to finish with the files: the answer names each study's UID
// for study_completion.
func (t *mcpTools) uploadRun(ctx context.Context, tenant string, rc upload.Receiver, who upload.Caller, plan *upload.Plan) (string, error) {
	store, err := upload.NewSTOW(t.c, tenant)
	if err != nil {
		return "", t.fail(err)
	}
	rep, runErr := upload.Run(ctx, t.c, store, plan, upload.RunOptions{
		Tenant: tenant, Receiver: rc, Caller: who, NoWait: true,
		Send: upload.SendOptions{Parallel: upload.DefaultParallel},
	})
	if rep == nil {
		return "", t.fail(runErr)
	}
	studies := make([]map[string]any, 0, len(rep.Studies))
	for _, s := range rep.Studies {
		studies = append(studies, map[string]any{
			"studyInstanceUid": s.UID, "files": s.Files, "stored": s.Stored, "refused": s.Refused, "notConfirmed": s.Unconfirmed + s.NotSent,
		})
	}
	doc := map[string]any{
		"uploaded": true, "tenant": tenant, "receiver": receiverLine(rc),
		"files": rep.Totals.Files, "stored": rep.Totals.Stored, "refused": rep.Totals.Refused,
		"notConfirmed": rep.Totals.Unconfirmed + rep.Totals.NotSent, "stopped": rep.Stopped, "studies": studies,
		"next": "The server took the stored files; the archive is still handling them (a study settles after the receiver's quiet period). Find a study by its UID with the search tool, then call study_completion to see its arrivals and any file held in quarantine; if any file was refused or not confirmed, tell the person to run the same upload again: files the archive already holds come back as duplicates.",
	}
	if runErr != nil {
		doc["error"] = t.fail(runErr).Error()
	}
	return boundedAnswer(doc)
}
