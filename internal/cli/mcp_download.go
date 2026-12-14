// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/download"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/mcp"
)

// toolDownloadData is the tool that takes archived files to the folder of
// this computer the server was started with.
const toolDownloadData = "download_data"

// The bounds of a download an assistant starts. A larger one is the
// person's to run from the command line, which follows progress, resumes
// and may take as long as it takes.
const (
	mcpDownloadMaxFiles = 2_000
	mcpDownloadMaxBytes = 1 << 30
)

// mcpLongCall bounds a call that moves files between this computer and the
// archive (download_data, upload_selection), in place of --timeout, which
// bounds one call to the archive and is 30 seconds by default: 1 GiB at a
// slow 2 MB/s takes about nine minutes. The bound of files and bytes keeps
// such a call to this time; a client's cancellation still ends it at once.
const mcpLongCall = 10 * time.Minute

// downloadName is what a new subfolder of the named folder may be called: one
// path component of letters, digits, dot, underscore and hyphen, beginning and
// ending with a letter or digit, so it can be neither a path nor a hidden
// entry nor "..", and no file system drops or rewrites its last character
// (Windows ignores a trailing dot).
var downloadName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]{0,62}[A-Za-z0-9])?$`)

// windowsDevices are the names Windows reserves for devices, with any
// extension and in any case: a folder of such a name cannot be made there,
// and opening one opens the device. They are refused on every system, so a
// name that works on one works on all.
var windowsDevices = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true}

// reservedName says whether name is one of Windows' device names, COM0 to
// COM9 and LPT0 to LPT9 included, before its first dot.
func reservedName(name string) bool {
	stem, _, _ := strings.Cut(strings.ToUpper(name), ".")
	if windowsDevices[stem] {
		return true
	}
	return len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '0' && stem[3] <= '9'
}

// downloadTools is the tool that downloads into the folder this server was
// started with (nopacs mcp --folder).
func (t *mcpTools) downloadTools() []mcp.Tool {
	return []mcp.Tool{{
		Name: toolDownloadData, Title: "Download data into the folder",
		Description: "Download archived DICOM files, byte for byte and checked against the SHA-256 the archive announced, into a NEW subfolder of the folder this server was started with (nopacs mcp --folder; without it this tool refuses). Use it when a person wants data on this computer. Name the set by refs (each patient, patient/study, patient/study/series or patient/study/series/instance, by label, as list_patients, list_studies, list_series and search answer them) or by search, a condition of the search tool with level, never both; exclude takes parts out. A change takes two calls: the first answers the plan (patients, studies, series, files, bytes, the subfolder's name) and a confirm_token and writes nothing; show it to the person, and only if they approve call again with the same arguments and confirm_token (single-use, 5 minutes). The token is bound to the arguments, and the confirmed call downloads only the very files the plan listed: each file's place and announced SHA-256, their count and bytes, and a search's rows; a set that changed in between is refused before any file is kept, and asks for a new preview. One call takes at most 2,000 files and 1 GiB and runs for at most 10 minutes, sending progress when the request asks for it: a larger set is the person's to run from the command line (nopacs dataset download TENANT ... --out DIR). The subfolder is made by this call and must not exist; the files are fetched into a hidden folder inside the folder and the subfolder appears only when every file is whole and checked: on any failure nothing is kept. Nothing outside the folder is read or written, no link is followed. The answer holds the subfolder's name (inside the folder) and counts, never a path of this computer, and only what the key may read: a masked key downloads the instances archived de-identified, as the command line does. Needs first: list_series, list_studies or search to know what to name. Next: tell the person the subfolder's name; for a link a platform fetches instead of a copy here, manage_packages (dataset package create). The command line's equivalent is nopacs dataset download TENANT REF... --out DIR (--plan for the plan).",
		InputSchema: schema([]string{"tenant"}, schemaTenant,
			`"refs": {"type": "array", "items": {"type": "string"}, "maxItems": 100, "description": "What to download, each patient[/study[/series[/instance]]] by label. Example: [\"pat-01/stu-01\"]. Give refs or search."}`,
			`"exclude": {"type": "array", "items": {"type": "string"}, "maxItems": 100, "description": "Parts to take out of the set, written as refs. Example: [\"pat-01/stu-01/ser-2\"]."}`,
			`"search": {"type": "string", "description": "Download every row a search condition finds (written as in the search tool; read nopacs://guide/conditions). Give refs or search."}`,
			`"level": {"type": "string", "enum": ["series", "study", "patient", "instance"], "description": "With search: what each row is, series when not given; each row is downloaded whole, an instance row being one file."}`,
			`"layout": {"type": "string", "enum": ["plain", "bagit", "media", "bagit,media"], "description": "plain (the default): patient/study/series/instance.dcm; bagit: a BagIt bag (RFC 8493); media: a DICOM file-set with its DICOMDIR (PS3.10); bagit,media: the file-set inside the bag."}`,
			`"name": {"type": "string", "description": "The new subfolder's name: 1 to 64 letters, digits, dot, underscore, hyphen, beginning and ending with a letter or digit, not a device name of Windows (CON, NUL, COM1...). Leave it out and the preview picks a new one each time; the confirming call then leaves it out too. Example: \"mr-thin-2024\"."}`,
			`"confirm_token": {"type": "string", "description": "The confirm_token of this download's preview, given only after the person approved it. Leave it out to get the plan."}`),
		OutputSchema: outputSchema(boolMember("preview"), boolMember("downloaded"), boolMember("complete"), textMember("folder"), textMember("layout"), objectMember("plan"), textMember("confirmToken"), textMember("expiresAt"), textMember("next")),
		OwnMembers:   []string{"next", "confirmToken", "expiresAt", "folder", "layout"},
		Changes:      true, Idempotent: false,
		Timeout: mcpLongCall,
		Call:    t.downloadData,
	}}
}

// downloadAsk is a download as the assistant asked for it, checked.
type downloadAsk struct {
	tenant, name, layout, search, level string
	refs, excludes                      [][]string
	confirm                             string
}

// readDownload reads and checks the arguments of download_data.
func readDownload(args mcp.Args) (downloadAsk, error) {
	var d downloadAsk
	var err error
	if d.tenant, d.name, err = tenantAnd(args, "name"); err != nil {
		return d, err
	}
	if d.name != "" && !downloadName.MatchString(d.name) {
		return d, mcpInvalid(`"name" is one new folder's name: 1 to 64 letters, digits, dot, underscore or hyphen, beginning and ending with a letter or digit`)
	}
	if d.name != "" && reservedName(d.name) {
		return d, mcpInvalid(`"name" %q is a device name on Windows (CON, PRN, AUX, NUL, COM0 to COM9, LPT0 to LPT9, with any extension): name another`, d.name)
	}
	if d.search, err = mcpText(args, "search"); err != nil {
		return d, err
	}
	d.search = strings.TrimSpace(d.search)
	if d.level, err = mcpText(args, "level"); err != nil {
		return d, err
	}
	if d.confirm, err = mcpText(args, "confirm_token"); err != nil {
		return d, err
	}
	layout, err := mcpText(args, "layout")
	if err != nil {
		return d, err
	}
	if layout == "" {
		layout = "plain"
	}
	if d.layout, err = downloadLayout(layout); err != nil {
		return d, mcpInvalid(`"layout" is plain, bagit, media or "bagit,media"`)
	}
	for _, f := range []struct {
		name string
		to   *[][]string
	}{{"refs", &d.refs}, {"exclude", &d.excludes}} {
		items, err := args.Strings(f.name, 100, 256)
		if err != nil {
			return d, mcpInvalid("%s", err.Error())
		}
		for _, s := range items {
			ref, err := download.ParseRef(s)
			if err != nil {
				return d, mcpInvalid("%q: %s", f.name, fault.Message(err))
			}
			*f.to = append(*f.to, ref)
		}
	}
	switch {
	case len(d.refs) > 0 && d.search != "":
		return d, mcpInvalid(`give "refs" or "search", not both`)
	case len(d.refs) == 0 && d.search == "":
		return d, mcpInvalid(`name what to download: "refs" (patient[/study[/series[/instance]]] by label) or "search" (a condition); list_series and search show what exists`)
	case d.level != "" && d.search == "":
		return d, mcpInvalid(`"level" says what a search lists: give "search" too`)
	}
	if d.search != "" && d.level == "" {
		d.level = "series"
	}
	if d.search != "" {
		if _, ok := searchLevels[d.level]; !ok {
			return d, mcpInvalid(`"level" is series, study, patient or instance`)
		}
	}
	return d, nil
}

