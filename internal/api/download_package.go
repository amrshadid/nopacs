// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/pack"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// downloadService is DownloadService: download packages, sets of instances
// frozen when they are made and served by one link as one archive.
type downloadService struct{ c *core }

var _ nopacsv1connect.DownloadServiceHandler = downloadService{}

// The details of a package's entries: counts and shapes, never a label, a
// condition or an identifier of a patient.
const (
	detailPackage        = "package"
	detailRefs           = "references"
	detailExcluded       = "exclude"
	detailSearch         = "search"
	detailPackFormat     = "format"
	detailPackLayout     = "layout"
	detailPackFiles      = "files"
	detailPackParts      = "parts"
	detailPackBytes      = "bytes"
	detailPlan           = "plan"
	detailPart           = "part"
	detailTransferSyntax = "transfer_syntax"
	detailMetadata       = "metadata"
)

// The bounds of what one request names.
const (
	// maxPackageRefs bounds the references, and the exclusions, of a request.
	maxPackageRefs = 100_000
	// maxPackageRefBytes bounds one reference's text: three labels, an
	// instance id and their slashes.
	maxPackageRefBytes = 3*128 + 64 + 3
	// tokenBytes is the size of a link's secret: 256 bits from the operating
	// system's random source.
	tokenBytes = 32
)

// packageAsk is what CreatePackage and PlanPackage read of their request.
type packageAsk struct {
	tenant         string
	references     []string
	exclude        []string
	search         string
	format         v1.PackageFormat
	layout         v1.PackageLayout
	template       string
	partBytes      int64
	life           time.Duration
	hasLife        bool
	description    string
	transferSyntax string
	metadata       v1.PackageMetadata
	dataset        string
}

// askOfCreate reads a CreatePackageRequest.
func askOfCreate(r *v1.CreatePackageRequest) packageAsk {
	a := packageAsk{tenant: r.GetTenant(), references: r.GetReferences(), exclude: r.GetExclude(), search: r.GetSearch(), format: r.GetFormat(),
		layout: r.GetLayout(), template: r.GetPathTemplate(), partBytes: r.GetPartBytes(), description: r.GetDescription(), transferSyntax: r.GetTransferSyntax(), metadata: r.GetMetadata(), dataset: r.GetDataset()}
	if r.GetLifetime() != nil {
		a.hasLife = true
		a.life = r.GetLifetime().AsDuration()
	}
	return a
}

// askOfPlan reads a PlanPackageRequest.
func askOfPlan(r *v1.PlanPackageRequest) packageAsk {
	a := packageAsk{tenant: r.GetTenant(), references: r.GetReferences(), exclude: r.GetExclude(), search: r.GetSearch(), format: r.GetFormat(),
		layout: r.GetLayout(), template: r.GetPathTemplate(), partBytes: r.GetPartBytes(), description: r.GetDescription(), transferSyntax: r.GetTransferSyntax(), metadata: r.GetMetadata(), dataset: r.GetDataset()}
	if r.GetLifetime() != nil {
		a.hasLife = true
		a.life = r.GetLifetime().AsDuration()
	}
	return a
}

// askDetails are what the request's entry keeps of an ask: how many
// references and exclusions, whether a search, the shape.
func askDetails(a packageAsk, plan bool) map[string]string {
	d := map[string]string{
		detailRefs:       strconv.Itoa(len(a.references)),
		detailExcluded:   strconv.Itoa(len(a.exclude)),
		detailPackFormat: formatName(a.format),
		detailPackLayout: layoutName(a.layout),
	}
	if a.search != "" {
		d[detailSearch] = presentValue
	}
	if a.dataset != "" {
		d[detailDataset] = jobObject(a.dataset)
	}
	if a.transferSyntax != "" {
		d[detailTransferSyntax] = a.transferSyntax
	}
	if m := metadataName(a.metadata); m != "" {
		d[detailMetadata] = string(m)
	}
	if plan {
		d[detailPlan] = "true"
	}
	return d
}

// formatName and layoutName name what a request asks for, with the default
// for unspecified, in the words the port keeps.
func formatName(f v1.PackageFormat) string {
	if f == v1.PackageFormat_PACKAGE_FORMAT_ZIP {
		return string(tenant.PackageZip)
	}
	return string(tenant.PackageTar)
}

