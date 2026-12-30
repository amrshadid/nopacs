// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"regexp"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the screens of a tenant's download packages: the list, one
// package with the key that revokes it, and the steps that make one: what it
// holds (picked from the catalog) and its shape, the server's plan of it (the
// files, the bytes, the exact length of each archive, what is left out), and
// only then the package, whose link is drawn once on a screen of its own.

// packageRow is one row of the list of packages.
func packageRow(c *ctx, p *v1.DownloadPackage) row {
	return row{cells: []string{p.GetId(), output.PackageStatus(p, c.now()), num(p.GetFiles()), output.Human(p.GetBytes()), num(int64(p.GetParts())),
		listDate(p.GetExpireTime(), c.loc, "-"), output.Maker(p.GetKeyId()), p.GetDescription()}, ref: p}
}

// newPackageList makes the list of a tenant's packages, newest first: a key
// sees the packages it made, an admin all. a makes one after the plan is
// shown and r revokes the one under the cursor, after asking.
func newPackageList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicPackages, "Download packages of "+clean(tenant),
		[]column{{"ID", 8, 26}, {"STATUS", 6, 10}, {"FILES", 5, 9}, {"SIZE", 6, 10}, {"PARTS", 5, 5}, {"ENDS", 8, 10}, {"MADE BY", 8, 22}, {"DESCRIPTION", 8, 50}},
		"no download package; a: make one")
	if !packagesOffered(c) {
		l.empty = "no download package; a package belongs to the key that makes it, so connect with a key to make one (Home, Contexts)"
	}
	l.crumbText = "packages"
	l.cmd = "nopacs dataset package list " + clean(tenant)
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return packagesPage(c, l.id, l.gen, token, tenant) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		p, _ := r.ref.(*v1.DownloadPackage)
		s, cmd := newPackageScreen(c, tenant, p)
		return push(s, cmd)
	}
	if packagesOffered(c) {
		l.actions = []action{
			{key: "a", help: "make a package", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newPackageForm(c, tenant, ""), nil) }},
			{key: "r", help: "revoke", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				p, _ := ref.(*v1.DownloadPackage)
				return push(newRevokePackage(c, tenant, p.GetId()), nil)
			}},
		}
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// packagesOffered says whether the caller may make and revoke packages at
// all: never the local operator, which holds no key a package could belong to.
func packagesOffered(c *ctx) bool { return !c.acc.local() }

// packagesPage asks for one page of a tenant's packages, newest first.
func packagesPage(c *ctx, owner, gen int, token, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "dataset package list", func(ctx context.Context) (*v1.ListPackagesResponse, error) {
			return cl.Downloads.ListPackages(ctx, &v1.ListPackagesRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListPackagesResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetPackages()))
			for _, p := range r.GetPackages() {
				rows = append(rows, packageRow(c, p))
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// newPackageScreen shows one package and reads it again, so what a revoke
// made shows at once.
func newPackageScreen(c *ctx, tenant string, p *v1.DownloadPackage) (screen, tea.Cmd) {
	id := p.GetId()
	d := detailScreen{base: base{c.newID()}, heading: "Package " + clean(id), ref: p, topic: topicPackages, crumbText: "package " + clean(id), loading: true,
		cmd: "nopacs dataset package show " + clean(tenant) + " " + clean(id),
		panels: func(c *ctx, ref any) []panelSpec {
			p, _ := ref.(*v1.DownloadPackage)
			return packagePanels(c, p)
		}}
	d.refetch = func(c *ctx, owner int, _ any) tea.Cmd { return getPackage(c, owner, tenant, id) }
	if packagesOffered(c) {
		d.actions = []action{{key: "r", help: "revoke", group: "Change", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			p, _ := ref.(*v1.DownloadPackage)
			if p.GetRevokeTime() != nil {
				return say("package " + clean(id) + " is revoked already")
			}
			return push(newRevokePackage(c, tenant, id), nil)
		}}}
	}
	return d, d.refetch(c, d.id, p)
}

// getPackage reads one package whole.
func getPackage(c *ctx, owner int, tenant, id string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "dataset package show", func(ctx context.Context) (*v1.GetPackageResponse, error) {
			return cl.Downloads.GetPackage(ctx, &v1.GetPackageRequest{Tenant: tenant, Id: id})
		})
		return answer(res, err, func(r *v1.GetPackageResponse) tea.Msg { return detailMsg{ref: r.GetPackage()} })
	})
}