// downloadSeen is what a preview showed, kept with its token in this
// process: the subfolder's name, a search's rows, and the plan's counts and
// digest (each file's place and announced SHA-256). The confirmed call
// downloads only a set that is all of this again.
type downloadSeen struct {
	Name     string `json:"name"`
	Rows     string `json:"rows,omitempty"`
	Patients int64  `json:"patients"`
	Studies  int64  `json:"studies"`
	Series   int64  `json:"series"`
	Files    int64  `json:"files"`
	Bytes    int64  `json:"bytes"`
	Digest   string `json:"digest"`
}

// matches says whether a plan is the one the preview showed.
func (s downloadSeen) matches(p download.Plan) bool {
	return p.Files == s.Files && p.Bytes == s.Bytes && p.Digest == s.Digest &&
		p.Patients == s.Patients && p.Studies == s.Studies && p.Series == s.Series
}

// downloadData answers download_data: the plan, or, with its token, the
// download.
func (t *mcpTools) downloadData(ctx context.Context, args mcp.Args) (string, error) {
	base := t.a.mcpFolder
	if base == nil {
		return "", errors.New("FAILED_PRECONDITION: this server writes no file: the person starts it with a folder (nopacs mcp --folder FOLDER), and a download is made into a new folder inside it")
	}
	ask, err := readDownload(args)
	if err != nil {
		return "", err
	}
	// A folder's age is by the wall clock that stamped it.
	sweepStages(base, time.Now())
	opts, err := t.downloadOptions(ctx, ask)
	if err != nil {
		return "", err
	}
	if ask.confirm == "" {
		return t.downloadPreview(ctx, ask, opts)
	}
	var seen downloadSeen
	_, err = t.redeemApproved(ctx, ask.confirm, downloadChange(ask), "FAILED_PRECONDITION", func(kept string) (string, error) {
		if json.Unmarshal([]byte(kept), &seen) != nil || seen.Name == "" {
			return "", errors.New("INTERNAL: the preview of this token was not kept; preview the download again")
		}
		if seen.Rows != rowsDigest(opts) {
			return "", errors.New("FAILED_PRECONDITION: the search finds other rows than at the preview; nothing was fetched: preview the download again")
		}
		return fmt.Sprintf("The assistant asks to download, from tenant %s into a new folder on this computer, %d patients, %d studies, %d series: %d files, %d bytes. Approve the download?",
			ask.tenant, seen.Patients, seen.Studies, seen.Series, seen.Files, seen.Bytes), nil
	})
	if err != nil {
		return "", err
	}
	return t.downloadRun(ctx, ask, seen, opts)
}