func layoutName(l v1.PackageLayout) string {
	switch l {
	case v1.PackageLayout_PACKAGE_LAYOUT_BAGIT:
		return string(tenant.PackageBagIt)
	case v1.PackageLayout_PACKAGE_LAYOUT_MEDIA:
		return string(tenant.PackageMedia)
	}
	return string(tenant.PackagePlain)
}

// metadataName is the port's table of a request's, none for unspecified.
func metadataName(m v1.PackageMetadata) tenant.PackageMetadata {
	switch m {
	case v1.PackageMetadata_PACKAGE_METADATA_CSV:
		return tenant.PackageMetaCSV
	case v1.PackageMetadata_PACKAGE_METADATA_JSONL:
		return tenant.PackageMetaJSONL
	}
	return tenant.PackageMetaNone
}

// metadataOf is the contract's table of the port's, never unspecified.
func metadataOf(m tenant.PackageMetadata) v1.PackageMetadata {
	switch m {
	case tenant.PackageMetaCSV:
		return v1.PackageMetadata_PACKAGE_METADATA_CSV
	case tenant.PackageMetaJSONL:
		return v1.PackageMetadata_PACKAGE_METADATA_JSONL
	}
	return v1.PackageMetadata_PACKAGE_METADATA_NONE
}

// formatOf and layoutOf are the contract's values of the port's.
func formatOf(f tenant.PackageFormat) v1.PackageFormat {
	if f == tenant.PackageZip {
		return v1.PackageFormat_PACKAGE_FORMAT_ZIP
	}
	return v1.PackageFormat_PACKAGE_FORMAT_TAR
}

func layoutOf(l tenant.PackageLayout) v1.PackageLayout {
	switch l {
	case tenant.PackageBagIt:
		return v1.PackageLayout_PACKAGE_LAYOUT_BAGIT
	case tenant.PackageMedia:
		return v1.PackageLayout_PACKAGE_LAYOUT_MEDIA
	}
	return v1.PackageLayout_PACKAGE_LAYOUT_PLAIN
}

// packageStateOf returns the contract's state of the port's.
func packageStateOf(s tenant.PackageState) v1.PackageState {
	switch s {
	case tenant.PackageReady:
		return v1.PackageState_PACKAGE_STATE_READY
	case tenant.PackagePreparing:
		return v1.PackageState_PACKAGE_STATE_PREPARING
	case tenant.PackageGone:
		return v1.PackageState_PACKAGE_STATE_GONE
	}
	return v1.PackageState_PACKAGE_STATE_UNSPECIFIED
}

// maxLeftOutAnswered is the most references an answer names as left out of a
// package. A package may leave out tenant.MaxPackageLeftOut, whose rows would
// pass the size of a message: the answer would fail once the package was made,
// and its link, said once, would be lost. The package's left-out.txt names
// every one.
const maxLeftOutAnswered = 1000

// packageMessage returns a package as the contract writes it.
func packageMessage(p tenant.Package, left []tenant.PackageLeftOut) *v1.DownloadPackage {
	m := &v1.DownloadPackage{Id: p.ID, State: packageStateOf(p.State), CreateTime: timestamp(p.Created), ExpireTime: timestamp(p.Expires),
		RevokeTime: timestamp(p.Revoked), Format: formatOf(p.Format), Layout: layoutOf(p.Layout), PathTemplate: p.PathTemplate, PartBytes: p.PartBytes,
		Files: p.Files, Bytes: p.Bytes, Parts: int32(p.Parts), Description: p.Description, GoneReason: p.GoneReason, KeyId: p.OwnerKey, Masked: p.Masked, Metadata: metadataOf(p.Metadata)} //nolint:gosec // G115: bounded by the part count.
	named := left[:min(len(left), maxLeftOutAnswered)]
	for _, l := range named {
		m.LeftOut = append(m.LeftOut, &v1.PackageLeftOut{Reference: l.Ref, Reason: l.Reason})
	}
	if more := len(left) - len(named); more > 0 {
		m.LeftOut = append(m.LeftOut, &v1.PackageLeftOut{Reason: strconv.Itoa(more) + " more left out: left-out.txt in the package names each"})
	}
	return m
}

