// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
)

// downloads is what the fake keeps for DownloadService: each tenant's packages
// as the calls made them. It resolves a reference by the labels of the series
// the fake holds and answers one part; the server's own rules (bounds, masked
// keys, templates) are held by the API's own tests.
type downloads struct {
	mu   sync.Mutex
	pkgs map[string][]*v1.DownloadPackage
	next int
	// strict makes a reference the fake holds nothing under refused as not
	// found, as the server refuses it; otherwise it names one synthetic member
	// so a command's help example, which names labels the fake does not hold,
	// still reaches the call it exercises.
	strict bool
}

// downloadHandler is the fake's DownloadService.
type downloadHandler struct {
	nopacsv1connect.UnimplementedDownloadServiceHandler
	s *Server
}

var _ nopacsv1connect.DownloadServiceHandler = downloadHandler{}

// registerDownloads adds the fake's DownloadService.
func (s *Server) registerDownloads(srv *connect.Server) {
	nopacsv1connect.RegisterDownloadServiceHandler(srv, downloadHandler{s: s})
}

// StrictPackages makes a reference that names nothing the fake holds refused as
// not found, and a set that holds nothing refused as invalid, as the server
// refuses them.
func (s *Server) StrictPackages() {
	s.dl.mu.Lock()
	defer s.dl.mu.Unlock()
	s.dl.strict = true
}

// AddPackage gives a tenant a package as one made earlier would be, for a test
// that needs one in a state the calls do not make (preparing, gone).
func (s *Server) AddPackage(tenant string, p *v1.DownloadPackage) {
	s.dl.mu.Lock()
	defer s.dl.mu.Unlock()
	if s.dl.pkgs == nil {
		s.dl.pkgs = map[string][]*v1.DownloadPackage{}
	}
	s.dl.pkgs[tenant] = append(s.dl.pkgs[tenant], proto.Clone(p).(*v1.DownloadPackage))
}

// resolvePackage turns a request's references into the instances the fake
// holds under them, less the exclusions, in the order of their paths.
func (s *Server) resolvePackage(tenant string, refs, exclude []string) ([]*Instance, error) {
	s.dl.mu.Lock()
	strict := s.dl.strict
	s.dl.mu.Unlock()
	synthetic := &Instance{ID: "synthetic", Data: make([]byte, 1024)}
	s.read.mu.Lock()
	defer s.read.mu.Unlock()
	if len(refs) == 0 {
		// A search: the fake evaluates no condition, so it finds every
		// instance it holds.
		var all []*Instance
		for k, list := range s.read.insts {
			if strings.HasPrefix(k, tenant+"/") {
				all = append(all, list...)
			}
		}
		if len(all) == 0 && !strict {
			all = []*Instance{synthetic}
		}
		sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
		if len(all) == 0 {
			return nil, fault.New(fault.Invalid, "the set holds nothing")
		}
		return all, nil
	}
	under := func(path, ref string) bool { return path == ref || strings.HasPrefix(path, ref+"/") }
	var keys []string
	for k := range s.read.insts {
		if strings.HasPrefix(k, tenant+"/") {
			keys = append(keys, strings.TrimPrefix(k, tenant+"/"))
		}
	}
	sort.Strings(keys)
	var out []*Instance
	for _, ref := range refs {
		found := false
		for _, k := range keys {
			if !under(k, ref) {
				continue
			}
			found = true
			for _, in := range s.read.insts[tenant+"/"+k] {
				skip := false
				for _, x := range exclude {
					skip = skip || under(k, x)
				}
				if !skip {
					out = append(out, in)
				}
			}
		}
		if !found && !strict {
			out = append(out, synthetic)
		} else if !found {
			return nil, fault.New(fault.NotFound, "the tenant holds nothing at "+ref)
		}
	}
	if len(out) == 0 && strict {
		return nil, fault.New(fault.Invalid, "the set holds nothing")
	}
	return out, nil
}

// packageOf is the package a request would make.
func (s *Server) packageOf(tenant string, refs, exclude []string, search string, format v1.PackageFormat, layout v1.PackageLayout, tmpl string, partBytes int64, desc string) (*v1.DownloadPackage, []*v1.PackagePart, error) {
	if len(refs) == 0 && search == "" {
		return nil, nil, fault.New(fault.Invalid, "give at least one reference or a search")
	}
	insts, err := s.resolvePackage(tenant, refs, exclude)
	if err != nil {
		return nil, nil, err
	}
	var bytes int64
	for _, in := range insts {
		bytes += in.length()
	}
	if format == v1.PackageFormat_PACKAGE_FORMAT_UNSPECIFIED {
		format = v1.PackageFormat_PACKAGE_FORMAT_TAR
	}
	if layout == v1.PackageLayout_PACKAGE_LAYOUT_UNSPECIFIED {
		layout = v1.PackageLayout_PACKAGE_LAYOUT_PLAIN
	}
	if tmpl == "" {
		tmpl = "{patient}/{study}/{series}/{instance}.dcm"
	}
	p := &v1.DownloadPackage{Format: format, Layout: layout, PathTemplate: tmpl, PartBytes: partBytes, Files: int64(len(insts)), Bytes: bytes, Parts: 1, Description: desc}
	// An archive is the members, a header of 1,024 bytes each and the end blocks.
	parts := []*v1.PackagePart{{Number: 1, Files: p.Files, ArchiveBytes: bytes + 1024*p.Files + 1024}}
	return p, parts, nil
}