// packagePanels are the panels of a package: where it stands and what that
// means for its link, what it holds, its life, and what it left out.
func packagePanels(c *ctx, p *v1.DownloadPackage) []panelSpec {
	status := output.PackageStatus(p, c.now())
	standing := []pair{{"Status", status}}
	if note := output.PackageStateNote(p.GetState()); note != "" && status == output.PackageState(p.GetState()) {
		standing = append(standing, pair{"Means", note})
	}
	switch status {
	case "revoked":
		standing = append(standing, pair{"Means", "the link was ended on purpose and answers 410 Gone"})
	case "ended":
		standing = append(standing, pair{"Means", "the package is past its end: its link answers 410 Gone"})
	}
	if p.GetGoneReason() != "" {
		standing = append(standing, pair{"Gone because", p.GetGoneReason()})
	}
	holds := []pair{{"Files", num(p.GetFiles())}, {"Size", output.Human(p.GetBytes())}, {"Parts", num(int64(p.GetParts()))},
		{"Archive", output.PackageFormat(p.GetFormat()) + ", " + output.PackageLayout(p.GetLayout()) + " layout"}, {"Paths", p.GetPathTemplate()}}
	if p.GetPartBytes() > 0 {
		holds = append(holds, pair{"Part size", "at most " + output.Human(p.GetPartBytes())})
	}
	life := []pair{{"Made", whenText(c, p.GetCreateTime())}, {"Ends", whenText(c, p.GetExpireTime())}, {"By", keyWords(p.GetKeyId())}, {"For", p.GetDescription()}}
	if p.GetRevokeTime() != nil {
		life = append(life, pair{"Revoked", whenText(c, p.GetRevokeTime())})
	}
	panels := []panelSpec{rowsPanel(c, "Package", append([]pair{{"ID", p.GetId()}}, standing...)), rowsPanel(c, "What it holds", holds), rowsPanel(c, "Its life", life)}
	if len(p.GetLeftOut()) > 0 {
		var left []pair
		for _, l := range p.GetLeftOut() {
			left = append(left, pair{l.GetReference(), l.GetReason()})
		}
		panels = append(panels, rowsPanel(c, "Left out when it was made", left))
	}
	return panels
}

// The labels of the package form's fields.
const (
	lblPackageRef      = "Reference"
	lblPackageExclude  = "Exclude"
	lblPackageSearch   = "Search"
	lblPackageArchive  = "Archive"
	lblPackageLayout   = "Layout"
	lblPackageMeta     = "Metadata table"
	lblPackageTemplate = "Path template"
	lblPackageParts    = "Part size"
	lblPackageLife     = "Lifetime"
	lblPackageWhy      = "Description"
)

// The archives and layouts a package takes.
const (
	archiveTar  = "tar"
	archiveZip  = "zip"
	layoutPlain = "plain"
	layoutBagIt = "bagit"
	layoutMedia = "media"
)

