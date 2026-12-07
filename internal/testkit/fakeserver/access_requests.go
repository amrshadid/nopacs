// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"strings"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// keyRequestCode is the code every request of the fake answers its asker
// with, in the form the contract states (eight consonants with a dash).
const keyRequestCode = "BCDF-GHJK"

// keyRequestLifetime is how long a request of the fake waits for a decision.
const keyRequestLifetime = 8 * time.Hour

// keyRequestRecord is a request with what only the server holds: the hash of
// the asker's secret, which the key made at approval keeps.
type keyRequestRecord struct {
	req  *v1.KeyRequest
	hash []byte
}

// keyRequests is the fake's requests, and the tenants it accepts them on.
type keyRequests struct {
	listed []string
	next   int
	list   []*keyRequestRecord
}

// AllowKeyRequests turns key requests on for the tenants named, as the
// installation's setting key.request.tenants does; until it is called, the
// two keyless methods answer as any request without a key is answered.
func (s *Server) AllowKeyRequests(tenants ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kreq.listed = append([]string(nil), tenants...)
}

// KeyRequests returns the requests the fake holds, oldest first.
func (s *Server) KeyRequests() []*v1.KeyRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*v1.KeyRequest, 0, len(s.kreq.list))
	for _, r := range s.kreq.list {
		out = append(out, proto.Clone(r.req).(*v1.KeyRequest))
	}
	return out
}

// ExpireKeyRequests ends every pending request as the passing of its lifetime
// does.
func (s *Server) ExpireKeyRequests() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.kreq.list {
		if r.req.GetState() == v1.KeyRequestState_KEY_REQUEST_STATE_PENDING {
			r.req.State = v1.KeyRequestState_KEY_REQUEST_STATE_EXPIRED
			r.req.DecideTime = timestamppb.New(s.now())
		}
	}
}

// keylessProcedure says whether a method is one a caller without a key may
// call: the two methods of asking for a key and following the request.
func keylessProcedure(procedure string) bool {
	return strings.HasSuffix(procedure, "/RequestKey") || strings.HasSuffix(procedure, "/KeyRequestStatus")
}

// presentedKey splits the key the request carried in its Authorization header
// into its id and its secret; both are empty for a request with none.
func presentedKey(ctx context.Context) (id, secret string) {
	info, ok := connect.CallInfoForServerContext(ctx)
	if !ok {
		return "", ""
	}
	return splitBearer(info.RequestHeader().Get("Authorization"))
}

// splitBearer reads "Bearer nopacs_<id>_<secret>".
func splitBearer(header string) (id, secret string) {
	key, ok := strings.CutPrefix(header, "Bearer nopacs_")
	if !ok {
		return "", ""
	}
	id, secret, ok = strings.Cut(key, "_")
	if !ok {
		return "", ""
	}
	return id, secret
}

// approvedKey finds the key an approval made whose secret is the one given:
// the fake keeps only the hash, as the server does.
func (s *Server) approvedKey(id, secret string) *keyRecord {
	if id == "" || secret == "" {
		return nil
	}
	h := sha256.Sum256([]byte(secret))
	for _, k := range s.keys {
		if k.key.GetId() == id && len(k.hash) > 0 && bytes.Equal(k.hash, h[:]) {
			return k
		}
	}
	return nil
}

// acceptsApproved reports whether an Authorization header carries a key an
// approval made, which the fake then accepts as the server accepts any key.
func (s *Server) acceptsApproved(header string) bool {
	id, secret := splitBearer(header)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.approvedKey(id, secret) != nil
}

// requestsOff is the answer of a method that is off for the caller: the one
// message of any request without a key, whatever the cause.
func requestsOff() error {
	return fault.New(fault.Unauthenticated, "the key is missing, unknown, expired or revoked")
}

