// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/download"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/mcp"
)

// toolDownloadData is the tool that takes archived files to the folder of
// this computer the server was started with.
const toolDownloadData = "download_data"

// The bounds of a download an assistant starts: it answers within one call's
// time, and a larger one is the person's to run from the command line, which
// follows progress, resumes and may take as long as it takes.
const (
	mcpDownloadMaxFiles = 2_000
	mcpDownloadMaxBytes = 1 << 30
)

// downloadName is what a new subfolder of the named folder may be called: one
// path component of letters, digits, dot, underscore and hyphen, not starting
// with a dot, so it can be neither a path nor a hidden entry nor "..".
var downloadName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// downloadTools is the tool that downloads into the folder this server was
// started with (nopacs mcp --folder).
func (t *mcpTools) downloadTools() []mcp.Tool {
	return []mcp.Tool{{
		Name: toolDownloadData, Title: "Download data into the folder",
		Description: "Download archived DICOM files, byte for byte and checked against the SHA-256 the archive announced, into a NEW subfolder of the folder this server was started with (nopacs mcp --folder; without it this tool refuses). Use it when a person wants data on this computer. Name the set by refs (each patient, patient/study, patient/study/series or patient/study/series/instance, by label, as list_patients, list_studies, list_series and search answer them) or by search, a condition of the search tool with level, never both; exclude takes parts out. A change takes two calls: the first answers the plan (patients, studies, series, files, bytes, the subfolder's name) and a confirm_token and writes nothing; show it to the person, and only if they approve call again with the same arguments and confirm_token (single-use, 5 minutes). The token is bound to the set as the preview saw it: a set that changed in between asks for a new preview. One call takes at most 2,000 files and 1 GiB: a larger set is the person's to run from the command line (nopacs dataset download TENANT ... --out DIR). The subfolder is made by this call and must not exist; nothing outside the folder is read or written, no link is followed. The answer holds the subfolder's name (inside the folder), counts and what failed, never a path of this computer, and only what the key may read: a masked key downloads the instances archived de-identified, as the command line does. Needs first: list_series, list_studies or search to know what to name. Next: tell the person the subfolder's name; for a link a platform fetches instead of a copy here, manage_packages (dataset package create). The command line's equivalent is nopacs dataset download TENANT REF... --out DIR (--plan for the plan).",
		InputSchema: schema([]string{"tenant"}, schemaTenant,
			`"refs": {"type": "array", "items": {"type": "string"}, "maxItems": 100, "description": "What to download, each patient[/study[/series[/instance]]] by label. Example: [\"pat-01/stu-01\"]. Give refs or search."}`,
			`"exclude": {"type": "array", "items": {"type": "string"}, "maxItems": 100, "description": "Parts to take out of the set, written as refs. Example: [\"pat-01/stu-01/ser-2\"]."}`,
			`"search": {"type": "string", "description": "Download every row a search condition finds (written as in the search tool; read nopacs://guide/conditions). The set is frozen when the plan is made. Give refs or search."}`,
			`"level": {"type": "string", "enum": ["series", "study", "patient", "instance"], "description": "With search: what each row is, series when not given; each row is downloaded whole, an instance row being one file."}`,
			`"layout": {"type": "string", "enum": ["plain", "bagit", "media", "bagit,media"], "description": "plain (the default): patient/study/series/instance.dcm; bagit: a BagIt bag (RFC 8493); media: a DICOM file-set with its DICOMDIR (PS3.10); bagit,media: the file-set inside the bag."}`,
			`"name": {"type": "string", "description": "The new subfolder's name: letters, digits, dot, underscore, hyphen, at most 64, not starting with a dot. Leave it out and the preview picks one, which the confirming call must repeat. Example: \"mr-thin-2024\"."}`,
			`"confirm_token": {"type": "string", "description": "The confirm_token of this download's preview, given only after the person approved it. Leave it out to get the plan."}`),
		OutputSchema: outputSchema(boolMember("preview"), boolMember("downloaded"), boolMember("complete"), textMember("folder"), textMember("layout"), objectMember("plan"), textMember("confirmToken"), textMember("expiresAt"), textMember("next")),
		OwnMembers:   []string{"next", "confirmToken", "expiresAt", "folder", "layout"},
		Changes:      true, Idempotent: false,
		Call: t.downloadData,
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
		return d, mcpInvalid(`"name" is one new folder's name: 1 to 64 letters, digits, dot, underscore or hyphen, not starting with a dot`)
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
	// The files are fetched and checked in a private folder of this program's
	// own, then written into the named folder through its handle, so what a
	// swapped link could reach is never a path of the person's.
	stage, err := os.MkdirTemp("", "nopacs-download-")
	if err != nil {
		return "", errors.New("INTERNAL: no scratch folder could be made for the download")
	}
	defer func() { _ = os.RemoveAll(stage) }()
	out := filepath.Join(stage, "out")

	opts, err := t.downloadOptions(ctx, ask, out)
	if err != nil {
		return "", err
	}
	opts.PlanOnly = true
	planned, err := download.Run(ctx, opts)
	if err != nil {
		return "", t.downloadFail(err, stage)
	}
	p := planned.Plan
	switch {
	case p.Files == 0:
		return "", errors.New("FAILED_PRECONDITION: the set holds no file to download")
	case p.Files > mcpDownloadMaxFiles || p.Bytes > mcpDownloadMaxBytes:
		return "", fmt.Errorf("RESOURCE_EXHAUSTED: the set is %d files and %d MiB; one call downloads at most %d files and %d MiB: name less, or the person runs nopacs dataset download from the command line",
			p.Files, p.Bytes>>20, mcpDownloadMaxFiles, mcpDownloadMaxBytes>>20)
	}
	change := downloadChange(ask, opts, p)
	name := ask.name
	if name == "" {
		sum := sha256.Sum256([]byte(change))
		name = "download-" + hex.EncodeToString(sum[:5])
		change = downloadChange(downloadAsk{tenant: ask.tenant, name: name, layout: ask.layout, search: ask.search, level: ask.level, refs: ask.refs, excludes: ask.excludes}, opts, p)
	}
	if _, err := base.Lstat(name); err == nil {
		return "", mcpInvalid("a file or folder named %q already exists in the folder: name another, or leave out \"name\"", name)
	}
	if ask.confirm == "" {
		return t.downloadPreview(ask, name, p, change)
	}
	if _, err := t.confirms.Redeem(ask.confirm, change); err != nil {
		return "", errors.New("FAILED_PRECONDITION: " + err.Error())
	}
	return t.downloadRun(ctx, ask, name, opts, stage, out)
}

// downloadOptions makes the options of "dataset download" for an ask: the
// references, or the rows a search finds, frozen as the command freezes them.
func (t *mcpTools) downloadOptions(ctx context.Context, ask downloadAsk, out string) (download.Options, error) {
	opts := download.Options{
		Client: t.c, Tenant: ask.tenant, Refs: ask.refs, Exclude: ask.excludes, Dir: out, Layout: ask.layout,
	}
	if ask.search == "" {
		return opts, nil
	}
	rows, err := t.a.searchRows(ctx, t.root, t.c, ask.tenant, searchLevels[ask.level], ask.search)
	if err != nil {
		return opts, t.fail(err)
	}
	if len(rows) == 0 {
		return opts, errors.New("NOT_FOUND: the search finds no " + ask.level)
	}
	opts.Refs = rows
	opts.Search = &download.SearchRecord{Level: ask.level, Condition: ask.search, At: t.a.env.Now()}
	return opts, nil
}

// downloadChange is the change a token binds: the tenant, the subfolder, the
// layout, the set asked for and the plan it came to (what it holds in
// patients, studies, series, files and bytes), so what is downloaded is what
// the preview showed and a set that grew or shrank in between asks for a new
// preview.
func downloadChange(ask downloadAsk, opts download.Options, p download.Plan) string {
	h := sha256.New()
	texts := func(list [][]string) []string {
		out := make([]string, len(list))
		for i, r := range list {
			out[i] = strings.Join(r, "/")
		}
		slices.Sort(out)
		return out
	}
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\x00", ask.tenant, ask.layout, ask.search, ask.level, strings.Join(texts(opts.Refs), "\n"))
	fmt.Fprintf(h, "%s\x00%d %d %d %d %d", strings.Join(texts(ask.excludes), "\n"), p.Patients, p.Studies, p.Series, p.Files, p.Bytes)
	return fmt.Sprintf("%s\n%s\n%s\n%s", toolDownloadData, ask.tenant, ask.name, hex.EncodeToString(h.Sum(nil)))
}

// downloadPreview answers the first call: the plan and a token for the
// change. Nothing is written.
func (t *mcpTools) downloadPreview(ask downloadAsk, name string, p download.Plan, change string) (string, error) {
	token, exp, err := t.confirms.Issue(change)
	if err != nil {
		return "", errors.New("RESOURCE_EXHAUSTED: " + err.Error())
	}
	return boundedAnswer(map[string]any{
		"preview": true, "tenant": ask.tenant, "folder": name, "layout": layoutName(ask.layout),
		"plan":         map[string]any{"patients": p.Patients, "studies": p.Studies, "series": p.Series, "files": p.Files, "bytes": p.Bytes, "excluded": p.ExcludedFiles},
		"confirmToken": token,
		"expiresAt":    exp.UTC().Format(time.RFC3339),
		"next":         "Show this plan to the person: what would be downloaded (its counts and size) and the new subfolder it goes into. Only if they approve, call download_data again with the same arguments and confirm_token set to confirmToken (leave name as it is, or set it to folder). Nothing has been written.",
	})
}

// layoutName is a layout as the person writes it.
func layoutName(l string) string {
	if l == "" {
		return "plain"
	}
	return l
}

// downloadRun fetches the set into the scratch folder, checked against what
// the archive announced, and writes it into the new subfolder through the
// folder's handle. A failure removes what it began, so a folder made here is
// whole or absent.
func (t *mcpTools) downloadRun(ctx context.Context, ask downloadAsk, name string, opts download.Options, stage, out string) (string, error) {
	base := t.a.mcpFolder
	opts.PlanOnly = false
	// The file-set's ID is the subfolder's name, as the command's is its
	// directory's.
	opts.FileSetID = download.FileSetID(name)
	if opts.Search != nil {
		opts.SelectionPath = out + ".selection.json"
	}
	res, err := download.Run(ctx, opts)
	if err != nil {
		return "", t.downloadFail(err, stage)
	}
	// Made by this call, so it cannot be a link someone else put there: Mkdir
	// refuses a name that exists, and the handle opened on it reaches nothing
	// outside it.
	if err := base.Mkdir(name, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", mcpInvalid("a file or folder named %q already exists in the folder: name another", name)
		}
		return "", errors.New("INTERNAL: the subfolder could not be made in the folder")
	}
	done := false
	defer func() {
		if !done {
			_ = base.RemoveAll(name)
		}
	}()
	sub, err := base.OpenRoot(name)
	if err != nil {
		return "", errors.New("INTERNAL: the subfolder could not be opened")
	}
	defer func() { _ = sub.Close() }()
	copied, err := copyDownload(ctx, stage, sub)
	if err != nil {
		return "", err
	}
	done = true
	complete := len(res.Failures) == 0 && len(res.Removed) == 0
	doc := map[string]any{
		"downloaded": true, "tenant": ask.tenant, "folder": name, "layout": layoutName(ask.layout), "complete": complete,
		"files": res.Total, "bytes": res.Bytes, "written": copied, "failed": len(res.Failures), "removed": len(res.Removed), "changed": res.Changed,
		"plan": map[string]any{"patients": res.Plan.Patients, "studies": res.Plan.Studies, "series": res.Plan.Series, "files": res.Plan.Files, "bytes": res.Plan.Bytes},
	}
	if res.Media != nil {
		doc["media"] = map[string]any{"instances": res.Media.Instances, "profile": res.Media.Profile}
	}
	if complete {
		doc["next"] = fmt.Sprintf("The files are in the subfolder %q of the folder this server was started with, each checked against the SHA-256 the archive announced. Tell the person that name and the counts; no path of this computer is shown here.", name)
	} else {
		doc["next"] = fmt.Sprintf("Some files did not match what the archive announced or are no longer held, and were left out of %q; every other file was fetched and checked. Tell the person how many (failed, removed): the person runs the same download from the command line, which names each file.", name)
	}
	return boundedAnswer(doc)
}

// copyDownload copies the downloaded tree (the "out" folder of the scratch
// folder) into dst, every file private to the person, refusing anything that
// is not a plain folder or file. The scratch folder is this program's own and
// made a moment ago; reading it through a handle keeps even that from
// following a link. It returns how many files it wrote.
func copyDownload(ctx context.Context, stage string, dst *os.Root) (int64, error) {
	src, err := os.OpenRoot(stage)
	if err != nil {
		return 0, errors.New("INTERNAL: the downloaded files could not be read back")
	}
	defer func() { _ = src.Close() }()
	var n int64
	err = fs.WalkDir(src.FS(), "out", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, _ := filepath.Rel("out", filepath.FromSlash(p))
		if rel == "." {
			return nil
		}
		switch {
		case d.IsDir():
			return dst.MkdirAll(rel, 0o700)
		case !d.Type().IsRegular():
			return errors.New("not a plain file")
		}
		in, err := src.Open(filepath.FromSlash(p))
		if err != nil {
			return err
		}
		defer func() { _ = in.Close() }()
		w, err := dst.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		if _, err := io.Copy(w, in); err != nil {
			_ = w.Close()
			return err
		}
		n++
		return w.Close()
	})
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, errors.New("INTERNAL: the downloaded files could not be written into the folder")
	}
	return n, nil
}

// downloadFail words an error of the download as a tool error: the archive's
// answers as every tool words them, a refusal of this program's own as its
// kind, and never the scratch folder's path.
func (t *mcpTools) downloadFail(err error, stage string) error {
	var ce *client.CallError
	if _, detailed := client.DetailOf(err); detailed || errors.As(err, &ce) {
		return t.fail(err)
	}
	msg := strings.ReplaceAll(fault.Message(err), stage, "the scratch folder")
	switch fault.KindOf(err) {
	case fault.Invalid:
		return errors.New("INVALID_ARGUMENT: " + msg)
	case fault.NotFound:
		return errors.New("NOT_FOUND: " + msg)
	case fault.Precondition:
		return errors.New("FAILED_PRECONDITION: " + msg)
	case fault.DataLoss:
		return errors.New("DATA_LOSS: " + msg)
	}
	return t.fail(err)
}