// newPackageForm is the first step of a package: what it holds and its shape.
// With target given (a row of the catalog) the package holds that, and the
// marked rows may come along; without it the first field picks a patient,
// study or series from the catalog, and a search adds more.
func newPackageForm(c *ctx, tenant, target string) screen {
	fields := []formField{
		catalogField(lblPackageRef, "a patient, study or series for the package; enter opens the catalog", catalogSpec{tenant: tenant, shallowest: levelPatient, deepest: levelSeries}, target),
	}
	if others := othersMarked(c, tenant, target); target != "" && others > 0 {
		fields = append(fields, markedChoice(others, "all in the one package"))
	}
	fields = append(fields,
		formField{label: lblPackageExclude, hint: "references to take out, separated by commas; empty for none"},
		formField{label: lblPackageSearch, hint: "a search condition adds the series it finds; empty for none"},
		formField{label: lblPackageArchive, choices: []string{archiveTar, archiveZip}, hint: "a tar, or a ZIP of stored files"},
		formField{label: lblPackageLayout, choices: []string{layoutPlain, layoutBagIt, layoutMedia}, hint: "plain: the files and a manifest; bagit: a BagIt bag (RFC 8493); media: a DICOM file-set with a DICOMDIR, which takes no path template"},
		formField{label: lblPackageMeta, choices: []string{"none", "csv", "jsonl"}, hint: "a table of the files beside them (metadata.csv or metadata.jsonl): labels and technical attributes, never an identifying one"},
		formField{label: lblPackageTemplate, hint: "empty for {patient}/{study}/{series}/{instance}.dcm"},
		withKind(kindSize, formField{label: lblPackageParts, hint: "cut into archives of at most this size, from 64MiB, such as 4GiB; empty for one"}),
		withKind(kindDuration, formField{label: lblPackageLife, hint: "such as 12h or 7d, up to the tenant's limit; empty for the tenant's default"}),
		formField{label: lblPackageWhy, hint: "what it is for, in words that name no patient"})
	heading := "Make a download package in " + clean(tenant)
	if target != "" {
		heading = "Package " + clean(target)
	}
	f := formScreen{
		base: base{c.newID()}, heading: heading, verb: "plan", topic: topicPackages, refusal: true, fields: fields,
		intro: []string{
			"A package freezes a set as one archive behind one link that fetches without a key, until it ends or is revoked. Hand the link only to whom the fetch is meant for.",
			"The next screen shows the server's plan: the files, the bytes and each archive's length. Nothing is made until you choose to there.",
		},
	}
	f.cmdOf = func(f formScreen) string { return packageCommand(tenant, packageRefs(c, tenant, f), packageSpec(f)) }
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		refs := packageRefs(c, tenant, f)
		if len(refs) == 0 && f.valueOf(lblPackageSearch) == "" {
			return nil, fault.New(fault.Invalid, "pick what the package holds: enter opens the catalog, or give a search")
		}
		spec := packageSpec(f)
		return planPackage(c, f.id, tenant, refs, spec), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(packagePlanMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		return f, push(newPackageSummary(c, m, f), nil), true
	}
	return f
}

// packageSpec is the shape of a package as the form's fields hold it.
type packageSpecs struct {
	exclude                       []string
	search, archive, layout, tmpl string
	// snapshot is the dataset snapshot the package is of, alone.
	snapshot                         string
	metadata                         string
	partBytes, lifetime, description string
}

// packageSpec reads the shape fields of the form.
func packageSpec(f formScreen) packageSpecs {
	return packageSpecs{exclude: commaList(f.valueOf(lblPackageExclude)), search: f.valueOf(lblPackageSearch), archive: f.valueOf(lblPackageArchive),
		layout: f.valueOf(lblPackageLayout), metadata: f.valueOf(lblPackageMeta), tmpl: f.valueOf(lblPackageTemplate), partBytes: f.valueOf(lblPackageParts), lifetime: f.valueOf(lblPackageLife),
		description: f.valueOf(lblPackageWhy)}
}

// packageRefs are the references the form's package holds: the one picked, and
// the marked rows when the person chose to take them along.
func packageRefs(c *ctx, tenant string, f formScreen) []string {
	var refs []string
	if t := f.valueOf(lblPackageRef); t != "" {
		refs = append(refs, t)
	}
	if markedWanted(f) {
		for _, m := range c.marked.marked(tenant) {
			if !containsString(refs, m) {
				refs = append(refs, m)
			}
		}
	}
	return refs
}

// plainWord is a word a shell reads as itself.
var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// cmdWord is a word of the command shown beside a screen: as it is when a shell
// reads it as itself, else in single quotes.
func cmdWord(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return shellWord(s)
}

// packageCommand is the command of the command line that makes the package,
// with a placeholder for what is not picked yet.
func packageCommand(tenant string, refs []string, s packageSpecs) string {
	cmd := "nopacs dataset package create " + clean(tenant)
	if len(refs) == 0 && s.search == "" && s.snapshot == "" {
		cmd += " REFERENCE"
	}
	if s.snapshot != "" {
		cmd += " --snapshot " + cmdWord(s.snapshot)
	}
	for _, r := range refs {
		cmd += " " + cmdWord(r)
	}
	for _, x := range s.exclude {
		cmd += " --exclude " + cmdWord(x)
	}
	if s.search != "" {
		cmd += " --search " + cmdWord(s.search)
	}
	if s.archive == archiveZip {
		cmd += " --format zip"
	}
	if s.layout == layoutBagIt || s.layout == layoutMedia {
		cmd += " --layout " + s.layout
	}
	if s.metadata == "csv" || s.metadata == "jsonl" {
		cmd += " --metadata " + s.metadata
	}
	for _, o := range []struct{ flag, val string }{{"--path-template", s.tmpl}, {"--part-bytes", s.partBytes}, {"--lifetime", s.lifetime}, {"--description", s.description}} {
		if o.val != "" {
			cmd += " " + o.flag + " " + cmdWord(o.val)
		}
	}
	return cmd
}

