// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// RotateKey replaces a key with a successor that holds its grants, holder
// and rules; the rotated key ends after the overlap, a day when none is
// given, or at its own expiry when that is sooner.
func (h accessHandler) RotateKey(_ context.Context, req *v1.RotateKeyRequest) (*v1.RotateKeyResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	k, err := s.findKey(req.GetId())
	if err != nil {
		return nil, err
	}
	switch {
	case k.key.GetRevokeTime() != nil:
		return nil, fault.New(fault.Precondition, "the key is revoked")
	case k.key.GetSuccessorId() != "":
		return nil, fault.New(fault.Precondition, "the key was already rotated")
	}
	overlap := 24 * time.Hour
	if o := req.GetOverlap(); o != nil {
		overlap = o.AsDuration()
	}
	if overlap < 0 || overlap > 30*24*time.Hour {
		return nil, fault.New(fault.Invalid, "a rotation's overlap is 0 to 30 days")
	}
	now := s.now()
	s.nextKey++
	id := fmt.Sprintf("k%011d", s.nextKey)
	next := proto.CloneOf(k.key)
	next.Id, next.CreateTime, next.LastUseTime, next.LastUseAddress, next.SuccessorId = id, timestamppb.New(now), nil, "", ""
	if old := k.key.GetExpireTime(); old != nil {
		next.ExpireTime = timestamppb.New(now.Add(old.AsTime().Sub(k.key.GetCreateTime().AsTime())))
	}
	ends := now.Add(overlap)
	if old := k.key.GetExpireTime(); old == nil || ends.Before(old.AsTime()) {
		k.key.ExpireTime = timestamppb.New(ends)
	}
	k.key.SuccessorId = id
	secret := "nopacs_" + id + "_" + strings.Repeat("R", 44)
	s.keys = append(s.keys, &keyRecord{key: next, secret: secret})
	for gk, role := range s.grants {
		if keyID, scope, _ := strings.Cut(gk, "|"); keyID == req.GetId() {
			s.grants[id+"|"+scope] = role
		}
	}
	return &v1.RotateKeyResponse{Key: next, Secret: secret, Rotated: k.key}, nil
}

// ReinstateKeys clears the suspension of keys, by id or all of them, as the
// real server does: the local operator alone (a caller with RequireKey set
// is a key, and is denied); ids and all together or neither, or more than
// 1000 ids, invalid; an unknown id not found with nothing changed; a key
// not suspended left alone and not listed; with all, only the count.
func (h accessHandler) ReinstateKeys(_ context.Context, req *v1.ReinstateKeysRequest) (*v1.ReinstateKeysResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.RequireKey != "" {
		return nil, fault.New(fault.Denied, "the key may not do this")
	}
	ids := req.GetKeyIds()
	switch {
	case req.GetAll() && len(ids) > 0:
		return nil, fault.New(fault.Invalid, "keys are reinstated by id or all of them, not both")
	case !req.GetAll() && len(ids) == 0:
		return nil, fault.New(fault.Invalid, "name the keys to reinstate, or ask for all of them")
	case len(ids) > 1000:
		return nil, fault.New(fault.Invalid, "at most 1000 keys are reinstated by id at once")
	}
	out := &v1.ReinstateKeysResponse{}
	if req.GetAll() {
		for _, k := range s.keys {
			if k.key.GetSuspended() {
				k.key.Suspended, k.key.SuspendTime = false, nil
				out.Reinstated++
			}
		}
		return out, nil
	}
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	named := make([]*keyRecord, 0, len(sorted))
	for _, id := range sorted {
		k, err := s.findKey(id)
		if err != nil {
			return nil, err
		}
		named = append(named, k)
	}
	for _, k := range named {
		if k.key.GetSuspended() {
			k.key.Suspended, k.key.SuspendTime = false, nil
			out.Keys = append(out.Keys, k.key)
			out.Reinstated++
		}
	}
	return out, nil
}

// ExtendKey moves the end of a key that works and does expire to a later time,
// as the contract says: later than its present end, not past the default
// maximum lifetime of 3650 days, and not for a key that never expires, has
// expired or is revoked.
func (h accessHandler) ExtendKey(_ context.Context, req *v1.ExtendKeyRequest) (*v1.ExtendKeyResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	k, err := s.findKey(req.GetId())
	if err != nil {
		return nil, err
	}
	now := s.now()
	ends := req.GetExpireTime().AsTime()
	switch {
	case req.GetExpireTime() == nil:
		return nil, fault.New(fault.Invalid, "expire_time is required")
	case k.key.GetRevokeTime() != nil:
		return nil, fault.New(fault.Precondition, "the key is revoked")
	case k.key.GetExpireTime() == nil:
		return nil, fault.New(fault.Precondition, "the key never expires, so it has no end to extend")
	case !k.key.GetExpireTime().AsTime().After(now):
		return nil, fault.New(fault.Precondition, "the key has expired: renew it with a rotation instead")
	case !ends.After(k.key.GetExpireTime().AsTime()):
		return nil, fault.New(fault.Invalid, "expire_time must be later than the key's present end")
	case ends.After(now.Add(3650 * 24 * time.Hour)):
		return nil, fault.New(fault.Invalid, "expire_time is further away than the installation's key.max-lifetime")
	}
	k.key.ExpireTime = req.GetExpireTime()
	return &v1.ExtendKeyResponse{Key: k.key}, nil
}

// SetKeyRules replaces a key's networks and client certificate.
func (h accessHandler) SetKeyRules(_ context.Context, req *v1.SetKeyRulesRequest) (*v1.SetKeyRulesResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	k, err := s.findKey(req.GetId())
	if err != nil {
		return nil, err
	}
	if k.key.GetRevokeTime() != nil {
		return nil, fault.New(fault.Precondition, "the key is revoked")
	}
	k.key.Networks, k.key.ClientCertSha256 = req.GetNetworks(), req.GetClientCertSha256()
	return &v1.SetKeyRulesResponse{Key: k.key}, nil
}