// downloadOptions makes the options of "dataset download" for an ask: the
// references, or the rows a search finds, frozen as the command freezes
// them. A search is read no further than one row past the bound, since each
// row holds at least one file.
func (t *mcpTools) downloadOptions(ctx context.Context, ask downloadAsk) (download.Options, error) {
	opts := download.Options{
		Client: t.c, Tenant: ask.tenant, Refs: ask.refs, Exclude: ask.excludes, Layout: ask.layout, Digest: true,
	}
	if ask.search == "" {
		return opts, nil
	}
	rows, err := t.a.searchRows(ctx, t.root, t.c, ask.tenant, searchLevels[ask.level], ask.search, mcpDownloadMaxFiles+1)
	if err != nil {
		return opts, t.fail(err)
	}
	switch {
	case len(rows) == 0:
		return opts, errors.New("NOT_FOUND: the search finds no " + ask.level)
	case len(rows) > mcpDownloadMaxFiles:
		return opts, tooLarge(fmt.Sprintf("the search finds more than %d rows", mcpDownloadMaxFiles))
	}
	opts.Refs = rows
	opts.Search = &download.SearchRecord{Level: ask.level, Condition: ask.search, At: t.a.env.Now()}
	// A frozen set past the bound is refused as its listing passes it.
	opts.MaxFrozen = mcpDownloadMaxFiles
	return opts, nil
}