// planRequest is the request the form's values make.
func planRequest(tenant string, refs []string, s packageSpecs) (*v1.PlanPackageRequest, error) {
	req := &v1.PlanPackageRequest{Tenant: tenant, References: refs, Exclude: s.exclude, Search: s.search, Dataset: s.snapshot, PathTemplate: s.tmpl, Description: s.description,
		Format: v1.PackageFormat_PACKAGE_FORMAT_TAR, Layout: v1.PackageLayout_PACKAGE_LAYOUT_PLAIN}
	if s.archive == archiveZip {
		req.Format = v1.PackageFormat_PACKAGE_FORMAT_ZIP
	}
	if s.layout == layoutBagIt {
		req.Layout = v1.PackageLayout_PACKAGE_LAYOUT_BAGIT
	}
	if s.layout == layoutMedia {
		req.Layout = v1.PackageLayout_PACKAGE_LAYOUT_MEDIA
	}
	switch s.metadata {
	case "csv":
		req.Metadata = v1.PackageMetadata_PACKAGE_METADATA_CSV
	case "jsonl":
		req.Metadata = v1.PackageMetadata_PACKAGE_METADATA_JSONL
	}
	if s.partBytes != "" {
		n, err := settings.ParseSize(s.partBytes)
		if err != nil {
			return nil, err
		}
		req.PartBytes = n
	}
	if s.lifetime != "" {
		d, err := settings.ParseDuration(s.lifetime)
		if err != nil {
			return nil, err
		}
		req.Lifetime = durationpb.New(d)
	}
	return req, nil
}

// packagePlanMsg is what the package would be as the server planned it.
type packagePlanMsg struct {
	tenant string
	req    *v1.PlanPackageRequest
	plan   *v1.PlanPackageResponse
	refs   []string
	spec   packageSpecs
}

// planPackage asks the server what the package would be, which makes nothing.
func planPackage(c *ctx, owner int, tenant string, refs []string, s packageSpecs) tea.Cmd {
	cl := c.client
	req, err := planRequest(tenant, refs, s)
	if err != nil {
		return func() tea.Msg { return failMsg{err} }
	}
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "dataset package create", func(ctx context.Context) (*v1.PlanPackageResponse, error) {
			return cl.Downloads.PlanPackage(ctx, req)
		})
		return answer(res, err, func(r *v1.PlanPackageResponse) tea.Msg {
			return packagePlanMsg{tenant: tenant, req: req, plan: r, refs: refs, spec: s}
		})
	})
}

// packageMadeMsg is the package made: the link is in it, and only here.
type packageMadeMsg struct {
	tenant string
	base   string
	res    *v1.CreatePackageResponse
}

// makePackage makes the package the plan was asked for.
func makePackage(c *ctx, owner int, m packagePlanMsg) tea.Cmd {
	cl := c.client
	req := &v1.CreatePackageRequest{Tenant: m.tenant, References: m.req.GetReferences(), Exclude: m.req.GetExclude(), Search: m.req.GetSearch(), Dataset: m.req.GetDataset(), Format: m.req.GetFormat(),
		Layout: m.req.GetLayout(), PathTemplate: m.req.GetPathTemplate(), PartBytes: m.req.GetPartBytes(), Lifetime: m.req.GetLifetime(), Description: m.req.GetDescription(), Metadata: m.req.GetMetadata()}
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "dataset package create", func(ctx context.Context) (*v1.CreatePackageResponse, error) {
			return cl.Downloads.CreatePackage(ctx, req)
		})
		return answer(res, err, func(r *v1.CreatePackageResponse) tea.Msg {
			return packageMadeMsg{tenant: m.tenant, base: cl.Base(), res: r}
		})
	})
}

// packageSummaryScreen is the plan of a package before it is made: what it
// would hold as the server counted it. s makes it, e goes back to the values,
// x leaves, and nothing is made until s.
type packageSummaryScreen struct {
	detailScreen
	m    packagePlanMsg
	form formScreen
	msg  string
	busy bool
}

// packageMakeMsg tells the summary to make the package.
type packageMakeMsg struct{}

