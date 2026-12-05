// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"maps"
	"slices"
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

const (
	// maxDecide is the most held files one DecideQuarantinedFiles decides:
	// one page of the quarantine's listing, each file a transaction of its
	// own within the call's deadline.
	maxDecide = 1000
	// decideTokenPrefix starts a decision's confirm token, so a token of
	// another kind is told apart at once.
	decideTokenPrefix = "q1."
	// maxDecideConfirm bounds the confirm token a request may carry.
	maxDecideConfirm = 256
)

// The details of a decision's entries beside the filters': what it does,
// how many files the call decides and the SHA-256 of their ids.
const (
	detailDecision    = "decision"
	detailDecideFiles = "files"
	detailFilesSHA256 = "files_sha256"
)

// decideDetails are what the log keeps of a decision's request: the
// decision, whether it is a preview, and its filters as a listing records
// them.
func decideDetails(r *v1.DecideQuarantinedFilesRequest) map[string]string {
	d := map[string]string{}
	if f := r.GetFilter(); f != nil {
		maps.Copy(d, quarantineFilterDetails(f))
	}
	d[detailDecision] = strings.ToLower(strings.TrimPrefix(r.GetDecision().String(), "QUARANTINE_DECISION_"))
	d[detailValidateOnly] = strconv.FormatBool(r.GetValidateOnly())
	return d
}

// decideToken is the confirm token of a decision on ids: a MAC under the
// installation's confirm key of the tenant, the decision, its reason and
// the ids sorted, so it is this server's, for exactly this decision on
// exactly these files.
func (c *core) decideToken(tenantName string, decision v1.QuarantineDecision, reason string, ids []string) (string, error) {
	key, err := c.confirmKey()
	if err != nil {
		return "", err
	}
	sorted := slices.Sorted(slices.Values(ids))
	msg := strings.Join([]string{"quarantine-decide", tenantName, decision.String(), reason, strings.Join(sorted, ",")}, "\x00")
	mac, err := key.MAC([]byte(msg))
	if err != nil {
		return "", err
	}
	return decideTokenPrefix + base64.RawURLEncoding.EncodeToString(mac[:disposeMACLength]), nil
}

// checkDecide returns the Invalid error of a decision's request, or nil,
// and its filter with only held files kept.
func checkDecide(req *v1.DecideQuarantinedFilesRequest) (tenant.QuarantineFilter, error) {
	switch req.GetDecision() {
	case v1.QuarantineDecision_QUARANTINE_DECISION_RELEASE:
		if req.GetReason() != "" {
			if err := tenant.ValidateDiscardReason(req.GetReason()); err != nil {
				return tenant.QuarantineFilter{}, fieldOf("reason", err)
			}
		}
	case v1.QuarantineDecision_QUARANTINE_DECISION_REJECT:
		if err := tenant.ValidateDiscardReason(req.GetReason()); err != nil {
			return tenant.QuarantineFilter{}, fieldOf("reason", err)
		}
	default:
		return tenant.QuarantineFilter{}, invalid("decision", "is QUARANTINE_DECISION_RELEASE or QUARANTINE_DECISION_REJECT")
	}
	switch {
	case req.GetValidateOnly() && req.GetConfirm() != "":
		return tenant.QuarantineFilter{}, invalid("confirm", "is empty with validate_only")
	case !req.GetValidateOnly() && req.GetConfirm() == "":
		return tenant.QuarantineFilter{}, invalid("confirm", "is the confirm token of a preview (validate_only) of the same filter, decision and reason")
	case len(req.GetConfirm()) > maxDecideConfirm:
		return tenant.QuarantineFilter{}, invalid("confirm", "is at most 256 bytes")
	}
	fl := req.GetFilter()
	if fl == nil {
		fl = &v1.ListQuarantinedFilesRequest{}
	}
	if fl.GetTenant() != "" || fl.GetState() != v1.QuarantineState_QUARANTINE_STATE_UNSPECIFIED || fl.GetPageSize() != 0 || fl.GetPageToken() != "" {
		return tenant.QuarantineFilter{}, invalid("filter", "leaves tenant, state, page_size and page_token empty: only held files are decided, and the server pages itself")
	}
	f, err := quarantineFilter(fl)
	if err != nil {
		return f, fieldOf("filter", err)
	}
	f.State = tenant.QuarantineHeld
	return f, nil
}