// checkRefs checks a list of references a request gives, each
// patient[/study[/series[/instance]]], and returns them split.
func checkRefs(field string, in []string) ([][]string, error) {
	if len(in) > maxPackageRefs {
		return nil, invalid(field, "names at most "+strconv.Itoa(maxPackageRefs)+" references")
	}
	out := make([][]string, 0, len(in))
	for i, text := range in {
		if len(text) > maxPackageRefBytes || text == "" {
			return nil, invalid(field, "reference "+strconv.Itoa(i+1)+" is not patient[/study[/series[/instance]]] by labels")
		}
		parts := strings.Split(text, "/")
		if len(parts) > 4 {
			return nil, invalid(field, "reference "+strconv.Itoa(i+1)+" is not patient[/study[/series[/instance]]] by labels")
		}
		for j, part := range parts {
			if labelField(field, part) != nil || (j == 3 && len(part) > 64) {
				return nil, invalid(field, "reference "+strconv.Itoa(i+1)+" holds a part that is not a label (1 to 128 of A-Z, a-z, 0-9, \".\", \"_\" and \"-\"; an instance id at most 64)")
			}
		}
		out = append(out, parts)
	}
	return out, nil
}

// checkDescription returns an Invalid error unless s can describe a package.
func checkDescription(s string) error {
	if len(s) > tenant.MaxPackageDescription || !utf8.ValidString(s) {
		return invalid("description", "is at most "+strconv.Itoa(tenant.MaxPackageDescription)+" bytes of UTF-8")
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7F {
			return invalid("description", "holds no control character")
		}
	}
	return nil
}

// newToken returns a link's token and the SHA-256 the tenant keeps of it:
// the prefix of its kind, which tells what it is wherever it is found, and 32
// random bytes in base64url without padding (secret.LinkTokenLength
// characters), a word a path carries as it is.
func newToken(prefix string) (string, tenant.SHA256) {
	b := make([]byte, tokenBytes)
	_, _ = rand.Read(b)
	tok := prefix + base64.RawURLEncoding.EncodeToString(b)
	return tok, tokenHash(tok)
}

// tokenHash returns the SHA-256 the tenant keeps of a token.
func tokenHash(tok string) tenant.SHA256 { return sha256.Sum256([]byte(tok)) }

// partsOf returns the contract's parts, from their sizes and file counts,
// with the token's URLs when token is not empty.
func partsOf(tenantName, token string, files []int64, sizes []int64) []*v1.PackagePart {
	out := make([]*v1.PackagePart, len(sizes))
	for i := range sizes {
		out[i] = &v1.PackagePart{Number: int32(i + 1), Files: files[i], ArchiveBytes: sizes[i]} //nolint:gosec // G115: bounded by the member count.
		if token != "" {
			out[i].Url = PackagePath(tenantName, token, i+1)
		}
	}
	return out
}