// newPackageSummary builds the plan screen of a package.
func newPackageSummary(c *ctx, m packagePlanMsg, form formScreen) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Package: what it would hold", ref: m, topic: topicPackages, crumbText: "plan",
		cmd: packageCommand(m.tenant, m.refs, m.spec),
		panels: func(c *ctx, ref any) []panelSpec {
			m, _ := ref.(packagePlanMsg)
			return packageSummaryPanels(c, m)
		}}
	s := packageSummaryScreen{detailScreen: d, m: m, form: form}
	// The change of the values stands first, so the cursor starts on a key
	// that makes nothing: an enter pressed twice must not make a package.
	s.actions = []action{
		{key: "e", help: "change the values", group: "Package", do: func(c *ctx, _ screen, _ any) tea.Cmd { return back(false, "") }},
		{key: "s", help: "make the package", group: "Package", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return func() tea.Msg { return deliverMsg{to: s.id, msg: packageMakeMsg{}} }
		}},
		{key: "x", help: "cancel, making nothing", group: "Package", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return func() tea.Msg { return backMsg{n: 2} }
		}},
	}
	return s
}

// packageSummaryPanels are the panels of the plan: its shape, and what the
// server counted.
func packageSummaryPanels(c *ctx, m packagePlanMsg) []panelSpec {
	p := m.plan.GetPackage()
	var archive int64
	sample := [][]string{{"PART", "FILES", "ARCHIVE"}}
	for _, part := range m.plan.GetParts() {
		archive += part.GetArchiveBytes()
		if len(sample) <= 5 {
			sample = append(sample, []string{num(int64(part.GetNumber())), num(part.GetFiles()), output.Human(part.GetArchiveBytes())})
		}
	}
	plan := planView{notes: []string{"the archive's length is exact before the first byte, so a cut transfer resumes by range",
		"the link needs no key: whoever holds it fetches the archive until the package ends or is revoked"}}
	for _, l := range p.GetLeftOut() {
		plan.notes = append(plan.notes, "left out: "+l.GetReference()+": "+l.GetReason())
	}
	plan.counts = []planCount{{"Files", p.GetFiles(), ""}, {"Parts", int64(len(m.plan.GetParts())), "one link each"}}
	plan.bytes, plan.hasBytes = p.GetBytes(), true
	plan.sample = sample
	shape := []pair{{"Archive", output.PackageFormat(p.GetFormat()) + ", " + output.PackageLayout(p.GetLayout()) + " layout, " + output.Human(archive) + " in all"}, {"Paths", p.GetPathTemplate()}}
	if m.spec.lifetime != "" {
		shape = append(shape, pair{"Lives", m.spec.lifetime})
	}
	if p.GetDescription() != "" {
		shape = append(shape, pair{"For", p.GetDescription()})
	}
	return []panelSpec{
		rowsPanel(c, "The package", shape),
		{title: "What it would hold", wide: true, lines: func(inner int) []string { return planLines(c.st, plan, inner) }},
	}
}

// update makes the package on its own message and takes the answer: the link
// screen replaces this one and the form under it.
func (s packageSummaryScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case packageMakeMsg:
		if s.busy {
			return s, nil
		}
		s.busy, s.msg = true, ""
		return s, makePackage(c, s.id, s.m)
	case packageMadeMsg:
		s.busy = false
		sc, cmd := newPackageLink(c, msg)
		return s, backThen(2, "package "+clean(msg.res.GetPackage().GetId())+" made", tea.Batch(push(sc, cmd)))
	case failMsg:
		s.busy = false
		s.msg = refusalLine(msg.err)
		return s, nil
	case canceledMsg:
		s.busy = false
		return s, nil
	}
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}

// view is the detail screen's, with why the last attempt was refused, or that
// it is under way, at the foot.
func (s packageSummaryScreen) view(c *ctx) []string {
	lines := s.detailScreen.view(c)
	switch {
	case s.busy:
		lines = append(lines, c.st.faint("making; esc cancels"))
	case s.msg != "":
		for _, l := range wrap(clean(s.msg), c.w) {
			lines = append(lines, c.st.bad(l))
		}
	}
	return lines
}

// packageLinkSet is the package made, kept for the one screen that draws its
// link.
type packageLinkSet struct {
	base  string
	pkg   *v1.DownloadPackage
	parts []*v1.PackagePart
}

