// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// Key requests: a person who holds no key asks for one (RequestKey) and
// follows it (KeyRequestStatus); an installation's admin lists, approves
// and refuses them. The two calls without a key are judged by the server
// and package access, never by the method table: the server lets them
// through without a key only while requests are on, and package access
// writes their one entry and decides every answer, the uniform refusal of a
// caller without a key among them. The three decisions need admin on the
// installation, which the table checks; package access refuses a masked key
// and writes their entries.

// keylessCaller returns what the server marked a keyless call with: the
// credential the request presented and its facts. A call reached without
// that mark came by no server path that judges it: it is refused as
// INTERNAL and logged, as a request without a Decision is.
func (c *core) keylessCaller(ctx context.Context, procedure string) (access.Credential, access.Request, error) {
	cred, facts, ok := access.KeylessCaller(ctx)
	if ok {
		return cred, facts, nil
	}
	requestID := ""
	if info, ok := connect.CallInfoForServerContext(ctx); ok {
		requestID = info.ResponseHeader().Get(RequestIDHeader)
	}
	c.log.Error("api: a keyless call reached its handler without the server's mark and was refused",
		"method", procedure, "request_id", requestID)
	return access.Credential{}, access.Request{}, codes.Ensure(connect.NewError(connect.CodeInternal, internalMessage))
}

// keylessError returns the API error of a keyless call's failure, which
// package access has recorded: a status asked too soon carries a
// google.rpc.RetryInfo of the poll interval (RFC 8628 3.5's slow_down,
// access.proto KeyRequestStatus); every other is answered with its kind's
// code and package access's message, the uniform refusal among them.
func keylessError(err error) error {
	if fault.KindOf(err) == fault.Exhausted && fault.Message(err) == access.MessageSlowDown {
		err = codes.WithReason(err, codes.General(connect.CodeResourceExhausted), nil, access.KeyRequestPollInterval)
	}
	return codes.ToConnect(err)
}

// RequestKey asks for a key for a person who holds none.
func (s accessService) RequestKey(ctx context.Context, req *v1.RequestKeyRequest) (*v1.RequestKeyResponse, error) {
	_, facts, err := s.c.keylessCaller(ctx, nopacsv1connect.AccessServiceRequestKeyProcedure)
	if err != nil {
		return nil, err
	}
	// A role the contract does not name, and admin, are refused by package
	// access as a request not valid, with the rest of the request's shape.
	role := askedRole(req.GetRole())
	got, err := s.c.access.RequestKey(ctx, facts, access.KeyAsk{
		Tenant: req.GetTenant(), Role: role, Masked: req.GetMasked(), Holder: req.GetHolder(),
		Justification: req.GetJustification(), Hash: req.GetHash(),
	})
	if err != nil {
		return nil, keylessError(err)
	}
	return &v1.RequestKeyResponse{Id: got.ID, Code: got.Code, ExpireTime: timestamp(got.Expires),
		PollInterval: durationpb.New(access.KeyRequestPollInterval)}, nil
}

// KeyRequestStatus answers the asker of a request where it stands.
func (s accessService) KeyRequestStatus(ctx context.Context, _ *v1.KeyRequestStatusRequest) (*v1.KeyRequestStatusResponse, error) {
	cred, facts, err := s.c.keylessCaller(ctx, nopacsv1connect.AccessServiceKeyRequestStatusProcedure)
	if err != nil {
		return nil, err
	}
	st, err := s.c.access.KeyRequestStatus(ctx, cred, facts)
	if err != nil {
		return nil, keylessError(err)
	}
	return &v1.KeyRequestStatusResponse{
		State: requestStateOf(st.State), Code: st.Code, Tenant: st.Tenant, Role: roleOf(st.Role), Masked: st.Masked,
		ExpireTime: timestamp(st.Expires), Reason: st.Reason, PollInterval: durationpb.New(access.KeyRequestPollInterval),
	}, nil
}

// ListKeyRequests answers a page of key requests, without their codes or
// hashes.
func (s accessService) ListKeyRequests(ctx context.Context, req *v1.ListKeyRequestsRequest) (*v1.ListKeyRequestsResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.AccessServiceListKeyRequestsProcedure)
	if err != nil {
		return nil, err
	}
	// The filter and the page are judged by package access once it has
	// refused a masked key, so such a key learns nothing of what a valid
	// request looks like.
	page := master.Page{Cursor: req.GetPageToken(), Limit: int(req.GetPageSize())}
	reqs, next, err := c.access.ListKeyRequests(ctx, d, access.RequestFilter{State: masterRequestState(req.GetState()), Tenant: req.GetTenant()}, page)
	if err != nil {
		return nil, c.toAPI(d, listError(err, page.Cursor))
	}
	out := &v1.ListKeyRequestsResponse{KeyRequests: make([]*v1.KeyRequest, 0, len(reqs)), NextPageToken: next}
	for _, r := range reqs {
		out.KeyRequests = append(out.KeyRequests, keyRequestMessage(r))
	}
	return out, nil
}