// packageRefs is a request's references, or one that stands for the members of
// the snapshot it names.
func packageRefs(refs []string, dataset string) []string {
	if dataset != "" {
		return []string{"pat-01/stu-01/ser-01/" + dataset}
	}
	return refs
}

// PlanPackage answers what the request would make, and keeps nothing.
func (h downloadHandler) PlanPackage(_ context.Context, req *v1.PlanPackageRequest) (*v1.PlanPackageResponse, error) {
	if err := h.s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	p, parts, err := h.s.packageOf(req.GetTenant(), packageRefs(req.GetReferences(), req.GetDataset()), req.GetExclude(), req.GetSearch(), req.GetFormat(), req.GetLayout(), req.GetPathTemplate(), req.GetPartBytes(), req.GetDescription())
	if err != nil {
		return nil, err
	}
	return &v1.PlanPackageResponse{Package: p, Parts: parts}, nil
}

// CreatePackage keeps the package and answers its token, shown this once.
func (h downloadHandler) CreatePackage(_ context.Context, req *v1.CreatePackageRequest) (*v1.CreatePackageResponse, error) {
	s := h.s
	if err := s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	if req.GetTransferSyntax() != "" {
		return nil, fault.New(fault.Precondition, "a transfer syntax is not served")
	}
	p, parts, err := s.packageOf(req.GetTenant(), packageRefs(req.GetReferences(), req.GetDataset()), req.GetExclude(), req.GetSearch(), req.GetFormat(), req.GetLayout(), req.GetPathTemplate(), req.GetPartBytes(), req.GetDescription())
	if err != nil {
		return nil, err
	}
	s.dl.mu.Lock()
	defer s.dl.mu.Unlock()
	if s.dl.pkgs == nil {
		s.dl.pkgs = map[string][]*v1.DownloadPackage{}
	}
	s.dl.next++
	life := 7 * 24 * time.Hour
	if d := req.GetLifetime(); d != nil {
		life = d.AsDuration()
	}
	p.Id = fmt.Sprintf("pkg_%04d", s.dl.next)
	p.State = v1.PackageState_PACKAGE_STATE_READY
	p.CreateTime = timestamppb.New(s.now())
	p.ExpireTime = timestamppb.New(s.now().Add(life))
	p.KeyId = s.CallerKeyID
	s.dl.pkgs[req.GetTenant()] = append(s.dl.pkgs[req.GetTenant()], p)
	token := fmt.Sprintf("faketoken%04d", s.dl.next)
	for _, part := range parts {
		part.Url = fmt.Sprintf("/packages/%s/%s/%d", req.GetTenant(), token, part.GetNumber())
	}
	return &v1.CreatePackageResponse{Package: proto.Clone(p).(*v1.DownloadPackage), Token: token, Parts: parts}, nil
}

// find returns the stored package of an id.
func (s *Server) findPackage(tenant, id string) (*v1.DownloadPackage, error) {
	for _, p := range s.dl.pkgs[tenant] {
		if p.GetId() == id {
			return p, nil
		}
	}
	return nil, fault.New(fault.NotFound, "no such package")
}

// GetPackage answers a package.
func (h downloadHandler) GetPackage(_ context.Context, req *v1.GetPackageRequest) (*v1.GetPackageResponse, error) {
	if err := h.s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	h.s.dl.mu.Lock()
	defer h.s.dl.mu.Unlock()
	p, err := h.s.findPackage(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	return &v1.GetPackageResponse{Package: proto.Clone(p).(*v1.DownloadPackage)}, nil
}

// ListPackages answers the tenant's packages, newest first, without those
// past their end unless asked.
func (h downloadHandler) ListPackages(_ context.Context, req *v1.ListPackagesRequest) (*v1.ListPackagesResponse, error) {
	s := h.s
	if err := s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	s.dl.mu.Lock()
	defer s.dl.mu.Unlock()
	var out []*v1.DownloadPackage
	for i := len(s.dl.pkgs[req.GetTenant()]) - 1; i >= 0; i-- {
		p := s.dl.pkgs[req.GetTenant()][i]
		switch {
		case !req.GetIncludeExpired() && p.GetExpireTime().AsTime().Before(s.now()):
		case req.GetState() != v1.PackageState_PACKAGE_STATE_UNSPECIFIED && p.GetState() != req.GetState():
		case req.GetKeyId() != "" && p.GetKeyId() != req.GetKeyId():
		default:
			out = append(out, proto.Clone(p).(*v1.DownloadPackage))
		}
	}
	return &v1.ListPackagesResponse{Packages: out}, nil
}

// RevokePackage ends a package's link; revoking one again changes nothing.
func (h downloadHandler) RevokePackage(_ context.Context, req *v1.RevokePackageRequest) (*v1.RevokePackageResponse, error) {
	s := h.s
	if err := s.check(req.GetTenant()); err != nil {
		return nil, err
	}
	s.dl.mu.Lock()
	defer s.dl.mu.Unlock()
	p, err := s.findPackage(req.GetTenant(), req.GetId())
	if err != nil {
		return nil, err
	}
	if p.GetRevokeTime() == nil {
		p.RevokeTime = timestamppb.New(s.now())
	}
	return &v1.RevokePackageResponse{Package: proto.Clone(p).(*v1.DownloadPackage)}, nil
}
