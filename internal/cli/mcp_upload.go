// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/mcp"
	"github.com/amrshadid/nopacs/internal/upload"
)

// toolUploadFiles is the tool that uploads the DICOM files of a plain folder
// of this computer.
const toolUploadFiles = "upload_files"

// uploadFilesTools is the tool that uploads a folder of DICOM files inside the
// folder this server was started with (nopacs mcp --folder). The files are
// identified data, as a disc's are: the answers carry counts, sizes and
// defined modality terms, never a name, ID, UID, date, file name or path read
// from the folder.
func (t *mcpTools) uploadFilesTools() []mcp.Tool {
	return []mcp.Tool{{
		Name: toolUploadFiles, Title: "Upload a folder of DICOM files",
		Description: "Upload the DICOM files of a folder inside the folder this server was started with (nopacs mcp --folder) to a tenant through one of its STOW-RS receivers: the whole folder, or a subfolder named by path. Use it when the person has plain DICOM files (not a disc with a DICOMDIR: for a disc, dicomdir_tree and upload_selection). The folder is walked as the command line does (any depth, files found by their DICM prefix, PS3.10 7.1, not by their name); a file that is not DICOM, a link, a DICOMDIR, an empty or cut file is left out and counted by reason, never sent. This key must be listed by a receiver of the tenant that de-identifies. A change takes two calls: the first answers the plan (studies, their modalities, series, files and size; what is left out, counted by reason; the receiver with what it does to what it receives) and a confirm_token; show it to the person, and only if they approve call again with the same arguments and confirm_token (single-use, 5 minutes). The token is bound to each file as the preview saw it (path, size and time of change): a folder changed in between asks for a new preview. The upload is bounded to 2,000 files and 1 GiB a call, and runs for at most 10 minutes: a larger one is the person's to run from the command line (nopacs upload TENANT PATH). Nothing outside the folder is read and no link is followed. The confirmed call answers how many files the server took and the receptions the upload opened (their ids, steps, counts and, once filed, the patient and study labels); next, call study_completion with a reception's patient and study labels to see when its arrival has settled and what the archive did with it (list_studies lists the studies once filed). No name, ID, description, UID, date, file name or path from the folder is answered. Needs first: list_tenants for the tenant. The command line's equivalent is nopacs upload TENANT PATH (--dry-run for the plan).",
		InputSchema: schema([]string{"tenant"}, schemaTenant,
			`"path": {"type": "string", "description": "A subfolder of the folder this server was started with; leave it out for that folder itself. No .., no drive and no symbolic link on the way. Example: \"scans/mri\"."}`,
			`"receiver": {"type": "string", "description": "The STOW-RS receiver to go through, when more than one lists this key."}`,
			`"confirm_token": {"type": "string", "description": "The confirm_token of this upload's preview, given only after the person approved it. Leave it out to get the preview."}`),
		OutputSchema: outputSchema(boolMember("preview"), boolMember("uploaded"), textMember("tenant"), textMember("receiver"), objectMember("plan"), textMember("confirmToken"), textMember("expiresAt"), numberMember("files"), numberMember("stored"), arrayMember("receptions"), textMember("next")),
		OwnMembers:   []string{"next", "confirmToken", "expiresAt", "preview", "receiver"},
		Changes:      true, Idempotent: true,
		Timeout: mcpLongCall,
		Call:    t.uploadFiles,
	}}
}

// uploadFiles answers upload_files: the preview, or, with its token, the
// upload.
func (t *mcpTools) uploadFiles(ctx context.Context, args mcp.Args) (string, error) {
	base := t.a.mcpFolder
	if base == nil {
		return "", errors.New("FAILED_PRECONDITION: this server reads no folder: the person starts it with a folder (nopacs mcp --folder FOLDER), and only that folder and what is inside it can be uploaded")
	}
	tenant, sub, err := tenantAnd(args, "path")
	if err != nil {
		return "", err
	}
	receiver, err := mcpText(args, "receiver")
	if err != nil {
		return "", err
	}
	confirm, err := mcpText(args, "confirm_token")
	if err != nil {
		return "", err
	}
	plan, err := upload.ScanRoot(ctx, base, sub, upload.ScanOptions{})
	if err != nil {
		return "", errors.New("INVALID_ARGUMENT: the folder cannot be planned: " + fault.Message(err))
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
	plan.Fit(rc.FileBound())
	switch {
	case plan.Files() == 0:
		return "", errors.New("FAILED_PRECONDITION: the folder holds no DICOM file to upload" + notDicomWords(plan))
	case plan.Files() > mcpUploadMaxFiles || plan.Bytes() > mcpUploadMaxBytes:
		return "", fmt.Errorf("RESOURCE_EXHAUSTED: the plan is %d files and %d MiB; one call uploads at most %d files and %d MiB: name a smaller subfolder, or the person runs nopacs upload from the command line",
			plan.Files(), plan.Bytes()>>20, mcpUploadMaxFiles, mcpUploadMaxBytes>>20)
	}
	change := uploadChange(toolUploadFiles, tenant, rc.Name, sub, nil, plan)
	if confirm == "" {
		return t.uploadFilesPreview(tenant, rc, plan, change)
	}
	if _, err := t.redeemApproved(ctx, confirm, change, "FAILED_PRECONDITION", func(string) (string, error) {
		return uploadMessage(tenant, rc.Name, plan), nil
	}); err != nil {
		return "", err
	}
	return t.uploadRun(ctx, tenant, rc, who, nil, plan)
}

// notDicomWords says, for a refusal, what the folder held instead: the
// counts of the files left out by reason, in the reasons' fixed words.
func notDicomWords(plan *upload.Plan) string {
	left := leftOut(plan)
	if len(left) == 0 {
		return ""
	}
	reasons := make([]string, 0, len(left))
	for r := range left {
		reasons = append(reasons, r)
	}
	sort.Strings(reasons)
	out := " (left out:"
	for _, r := range reasons {
		out += fmt.Sprintf(" %s %d,", r, left[r])
	}
	return out[:len(out)-1] + ")"
}

// uploadFilesPreview answers the first call: the plan with counts only, and a
// token for the change.
func (t *mcpTools) uploadFilesPreview(tenant string, rc upload.Receiver, plan *upload.Plan, change string) (string, error) {
	token, exp, err := t.confirms.Issue(change)
	if err != nil {
		return "", errors.New("RESOURCE_EXHAUSTED: " + err.Error())
	}
	studies := make([]map[string]any, 0, len(plan.Studies))
	for _, st := range plan.Studies {
		var mods []string
		for _, m := range st.Modalities {
			if m = upload.Modality(m); !slices.Contains(mods, m) {
				mods = append(mods, m)
			}
		}
		sort.Strings(mods)
		studies = append(studies, map[string]any{"modalities": mods, "series": st.Series, "files": len(st.Files), "bytes": st.Bytes})
	}
	return boundedAnswer(map[string]any{
		"preview":  true,
		"tenant":   tenant,
		"receiver": receiverLine(rc),
		"plan": map[string]any{
			"files": plan.Files(), "bytes": plan.Bytes(), "studies": studies, "leftOut": leftOut(plan),
		},
		"confirmToken": token,
		"expiresAt":    exp.UTC().Format(time.RFC3339),
		"next":         "Show this plan to the person (what would be sent, by study, and what is left out by reason). Only if they approve, call upload_files again with the same tenant, path and receiver and confirm_token set to confirmToken. Nothing has been sent.",
	})
}