// CreatePackage resolves a set, freezes it as a package and answers its
// token once.
func (s downloadService) CreatePackage(ctx context.Context, req *v1.CreatePackageRequest) (*v1.CreatePackageResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.DownloadServiceCreatePackageProcedure)
	if err != nil {
		return nil, err
	}
	ask := askOfCreate(req)
	p, st, err := c.inTenant(ctx, d, ask.tenant, askDetails(ask, false))
	if err != nil {
		return nil, err
	}
	fail := func(err error) error { return c.failIn(d, st, err) }
	if d.Principal().KeyID() == "" {
		return nil, fail(tenant.Precondition("a package's link is made by a key, which revoking ends; the local socket's caller holds none, so it uses a key to make one"))
	}
	// The per-key bound is judged before the plan, which may read instances
	// to fill their CRC-32: a key at its bound causes no storage read. The
	// port counts again inside the transaction that stores the package.
	per, err := c.values().OnTenant(st).DownloadPackagesPerKey(ctx)
	if err != nil {
		return nil, fail(err)
	}
	if err := c.checkPackagesPerKey(ctx, p, d.Principal().KeyID(), per, c.now()); err != nil {
		return nil, fail(err)
	}
	release, err := c.takePlan(d)
	if err != nil {
		return nil, fail(err)
	}
	defer release()
	plan, err := c.planPackage(ctx, d, p, st, ask, randid.ID(), true)
	if err != nil {
		return nil, fail(err)
	}
	token, hash := newToken(secret.PackageLinkPrefix)
	np := tenant.NewPackage{ID: plan.shape.ID, OwnerKey: d.Principal().KeyID(), Expires: plan.expires, State: tenant.PackageReady, Format: plan.shape.Format,
		Layout: plan.shape.Layout, PathTemplate: plan.templateText(), PartBytes: plan.shape.PartBytes, FixedTime: plan.shape.FixedTime,
		SafePathVersion: pack.SafePathVersion, TokenSHA256: hash, ETag: plan.etag, Metadata: plan.shape.Metadata, Files: plan.stored, Masked: d.Masked(), Description: ask.description, MaxPerOwner: per,
		Series: plan.series}
	if ask.transferSyntax != "" {
		// The bytes are written after the answer, once, by the server's
		// background work; the package is served when they are all there.
		np.State, np.TransferSyntax, np.PreparedStorage = tenant.PackagePreparing, ask.transferSyntax, plan.storage
	}
	facts := access.Facts{Object: np.ID, Details: withDetails(askDetails(ask, false), plan.details())}
	got, err := p.CreatePackage(ctx, np, plan.rows, plan.left, plan.now, changeEntry(d, facts))
	if err != nil {
		return nil, fail(err)
	}
	if np.State == tenant.PackagePreparing {
		c.sendersChanged(ask.tenant)
	}
	return &v1.CreatePackageResponse{Package: packageMessage(got, plan.left), Token: token, Parts: partsOf(ask.tenant, token, plan.partFiles, plan.partSizes)}, nil
}

// PlanPackage answers what CreatePackage would make, and stores nothing.
func (s downloadService) PlanPackage(ctx context.Context, req *v1.PlanPackageRequest) (*v1.PlanPackageResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.DownloadServicePlanPackageProcedure)
	if err != nil {
		return nil, err
	}
	ask := askOfPlan(req)
	p, st, err := c.inTenant(readingOnly(ctx), d, ask.tenant, askDetails(ask, true))
	if err != nil {
		return nil, err
	}
	release, err := c.takePlan(d)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	defer release()
	plan, err := c.planPackage(ctx, d, p, st, ask, randid.ID(), false)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.record(d, st, master.OutcomeDone, "", access.Facts{Details: withDetails(askDetails(ask, true), plan.details())})
	pk := tenant.Package{Expires: plan.expires, Format: plan.shape.Format, Layout: plan.shape.Layout, PathTemplate: plan.templateText(),
		PartBytes: plan.shape.PartBytes, Files: int64(len(plan.rows)), Bytes: plan.bytes, Parts: len(plan.partSizes), Description: ask.description,
		OwnerKey: d.Principal().KeyID(), Masked: d.Masked(), Metadata: plan.shape.Metadata}
	return &v1.PlanPackageResponse{Package: packageMessage(pk, plan.left), Parts: partsOf(ask.tenant, "", plan.partFiles, plan.partSizes)}, nil
}

// checkPackagesPerKey refuses a package past the number a key may hold: those
// not revoked, not gone and not yet expired are counted.
func (c *core) checkPackagesPerKey(ctx context.Context, p tenant.Packages, keyID string, limit int64, now time.Time) error {
	page := master.Page{Limit: master.MaxPageLimit}
	var live int64
	for {
		got, next, err := p.ListPackages(ctx, tenant.PackageFilter{OwnerKey: keyID, Now: now}, page)
		if err != nil {
			return err
		}
		for _, pk := range got {
			if pk.Revoked.IsZero() && pk.State != tenant.PackageGone {
				live++
			}
		}
		if live >= limit {
			return tenant.Precondition(tenant.PackagesPerOwnerReason(limit))
		}
		if next == "" {
			return nil
		}
		page.Cursor = next
	}
}

// tenantAdmin reports whether the caller is admin on the tenant its request
// named (the local operator is).
func tenantAdmin(d access.Decision) bool {
	ref, ok := d.Tenant()
	return ok && d.Principal().Role(master.TenantScope(ref.ID)).Includes(master.RoleAdmin)
}