// RequestKey records a request when requests are on for its tenant.
func (h accessHandler) RequestKey(_ context.Context, req *v1.RequestKeyRequest) (*v1.RequestKeyResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	listed := false
	for _, t := range s.kreq.listed {
		listed = listed || t == req.GetTenant()
	}
	if _, known := s.tenants[req.GetTenant()]; !listed || !known {
		return nil, requestsOff()
	}
	switch req.GetRole() {
	case v1.Role_ROLE_READER, v1.Role_ROLE_WRITER, v1.Role_ROLE_OPERATOR:
	default:
		return nil, fault.New(fault.Invalid, "role: is reader, writer or operator; an admin is made by an admin")
	}
	if req.GetHolder() == "" || len(req.GetHolder()) > 256 {
		return nil, fault.New(fault.Invalid, "holder: is required and at most 256 bytes")
	}
	if len(req.GetJustification()) > 500 {
		return nil, fault.New(fault.Invalid, "justification: is at most 500 bytes")
	}
	if len(req.GetHash()) != sha256.Size {
		return nil, fault.New(fault.Invalid, "hash: is the 32 bytes of a SHA-256")
	}
	for _, r := range s.kreq.list {
		if bytes.Equal(r.hash, req.GetHash()) && r.req.GetState() == v1.KeyRequestState_KEY_REQUEST_STATE_PENDING {
			return nil, fault.New(fault.Conflict, "another pending request holds this hash: make a new secret")
		}
	}
	s.kreq.next++
	now := s.now()
	r := &keyRequestRecord{hash: append([]byte(nil), req.GetHash()...), req: &v1.KeyRequest{
		Id:            requestID(s.kreq.next),
		Tenant:        req.GetTenant(),
		Holder:        req.GetHolder(),
		Role:          req.GetRole(),
		Masked:        req.GetMasked(),
		Justification: req.GetJustification(),
		Address:       "127.0.0.1",
		CreateTime:    timestamppb.New(now),
		ExpireTime:    timestamppb.New(now.Add(keyRequestLifetime)),
		State:         v1.KeyRequestState_KEY_REQUEST_STATE_PENDING,
	}}
	s.kreq.list = append(s.kreq.list, r)
	return &v1.RequestKeyResponse{Id: r.req.GetId(), Code: keyRequestCode, ExpireTime: r.req.GetExpireTime(),
		PollInterval: durationpb.New(5 * time.Second)}, nil
}

// requestID is the id of the n-th request: 12 characters of the base58
// alphabet, as a key's id is, the last one counting from 1.
func requestID(n int) string {
	const base58 = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"
	return "q1111111111" + string(base58[(n-1)%len(base58)])
}

// find returns the request of an id.
func (k *keyRequests) find(id string) *keyRequestRecord {
	for _, r := range k.list {
		if r.req.GetId() == id {
			return r
		}
	}
	return nil
}

// settle moves a pending request whose lifetime has passed to expired.
func (s *Server) settle(r *keyRequestRecord) {
	if r.req.GetState() == v1.KeyRequestState_KEY_REQUEST_STATE_PENDING && !s.now().Before(r.req.GetExpireTime().AsTime()) {
		r.req.State = v1.KeyRequestState_KEY_REQUEST_STATE_EXPIRED
		r.req.DecideTime = timestamppb.New(s.now())
	}
}

// KeyRequestStatus answers where the request of the key presented stands; a
// request unknown or asked for with a wrong secret is answered expired.
func (h accessHandler) KeyRequestStatus(ctx context.Context, _ *v1.KeyRequestStatusRequest) (*v1.KeyRequestStatusResponse, error) {
	s := h.s
	id, secret := presentedKey(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.kreq.listed) == 0 {
		return nil, requestsOff()
	}
	poll := durationpb.New(5 * time.Second)
	r := s.kreq.find(id)
	if h := sha256.Sum256([]byte(secret)); r == nil || !bytes.Equal(r.hash, h[:]) {
		return &v1.KeyRequestStatusResponse{State: v1.KeyRequestState_KEY_REQUEST_STATE_EXPIRED, PollInterval: poll}, nil
	}
	s.settle(r)
	res := &v1.KeyRequestStatusResponse{State: r.req.GetState(), Tenant: r.req.GetTenant(), Role: r.req.GetRole(),
		Masked: r.req.GetMasked(), ExpireTime: r.req.GetExpireTime(), Reason: r.req.GetReason(), PollInterval: poll}
	if r.req.GetState() == v1.KeyRequestState_KEY_REQUEST_STATE_PENDING {
		res.Code = keyRequestCode
	}
	return res, nil
}

// ListKeyRequests answers the requests that match the filter, oldest first,
// without codes or hashes.
func (h accessHandler) ListKeyRequests(_ context.Context, req *v1.ListKeyRequestsRequest) (*v1.ListKeyRequestsResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := req.GetTenant(); t != "" {
		if err := s.checkTenant(t); err != nil {
			return nil, err
		}
	}
	var matched []*v1.KeyRequest
	for _, r := range s.kreq.list {
		s.settle(r)
		if st := req.GetState(); st != v1.KeyRequestState_KEY_REQUEST_STATE_UNSPECIFIED && r.req.GetState() != st {
			continue
		}
		if t := req.GetTenant(); t != "" && r.req.GetTenant() != t {
			continue
		}
		matched = append(matched, proto.Clone(r.req).(*v1.KeyRequest))
	}
	from, to, next, err := pageOf(len(matched), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	return &v1.ListKeyRequestsResponse{KeyRequests: matched[from:to], NextPageToken: next}, nil
}

// normalCode upper-cases a typed code and drops dashes and spaces, as the
// contract has the server compare it.
func normalCode(s string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(s))
}