// ApproveKeyRequest makes the key a pending request asks for.
func (s accessService) ApproveKeyRequest(ctx context.Context, req *v1.ApproveKeyRequestRequest) (*v1.ApproveKeyRequestResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.AccessServiceApproveKeyRequestProcedure)
	if err != nil {
		return nil, err
	}
	var rules master.KeyRules
	if !d.Masked() {
		// A masked key is refused by package access before anything of its
		// request is judged; any other caller's networks are read here.
		if rules, err = keyRulesOf("", req.GetNetworks(), req.GetClientCertSha256()); err != nil {
			return nil, c.failWith(d, nil, access.Facts{Object: master.KeyObject(req.GetId())}, err)
		}
	}
	// Unset is the installation's key.default-lifetime; a duration that is
	// not valid reads as negative, which package access refuses.
	var after time.Duration
	if e := req.GetExpireAfter(); e != nil {
		after = -1
		if e.CheckValid() == nil {
			after = e.AsDuration()
		}
	}
	var role master.Role
	if req.GetRole() != v1.Role_ROLE_UNSPECIFIED {
		role = askedRole(req.GetRole())
	}
	k, err := c.access.ApproveKeyRequest(ctx, d, access.RequestApproval{
		ID: req.GetId(), Code: req.GetCode(), Holder: req.GetHolder(), Role: role, Masked: req.GetMasked(),
		ExpireAfter: after, Rules: rules,
	})
	if err != nil {
		return nil, c.toAPI(d, err)
	}
	m := keyMessage(k)
	// The one grant the approval made, read back as every list of a key's
	// grants is. The key is made whatever this read does: a read that fails
	// is logged and the key answered without its grant, never as a failure
	// of a decision that took effect.
	held, cut, err := c.access.KeyGrants(ctx, []master.Key{k})
	if err != nil {
		c.log.Warn("api: the grant of an approved key was not read back", "key_id", k.ID, "error", err)
	}
	m.GrantsCut = cut[k.ID]
	for _, g := range held[k.ID] {
		m.Grants = append(m.Grants, grantMessage(g))
	}
	return &v1.ApproveKeyRequestResponse{Key: m}, nil
}

// RefuseKeyRequest refuses one pending request, or every pending one on a
// tenant or on all.
func (s accessService) RefuseKeyRequest(ctx context.Context, req *v1.RefuseKeyRequestRequest) (*v1.RefuseKeyRequestResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.AccessServiceRefuseKeyRequestProcedure)
	if err != nil {
		return nil, err
	}
	if !d.Masked() {
		// A masked key is refused by package access whatever it asked.
		facts := access.Facts{Object: master.KeyObject(req.GetId())}
		switch {
		case req.GetAllPending() && req.GetId() != "":
			return nil, c.failWith(d, nil, facts, invalid("id", "is empty with all_pending: refuse one request or every pending one"))
		case !req.GetAllPending() && req.GetId() == "":
			return nil, c.failWith(d, nil, facts, invalid("id", "is required, or all_pending"))
		case !req.GetAllPending() && req.GetTenant() != "":
			return nil, c.failWith(d, nil, facts, invalid("tenant", "is given only with all_pending"))
		}
	}
	if req.GetAllPending() {
		n, err := c.access.RefusePendingKeyRequests(ctx, d, req.GetTenant(), req.GetReason())
		if err != nil {
			return nil, c.toAPI(d, err)
		}
		return &v1.RefuseKeyRequestResponse{Refused: n}, nil
	}
	if err := c.access.RefuseKeyRequest(ctx, d, req.GetId(), req.GetReason()); err != nil {
		return nil, c.toAPI(d, err)
	}
	return &v1.RefuseKeyRequestResponse{Refused: 1}, nil
}

// askedRole returns the role a request names, or a role no rule accepts
// for one the contract does not name, so package access refuses it with the
// rest of the request.
func askedRole(r v1.Role) master.Role {
	if role, ok := masterRole(r); ok {
		return role
	}
	return master.Role("unspecified")
}

// requestStateOf returns a request's state as the contract writes it.
func requestStateOf(s master.KeyRequestState) v1.KeyRequestState {
	switch s {
	case master.RequestPending:
		return v1.KeyRequestState_KEY_REQUEST_STATE_PENDING
	case master.RequestApproved:
		return v1.KeyRequestState_KEY_REQUEST_STATE_APPROVED
	case master.RequestRefused:
		return v1.KeyRequestState_KEY_REQUEST_STATE_REFUSED
	case master.RequestExpired:
		return v1.KeyRequestState_KEY_REQUEST_STATE_EXPIRED
	}
	return v1.KeyRequestState_KEY_REQUEST_STATE_UNSPECIFIED
}

// masterRequestState returns the state a filter names: empty for every
// state, and a state no rule accepts for one the contract does not name,
// so package access refuses it once it has judged the caller.
func masterRequestState(s v1.KeyRequestState) master.KeyRequestState {
	switch s {
	case v1.KeyRequestState_KEY_REQUEST_STATE_UNSPECIFIED:
		return ""
	case v1.KeyRequestState_KEY_REQUEST_STATE_PENDING:
		return master.RequestPending
	case v1.KeyRequestState_KEY_REQUEST_STATE_APPROVED:
		return master.RequestApproved
	case v1.KeyRequestState_KEY_REQUEST_STATE_REFUSED:
		return master.RequestRefused
	case v1.KeyRequestState_KEY_REQUEST_STATE_EXPIRED:
		return master.RequestExpired
	}
	return master.KeyRequestState("unknown")
}

// keyRequestMessage returns a request as an admin's list writes it: never
// its code's digest or its key's hash.
func keyRequestMessage(r master.KeyRequest) *v1.KeyRequest {
	return &v1.KeyRequest{
		Id: r.ID, Tenant: r.TenantName, Holder: r.Holder, Role: roleOf(r.Role), Masked: r.Masked,
		Justification: r.Justification, Address: r.Address, CreateTime: timestamp(r.Created), ExpireTime: timestamp(r.Expires),
		State: requestStateOf(r.State), WrongCodes: int32(min(r.WrongCodes, master.MaxWrongCodes)), //nolint:gosec // G115: at most master.MaxWrongCodes.
		DecidedBy: r.DecidedBy, DecideTime: timestamp(r.DecidedAt), Reason: r.Reason,
	}
}