// mayManage reports whether the caller may see and revoke package pk: the
// key that made it, or admin on the tenant (the local operator included).
func mayManage(d access.Decision, pk tenant.Package) bool {
	if k := d.Principal().KeyID(); k != "" && k == pk.OwnerKey {
		return true
	}
	return tenantAdmin(d)
}

// visiblePackage returns the package of id when the caller may see it, and
// NotFound otherwise, so a key learns nothing of another key's packages.
func (c *core) visiblePackage(ctx context.Context, d access.Decision, p tenant.Packages, id string) (tenant.Package, error) {
	if err := tenant.ValidatePackageID(id); err != nil {
		return tenant.Package{}, fieldOf("id", err)
	}
	pk, err := p.Package(ctx, id)
	if err != nil {
		return tenant.Package{}, err
	}
	if !mayManage(d, pk) {
		return tenant.Package{}, tenant.PackageNotFound()
	}
	return pk, nil
}

// GetPackage answers a package.
func (s downloadService) GetPackage(ctx context.Context, req *v1.GetPackageRequest) (*v1.GetPackageResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.DownloadServiceGetPackageProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(readingOnly(ctx), d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	pk, err := c.visiblePackage(ctx, d, p, req.GetId())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	left, err := p.PackageLeftOut(ctx, pk.ID)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.record(d, st, master.OutcomeDone, "", access.Facts{Object: pk.ID})
	return &v1.GetPackageResponse{Package: packageMessage(pk, left)}, nil
}

// ListPackages answers a page of the packages the caller may see.
func (s downloadService) ListPackages(ctx context.Context, req *v1.ListPackagesRequest) (*v1.ListPackagesResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.DownloadServiceListPackagesProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(readingOnly(ctx), d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	fail := func(err error) error { return c.failIn(d, st, err) }
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, fail(err)
	}
	f := tenant.PackageFilter{OwnerKey: req.GetKeyId(), IncludeExpired: req.GetIncludeExpired(), Now: c.now()}
	switch req.GetState() {
	case v1.PackageState_PACKAGE_STATE_UNSPECIFIED:
	case v1.PackageState_PACKAGE_STATE_READY:
		f.State = tenant.PackageReady
	case v1.PackageState_PACKAGE_STATE_PREPARING:
		f.State = tenant.PackagePreparing
	case v1.PackageState_PACKAGE_STATE_GONE:
		f.State = tenant.PackageGone
	default:
		return nil, fail(invalid("state", "is a state the contract defines"))
	}
	if f.OwnerKey != "" {
		if err := keyID("key_id", f.OwnerKey); err != nil {
			return nil, fail(err)
		}
	}
	if own := d.Principal().KeyID(); !tenantAdmin(d) {
		switch {
		case f.OwnerKey == "":
			f.OwnerKey = own
		case f.OwnerKey != own:
			return nil, fail(fault.New(fault.Denied, access.MessageDenied))
		}
	}
	got, next, err := p.ListPackages(ctx, f, page)
	if err != nil {
		return nil, fail(listError(err, page.Cursor))
	}
	c.done(d, st)
	out := &v1.ListPackagesResponse{NextPageToken: next}
	for _, pk := range got {
		out.Packages = append(out.Packages, packageMessage(pk, nil))
	}
	return out, nil
}

// RevokePackage ends a package's link now.
func (s downloadService) RevokePackage(ctx context.Context, req *v1.RevokePackageRequest) (*v1.RevokePackageResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.DownloadServiceRevokePackageProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	fail := func(err error) error { return c.failIn(d, st, err) }
	pk, err := c.visiblePackage(ctx, d, p, req.GetId())
	if err != nil {
		return nil, fail(err)
	}
	got, err := p.RevokePackage(ctx, pk.ID, c.now(), changeEntry(d, access.Facts{Object: pk.ID}))
	if err != nil {
		return nil, fail(err)
	}
	if pk.TransferSyntax != "" {
		// A revoked package's converted bytes are removed by the tenant's
		// background work, which looks at once.
		c.sendersChanged(req.GetTenant())
	}
	return &v1.RevokePackageResponse{Package: packageMessage(got, nil)}, nil
}