// DecideQuarantinedFiles previews, or with a confirm token decides, a
// release or a reject of the held files a filter matches, at most
// maxDecide a call.
func (s quarantineService) DecideQuarantinedFiles(ctx context.Context, req *v1.DecideQuarantinedFilesRequest) (*v1.DecideQuarantinedFilesResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.QuarantineServiceDecideQuarantinedFilesProcedure)
	if err != nil {
		return nil, err
	}
	details := decideDetails(req)
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), details)
	if err != nil {
		return nil, err
	}
	filter, err := checkDecide(req)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	files, next, err := p.ListQuarantined(ctx, filter, master.Page{Limit: maxDecide})
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	ids := make([]string, 0, len(files))
	for _, f := range files {
		ids = append(ids, f.ID)
	}
	token, err := c.decideToken(req.GetTenant(), req.GetDecision(), req.GetReason(), ids)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	out := &v1.DecideQuarantinedFilesResponse{Files: int64(len(ids)), More: next != ""}
	details[detailDecideFiles] = strconv.Itoa(len(ids))
	if req.GetValidateOnly() {
		out.Confirm = token
		c.record(d, st, master.OutcomeDone, "", access.Facts{Details: details})
		return out, nil
	}
	if !hmac.Equal([]byte(token), []byte(req.GetConfirm())) {
		return nil, c.failIn(d, st, precondition("the confirm token is not one this server's preview of this decision gave, or the held files the filter matches changed since: preview again"))
	}
	if len(ids) == 0 {
		c.record(d, st, master.OutcomeDone, "", access.Facts{Details: details})
		return out, nil
	}
	sum := sha256.Sum256([]byte(strings.Join(slices.Sorted(slices.Values(ids)), ",")))
	for _, f := range files {
		fd := map[string]string{detailDecision: details[detailDecision], detailDecideFiles: details[detailDecideFiles], detailFilesSHA256: hex.EncodeToString(sum[:])}
		var err error
		if req.GetDecision() == v1.QuarantineDecision_QUARANTINE_DECISION_RELEASE {
			err = s.releaseOne(ctx, d, p, req.GetTenant(), f, req.GetReason(), fd)
		} else {
			err = s.rejectOne(ctx, d, p, req.GetTenant(), f, req.GetReason(), fd)
		}
		switch k := fault.KindOf(err); {
		case err == nil:
			out.Decided++
		case k == fault.Precondition || k == fault.NotFound || k == fault.Conflict:
			out.Failures = append(out.Failures, &v1.QuarantineDecideFailure{Id: f.ID, Message: fault.Message(err)})
		default:
			// A database that does not answer stops the call; what was
			// decided stays decided, and a new preview counts the rest.
			return nil, c.failIn(d, st, err)
		}
	}
	return out, nil
}

// releaseOne releases one held file of a decision, as it is, through the
// receiver it came to, with its own entry in the release's transaction.
func (s quarantineService) releaseOne(ctx context.Context, d access.Decision, p tenant.Pipeline, tenantName string, f tenant.QuarantinedFile,
	reason string, details map[string]string) error {
	c := s.c
	receptionID := c.newID()
	if master.ValidateID("reception id", receptionID) != nil {
		return fault.New(fault.Internal, "api: the id source made a reception id that is not valid")
	}
	details[detailReceiver] = f.Receiver
	_, err := c.incoming.Release(ctx, tenantName, p, tenant.Release{ID: f.ID, Mode: tenant.ReleaseAsIs, ReceptionID: receptionID, Reason: reason,
		Now: c.now()}, changeEntry(d, access.Facts{Object: f.ID, Details: details}), c.roleGuard(d, master.RoleOperator))
	return err
}

// rejectOne rejects one held file of a decision with its own entry, then
// hands the removal of its bytes to the reception pipeline, as
// RejectQuarantinedFile does.
func (s quarantineService) rejectOne(ctx context.Context, d access.Decision, p tenant.Pipeline, tenantName string, f tenant.QuarantinedFile,
	reason string, details map[string]string) error {
	c := s.c
	if _, err := p.RejectQuarantined(ctx, f.ID, reason, c.now(), changeEntry(d, access.Facts{Object: f.ID, Details: details}),
		c.roleGuard(d, master.RoleOperator)); err != nil {
		return err
	}
	if f.Incoming != "" {
		if err := c.incoming.RemoveRejected(ctx, tenantName, f.ID, f.Incoming); err != nil {
			c.log.Warn("api: a rejected file's bytes were not removed yet", "file", f.ID, "error", fault.Message(err))
		}
	}
	return nil
}