// tooLarge is the refusal of a set past the bound of one call.
func tooLarge(what string) error {
	return fmt.Errorf("RESOURCE_EXHAUSTED: %s; one call downloads at most %d files and %d MiB: name less, or the person runs nopacs dataset download from the command line",
		what, mcpDownloadMaxFiles, mcpDownloadMaxBytes>>20)
}

// overBound refuses a plan past the bound of one call, or nil.
func overBound(p download.Plan) error {
	if p.Files > mcpDownloadMaxFiles || p.Bytes > mcpDownloadMaxBytes {
		return tooLarge(fmt.Sprintf("the set is %d files and %d MiB", p.Files, p.Bytes>>20))
	}
	return nil
}

// rowsDigest is the SHA-256 of a search's rows, sorted, or "" for a set
// named by references, which the arguments themselves bind.
func rowsDigest(opts download.Options) string {
	if opts.Search == nil {
		return ""
	}
	h := sha256.New()
	for _, r := range sortedRefs(opts.Refs) {
		_, _ = fmt.Fprintf(h, "%s\n", r)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// sortedRefs is a list of references as text, sorted.
func sortedRefs(list [][]string) []string {
	out := make([]string, len(list))
	for i, r := range list {
		out[i] = strings.Join(r, "/")
	}
	slices.Sort(out)
	return out
}

// downloadChange is the change a token's MAC binds: the tool, the tenant, the
// subfolder's name as asked (empty when the preview picked one), the layout
// and the set as asked. What the set came to is kept with the token
// (downloadSeen), so the confirmed call checks it without listing twice.
func downloadChange(ask downloadAsk) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00", ask.layout, ask.search, ask.level, strings.Join(sortedRefs(ask.refs), "\n"))
	_, _ = fmt.Fprintf(h, "%s", strings.Join(sortedRefs(ask.excludes), "\n"))
	return fmt.Sprintf("%s\n%s\n%s\n%s", toolDownloadData, ask.tenant, ask.name, hex.EncodeToString(h.Sum(nil)))
}

// downloadPreview answers the first call: the plan and a token for the
// change. Nothing is written.
func (t *mcpTools) downloadPreview(ctx context.Context, ask downloadAsk, opts download.Options) (string, error) {
	base := t.a.mcpFolder
	opts.PlanOnly = true
	// A plan makes no folder; it names one that is not there, so nothing is
	// counted as already downloaded.
	opts.Dir = filepath.Join(base.Name(), newStageName())
	planned, err := download.Run(ctx, opts)
	if err != nil {
		return "", t.downloadFail(err, opts.Dir, 0)
	}
	p := planned.Plan
	if p.Files == 0 {
		return "", errors.New("FAILED_PRECONDITION: the set holds no file to download")
	}
	if err := overBound(p); err != nil {
		return "", err
	}
	name := ask.name
	if name == "" {
		// A part drawn at random, so the same set asked for again gets a new
		// name rather than the one its first download made.
		name = "download-" + randomHex(4)
	}
	if _, err := base.Lstat(name); err == nil {
		return "", mcpInvalid("a file or folder named %q already exists in the folder: name another, or leave out \"name\"", name)
	}
	seen, err := json.Marshal(downloadSeen{Name: name, Rows: rowsDigest(opts), Patients: p.Patients, Studies: p.Studies, Series: p.Series, Files: p.Files, Bytes: p.Bytes, Digest: p.Digest})
	if err != nil {
		return "", errors.New("INTERNAL: the preview could not be kept")
	}
	token, exp, err := t.confirms.IssueKeeping(downloadChange(ask), string(seen))
	if err != nil {
		return "", errors.New("RESOURCE_EXHAUSTED: " + err.Error())
	}
	return boundedAnswer(map[string]any{
		"preview": true, "tenant": ask.tenant, "folder": name, "layout": layoutName(ask.layout),
		"plan":         map[string]any{"patients": p.Patients, "studies": p.Studies, "series": p.Series, "files": p.Files, "bytes": p.Bytes, "excluded": p.ExcludedFiles},
		"confirmToken": token,
		"expiresAt":    exp.UTC().Format(time.RFC3339),
		"next":         "Show this plan to the person: what would be downloaded (its counts and size) and the new subfolder it goes into. Only if they approve, call download_data again with exactly the same arguments and confirm_token set to confirmToken (leave name out if it was left out). It downloads only these files and refuses a set that changed. Nothing has been written.",
	})
}

// layoutName is a layout as the person writes it.
func layoutName(l string) string {
	if l == "" {
		return "plain"
	}
	return l
}

// downloadRun lists the set once more and, only when it is the set the
// preview showed, fetches it into a hidden folder inside the named folder,
// checked against what the archive announced, then gives that folder the
// subfolder's name. A folder made here is whole or absent: on any failure
// the hidden folder is removed and nothing is kept.
func (t *mcpTools) downloadRun(ctx context.Context, ask downloadAsk, seen downloadSeen, opts download.Options) (string, error) {
	base := t.a.mcpFolder
	if _, err := base.Lstat(seen.Name); err == nil {
		return "", mcpInvalid("a file or folder named %q already exists in the folder: name another", seen.Name)
	}
	st, err := newStage(base)
	if err != nil {
		return "", err
	}
	defer st.remove()
	opts.PlanOnly = false
	opts.Dir = st.out()
	// The file-set's ID is the subfolder's name, as the command's is its
	// directory's.
	opts.FileSetID = download.FileSetID(seen.Name)
	if opts.Search != nil {
		opts.SelectionPath = st.selection()
	}
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	var changed error
	opts.OnPlan = func(p download.Plan) {
		switch {
		case !seen.matches(p):
			changed = fmt.Errorf("FAILED_PRECONDITION: the set changed since the preview (it showed %d files and %d bytes; it now holds %d files and %d bytes, or other files); nothing was fetched or kept: preview the download again",
				seen.Files, seen.Bytes, p.Files, p.Bytes)
		default:
			changed = overBound(p)
		}
		if changed != nil {
			stop()
		}
	}
	opts.OnProgress = func(p download.Progress) {
		done, total := float64(p.Bytes), float64(p.BytesTotal)
		if p.BytesTotal == 0 {
			done, total = float64(p.Finished()), float64(p.FilesTotal)
		}
		mcp.ReportProgress(ctx, done, total, fmt.Sprintf("%d of %d files, %d of %d MiB", p.Finished(), p.FilesTotal, p.Bytes>>20, p.BytesTotal>>20))
	}
	res, err := download.Run(runCtx, opts)
	if changed != nil {
		return "", changed
	}
	if err != nil {
		return "", t.downloadFail(err, st.path(), seen.Files)
	}
	if failed := int64(len(res.Failures) + len(res.Removed)); failed > 0 {
		return "", fmt.Errorf("DATA_LOSS: %d of the %d files did not match the SHA-256 the archive announced, or are no longer held; nothing was kept: no subfolder was made and every file fetched was removed. Try again; if it fails again, the person runs nopacs dataset download from the command line, which names each file",
			failed, seen.Files)
	}
	files, bytes, err := st.finish(seen.Name)
	if err != nil {
		return "", err
	}
	doc := map[string]any{
		"downloaded": true, "tenant": ask.tenant, "folder": seen.Name, "layout": layoutName(ask.layout), "complete": true,
		"files": res.Total, "written": files, "bytes": bytes, "failed": 0,
		"plan": map[string]any{"patients": res.Plan.Patients, "studies": res.Plan.Studies, "series": res.Plan.Series, "files": res.Plan.Files, "bytes": res.Plan.Bytes},
		"next": fmt.Sprintf("The files are in the subfolder %q of the folder this server was started with, each checked against the SHA-256 the archive announced. Tell the person that name and the counts; no path of this computer is shown here.", seen.Name),
	}
	if res.Media != nil {
		doc["media"] = map[string]any{"instances": res.Media.Instances, "profile": res.Media.Profile}
	}
	return boundedAnswer(doc)
}