// packageLinkScreen shows the link of a package just made; the first part's
// is copied to the clipboard when the screen opens. The link is a credential:
// it is drawn here and in no other view, and never written into the command
// shown beside a screen, a note or a log.
type packageLinkScreen struct {
	detailScreen
}

// newPackageLink makes the screen of a package's link.
func newPackageLink(c *ctx, m packageMadeMsg) (screen, tea.Cmd) {
	set := &packageLinkSet{base: m.base, pkg: m.res.GetPackage(), parts: m.res.GetParts()}
	d := detailScreen{base: base{c.newID()}, heading: "Link of package " + clean(set.pkg.GetId()), ref: set, topic: topicPackages, crumbText: "link"}
	d.cmd = "nopacs dataset package show " + clean(m.tenant) + " " + clean(set.pkg.GetId())
	d.body = packageLinkBody
	var cmd tea.Cmd
	if len(set.parts) > 0 {
		cmd = tea.SetClipboard(set.base + set.parts[0].GetUrl())
	}
	return packageLinkScreen{detailScreen: d}, cmd
}

// update lets the detail screen take every key: nothing here changes the link.
func (s packageLinkScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}

// packageLinkBody draws the link: when the package ends, what holding it
// means, then each part with its size and its URL whole, broken over lines
// with no margin so a person can select it.
func packageLinkBody(c *ctx, ref any) []string {
	set, _ := ref.(*packageLinkSet)
	if set == nil {
		return nil
	}
	lines := hangLines("Package  ", clean(set.pkg.GetId())+": "+num(set.pkg.GetFiles())+" files, "+output.Human(set.pkg.GetBytes()), c.w)
	lines = append(lines, hangLines("Ends     ", whenText(c, set.pkg.GetExpireTime()), c.w)...)
	lines = append(lines, c.st.bad("This is the only time the link is shown. It will not be shown again."))
	lines = append(lines, hangLines("Copied   ", "the first link, to the terminal's clipboard where it allows it (OSC 52); otherwise copy it from below", c.w)...)
	lines = append(lines, hangLines("Holding  ", "the link fetches the archive without a key until the package ends or is revoked: hand it only to whom the fetch is meant for", c.w)...)
	lines = append(lines, hangLines("Resume   ", "an interrupted fetch resumes by range: curl -C -", c.w)...)
	if set.pkg.GetState() == v1.PackageState_PACKAGE_STATE_PREPARING {
		lines = append(lines, hangLines("State    ", "preparing: the link answers 503 and a retry later, until the package is ready", c.w)...)
	}
	for _, p := range set.parts {
		lines = append(lines, "", c.st.bold(trunc("part "+num(int64(p.GetNumber()))+", "+num(p.GetFiles())+" files, "+output.Human(p.GetArchiveBytes()), c.w)))
		url := clean(set.base + p.GetUrl())
		for url != "" {
			head := cutAt(url, c.w)
			lines = append(lines, head)
			url = url[len(head):]
		}
	}
	return lines
}

// newRevokePackage asks for the package's id to be typed: a revoked link
// answers 410 Gone at once and a transfer under way is cut.
func newRevokePackage(c *ctx, tenant, id string) screen {
	f := formScreen{
		base:     base{c.newID()},
		heading:  "Revoke package " + clean(id),
		intro:    []string{"The link of the package stops serving at once: its next request, and the next range of a transfer under way, is answered 410 Gone. It cannot be undone: make a new package for whoever should fetch again."},
		fields:   []formField{{label: "Type the id", hint: id}},
		want:     id,
		confirms: true,
		verb:     "revoke",
		pop:      1,
		topic:    topicPackages,
		cmd:      "nopacs dataset package revoke " + clean(tenant) + " " + clean(id) + " --yes",
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) { return revokePackage(c, f.id, tenant, id), nil }
	return f
}

// revokePackage ends a package's link.
func revokePackage(c *ctx, owner int, tenant, id string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "dataset package revoke", func(ctx context.Context) (*v1.RevokePackageResponse, error) {
			return cl.Downloads.RevokePackage(ctx, &v1.RevokePackageRequest{Tenant: tenant, Id: id})
		})
		if err != nil {
			return failMsg{err}
		}
		return actionDoneMsg{note: "package " + res.GetPackage().GetId() + " revoked: its link now answers 410 Gone"}
	})
}