// ApproveKeyRequest makes the key a pending request asks for when the code
// matches.
func (h accessHandler) ApproveKeyRequest(_ context.Context, req *v1.ApproveKeyRequestRequest) (*v1.ApproveKeyRequestResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.kreq.find(req.GetId())
	if r == nil {
		return nil, fault.New(fault.NotFound, "no request has that id")
	}
	s.settle(r)
	if r.req.GetState() != v1.KeyRequestState_KEY_REQUEST_STATE_PENDING {
		return nil, fault.New(fault.Precondition, "the request is no longer pending")
	}
	role := r.req.GetRole()
	if got := req.GetRole(); got != v1.Role_ROLE_UNSPECIFIED {
		if got > role {
			return nil, fault.New(fault.Invalid, "role: is not above the role asked")
		}
		role = got
	}
	if normalCode(req.GetCode()) != normalCode(keyRequestCode) {
		r.req.WrongCodes++
		return nil, fault.New(fault.Precondition, "the code does not match")
	}
	now := s.now()
	lifetime := 90 * 24 * time.Hour
	if d := req.GetExpireAfter(); d != nil {
		lifetime = d.AsDuration()
		if lifetime <= 0 {
			return nil, fault.New(fault.Invalid, "expire_after: is positive")
		}
	}
	holder := r.req.GetHolder()
	if req.GetHolder() != "" {
		holder = req.GetHolder()
	}
	key := &v1.Key{Id: r.req.GetId(), Holder: holder, CreateTime: timestamppb.New(now), ExpireTime: timestamppb.New(now.Add(lifetime)),
		Networks: req.GetNetworks(), ClientCertSha256: req.GetClientCertSha256(), Masked: r.req.GetMasked() || req.GetMasked()}
	s.keys = append(s.keys, &keyRecord{key: key, hash: r.hash})
	s.grants[key.GetId()+"|tenant:"+r.req.GetTenant()] = role
	r.req.State = v1.KeyRequestState_KEY_REQUEST_STATE_APPROVED
	r.req.DecideTime = timestamppb.New(now)
	r.req.DecidedBy = s.CallerKeyID
	return &v1.ApproveKeyRequestResponse{Key: key}, nil
}

// RefuseKeyRequest refuses one pending request, or every pending one.
func (h accessHandler) RefuseKeyRequest(_ context.Context, req *v1.RefuseKeyRequestRequest) (*v1.RefuseKeyRequestResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.GetReason() == "" || len(req.GetReason()) > 500 {
		return nil, fault.New(fault.Invalid, "reason: is 1 to 500 bytes")
	}
	if (req.GetId() == "") == !req.GetAllPending() {
		return nil, fault.New(fault.Invalid, "give an id, or all_pending, not both and not neither")
	}
	if req.GetTenant() != "" && !req.GetAllPending() {
		return nil, fault.New(fault.Invalid, "tenant: only with all_pending")
	}
	refuse := func(r *keyRequestRecord) {
		r.req.State = v1.KeyRequestState_KEY_REQUEST_STATE_REFUSED
		r.req.Reason = req.GetReason()
		r.req.DecideTime = timestamppb.New(s.now())
		r.req.DecidedBy = s.CallerKeyID
	}
	if !req.GetAllPending() {
		r := s.kreq.find(req.GetId())
		if r == nil {
			return nil, fault.New(fault.NotFound, "no request has that id")
		}
		s.settle(r)
		if r.req.GetState() != v1.KeyRequestState_KEY_REQUEST_STATE_PENDING {
			return nil, fault.New(fault.Precondition, "the request is no longer pending")
		}
		refuse(r)
		return &v1.RefuseKeyRequestResponse{Refused: 1}, nil
	}
	if t := req.GetTenant(); t != "" {
		if err := s.checkTenant(t); err != nil {
			return nil, err
		}
	}
	var n int64
	for _, r := range s.kreq.list {
		s.settle(r)
		if r.req.GetState() == v1.KeyRequestState_KEY_REQUEST_STATE_PENDING && (req.GetTenant() == "" || r.req.GetTenant() == req.GetTenant()) {
			refuse(r)
			n++
		}
	}
	return &v1.RefuseKeyRequestResponse{Refused: n}, nil
}
