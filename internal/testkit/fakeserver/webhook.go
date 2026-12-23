// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"encoding/base64"
	"slices"
	"strconv"
	"strings"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// webhooks is what the fake keeps for WebhookService: the webhooks made, by
// tenant and name, and how many secrets it made. Only the flows are
// exercised (a secret shown once, a list, a pause, a skip from the place
// read), not the server's rules, which the API's own tests hold.
type webhooks struct {
	made    map[string]*v1.Webhook
	secrets int
	// etags counts the changes, so each webhook's etag differs after each;
	// keys holds the idempotency keys already answered, by the name made.
	etags int
	keys  map[string]string
}

// webhookHandler is the fake's WebhookService.
type webhookHandler struct {
	nopacsv1connect.UnimplementedWebhookServiceHandler
	s *Server
}

var _ nopacsv1connect.WebhookServiceHandler = webhookHandler{}

// registerWebhooks adds the fake's WebhookService.
func (s *Server) registerWebhooks(srv *connect.Server) {
	nopacsv1connect.RegisterWebhookServiceHandler(srv, webhookHandler{s: s})
}

// FakeWebhookCursor is the place in the feed a webhook the fake makes
// starts at; a skip moves it to FakeWebhookCursor and "+1" for each event.
const FakeWebhookCursor = "cursor-0"

// newWebhookSecret returns the next secret the fake shows, a distinct one each
// time, in the form of a real one.
func (s *Server) newWebhookSecret() string {
	s.hooks.secrets++
	b := make([]byte, 32)
	for i := range b {
		b[i] = byte(s.hooks.secrets % 256) //nolint:gosec // G115: 0 to 255.
	}
	return "whsec_" + base64.StdEncoding.EncodeToString(b)
}

// webhook returns the tenant's webhook of that name, or NotFound. The
// caller holds s.mu.
func (s *Server) webhook(tenant, name string) (*v1.Webhook, error) {
	w, ok := s.hooks.made[key(tenant, name)]
	if !ok {
		return nil, fault.New(fault.NotFound, "the tenant has no webhook with this name")
	}
	return w, nil
}

// beginHook takes the lock for a tenant's webhooks, or for the
// installation's own when the tenant is empty, as the contract names them.
func (s *Server) beginHook(tenant string) error {
	if tenant == "" {
		s.mu.Lock()
		s.arch.ensure()
		return nil
	}
	return s.begin(tenant)
}

// beginWebhookChange takes the lock and refuses a masked key, as the server
// refuses it every change of a webhook.
func (s *Server) beginWebhookChange(tenant string) error {
	if err := s.beginHook(tenant); err != nil {
		return err
	}
	if s.hooks.made == nil {
		s.hooks.made = map[string]*v1.Webhook{}
	}
	return s.refuseMasked(messageMaskedDestination)
}

// CreateWebhook makes a webhook, active at FakeWebhookCursor, and answers
// its secret.
func (h webhookHandler) CreateWebhook(_ context.Context, req *v1.CreateWebhookRequest) (*v1.CreateWebhookResponse, error) {
	s := h.s
	err := s.beginWebhookChange(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := itemOK("name", req.GetName()); err != nil {
		return nil, err
	}
	if len(req.GetEventTypes()) > 16 {
		return nil, fault.New(fault.Invalid, "event_types: a webhook takes at most 16 types")
	}
	if idem := req.GetIdempotencyKey(); idem != "" && !req.GetValidateOnly() {
		if name, ok := s.hooks.keys[key(req.GetTenant(), idem)]; ok {
			if w, ok := s.hooks.made[key(req.GetTenant(), name)]; ok {
				return &v1.CreateWebhookResponse{Webhook: proto.CloneOf(w)}, nil
			}
		}
	}
	if _, ok := s.hooks.made[key(req.GetTenant(), req.GetName())]; ok {
		return nil, fault.New(fault.Conflict, "the tenant has a webhook named "+req.GetName())
	}
	if req.GetTenant() == "" && (req.GetAllowIdentified() || req.GetFormat() == v1.WebhookFormat_WEBHOOK_FORMAT_FHIR_IMAGINGSTUDY) {
		return nil, fault.New(fault.Invalid, "the installation's webhooks deliver event JSON only, never marked allow_identified")
	}
	now := timestamppb.New(s.now())
	w := &v1.Webhook{Name: req.GetName(), Url: req.GetUrl(), EventTypes: req.GetEventTypes(), State: v1.WebhookState_WEBHOOK_STATE_ACTIVE,
		History: "history-1", Cursor: FakeWebhookCursor, SecretVersions: []*v1.WebhookSecretVersion{{Version: 1}}, CreateTime: now, UpdateTime: now,
		Format: req.GetFormat(), Mode: req.GetMode(), AllowIdentified: req.GetAllowIdentified(), CredentialSet: req.GetCredential() != ""}
	// Unspecified is answered as what it is read as, as the contract says.
	if w.Format == v1.WebhookFormat_WEBHOOK_FORMAT_UNSPECIFIED {
		w.Format = v1.WebhookFormat_WEBHOOK_FORMAT_EVENT_JSON
	}
	if w.Mode == v1.WebhookMode_WEBHOOK_MODE_UNSPECIFIED {
		w.Mode = v1.WebhookMode_WEBHOOK_MODE_NOTIFY
	}
	s.stampHook(w)
	if req.GetValidateOnly() {
		return &v1.CreateWebhookResponse{Webhook: proto.CloneOf(w), Test: hookTest(w.GetUrl())}, nil
	}
	s.hooks.made[key(req.GetTenant(), req.GetName())] = w
	if idem := req.GetIdempotencyKey(); idem != "" {
		if s.hooks.keys == nil {
			s.hooks.keys = map[string]string{}
		}
		s.hooks.keys[key(req.GetTenant(), idem)] = req.GetName()
	}
	return &v1.CreateWebhookResponse{Webhook: proto.CloneOf(w), Secret: s.newWebhookSecret()}, nil
}

// GetWebhook answers one webhook.
func (h webhookHandler) GetWebhook(_ context.Context, req *v1.GetWebhookRequest) (*v1.GetWebhookResponse, error) {
	s := h.s
	err := s.beginHook(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	w, err := s.webhook(req.GetTenant(), req.GetName())
	if err != nil {
		return nil, err
	}
	return &v1.GetWebhookResponse{Webhook: proto.CloneOf(w)}, nil
}

// ListWebhooks answers every webhook of the tenant, ordered by name, in one
// page.
func (h webhookHandler) ListWebhooks(_ context.Context, req *v1.ListWebhooksRequest) (*v1.ListWebhooksResponse, error) {
	s := h.s
	err := s.beginHook(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	var out []*v1.Webhook
	for k, w := range s.hooks.made {
		if k == key(req.GetTenant(), w.GetName()) {
			out = append(out, proto.CloneOf(w))
		}
	}
	slices.SortFunc(out, func(a, b *v1.Webhook) int {
		if a.GetName() < b.GetName() {
			return -1
		}
		return 1
	})
	return &v1.ListWebhooksResponse{Webhooks: out}, nil
}

// UpdateWebhook sets the URL or the types the mask names.
func (h webhookHandler) UpdateWebhook(_ context.Context, req *v1.UpdateWebhookRequest) (*v1.UpdateWebhookResponse, error) {
	s := h.s
	err := s.beginWebhookChange(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	cur, err := s.webhook(req.GetTenant(), req.GetWebhook().GetName())
	if err != nil {
		return nil, err
	}
	if e := req.GetEtag(); e != "" && e != cur.GetEtag() {
		return nil, tenant.StaleETag("webhook")
	}
	w := cur
	if req.GetValidateOnly() {
		w = proto.CloneOf(cur)
	}
	if len(req.GetWebhook().GetEventTypes()) > 16 {
		return nil, fault.New(fault.Invalid, "event_types: a webhook takes at most 16 types")
	}
	for _, p := range req.GetUpdateMask().GetPaths() {
		switch p {
		case "url":
			w.Url = req.GetWebhook().GetUrl()
		case "event_types":
			w.EventTypes = req.GetWebhook().GetEventTypes()
		case "format":
			w.Format = req.GetWebhook().GetFormat()
		case "mode":
			w.Mode = req.GetWebhook().GetMode()
			if w.Mode != v1.WebhookMode_WEBHOOK_MODE_FHIR_SERVER {
				w.CredentialSet = false
			}
		case "allow_identified":
			w.AllowIdentified = req.GetWebhook().GetAllowIdentified()
		case "credential":
			w.CredentialSet = req.GetWebhook().GetCredential() != ""
		default:
			return nil, fault.New(fault.Invalid, "update_mask: "+strconv.Quote(p)+" names no field that can be changed")
		}
	}
	s.stampHook(w)
	if req.GetValidateOnly() {
		return &v1.UpdateWebhookResponse{Webhook: proto.CloneOf(w), Test: hookTest(w.GetUrl())}, nil
	}
	return &v1.UpdateWebhookResponse{Webhook: proto.CloneOf(w)}, nil
}

// stampHook gives a webhook a new etag, as every change of one does. The
// caller holds s.mu.
func (s *Server) stampHook(w *v1.Webhook) {
	s.hooks.etags++
	w.Etag = "hook-etag-" + strconv.Itoa(s.hooks.etags)
}

// AddWebhook makes a webhook of a tenant (the installation's when tenant is
// empty) as if it were made through the API, active at FakeWebhookCursor and
// with no secret answered, for a test that opens one.
func (s *Server) AddWebhook(tenant, name, url string, types ...v1.EventType) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hooks.made == nil {
		s.hooks.made = map[string]*v1.Webhook{}
	}
	now := timestamppb.New(s.now())
	w := &v1.Webhook{Name: name, Url: url, EventTypes: types, State: v1.WebhookState_WEBHOOK_STATE_ACTIVE, History: "history-1",
		Cursor: FakeWebhookCursor, SecretVersions: []*v1.WebhookSecretVersion{{Version: 1}}, CreateTime: now, UpdateTime: now,
		Format: v1.WebhookFormat_WEBHOOK_FORMAT_EVENT_JSON, Mode: v1.WebhookMode_WEBHOOK_MODE_NOTIFY}
	s.stampHook(w)
	s.hooks.made[key(tenant, name)] = w
}

// DeleteWebhook removes a webhook.
func (h webhookHandler) DeleteWebhook(_ context.Context, req *v1.DeleteWebhookRequest) (*v1.DeleteWebhookResponse, error) {
	s := h.s
	err := s.beginWebhookChange(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	w, err := s.webhook(req.GetTenant(), req.GetName())
	if err != nil {
		return nil, err
	}
	delete(s.hooks.made, key(req.GetTenant(), req.GetName()))
	return &v1.DeleteWebhookResponse{Webhook: w}, nil
}

// RotateWebhookSecret adds a secret version and answers the new secret.
func (h webhookHandler) RotateWebhookSecret(_ context.Context, req *v1.RotateWebhookSecretRequest) (*v1.RotateWebhookSecretResponse, error) {
	s := h.s
	err := s.beginWebhookChange(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	w, err := s.webhook(req.GetTenant(), req.GetName())
	if err != nil {
		return nil, err
	}
	overlap := 24 * time.Hour
	if req.GetOverlap() != nil {
		overlap = req.GetOverlap().AsDuration()
	}
	prev := w.GetSecretVersions()[0]
	prev.NotAfterTime = timestamppb.New(s.now().Add(overlap))
	w.SecretVersions = []*v1.WebhookSecretVersion{{Version: prev.GetVersion() + 1}, prev}
	return &v1.RotateWebhookSecretResponse{Webhook: proto.CloneOf(w), Secret: s.newWebhookSecret()}, nil
}

// PauseWebhook pauses an active webhook.
func (h webhookHandler) PauseWebhook(_ context.Context, req *v1.PauseWebhookRequest) (*v1.PauseWebhookResponse, error) {
	s := h.s
	err := s.beginWebhookChange(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	w, err := s.webhook(req.GetTenant(), req.GetName())
	if err != nil {
		return nil, err
	}
	if w.GetState() == v1.WebhookState_WEBHOOK_STATE_ACTIVE {
		w.State, w.Reason = v1.WebhookState_WEBHOOK_STATE_PAUSED, v1.WebhookReason_WEBHOOK_REASON_REQUESTED
	}
	return &v1.PauseWebhookResponse{Webhook: proto.CloneOf(w)}, nil
}

// ResumeWebhook makes a webhook active; from now moves its place.
func (h webhookHandler) ResumeWebhook(_ context.Context, req *v1.ResumeWebhookRequest) (*v1.ResumeWebhookResponse, error) {
	s := h.s
	err := s.beginWebhookChange(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	w, err := s.webhook(req.GetTenant(), req.GetName())
	if err != nil {
		return nil, err
	}
	if w.GetState() == v1.WebhookState_WEBHOOK_STATE_EXPIRED && !req.GetFromNow() {
		return nil, fault.New(fault.Precondition, "the webhook's place in the feed is past what the feed keeps; resume it from now")
	}
	if req.GetFromNow() {
		w.Cursor = "cursor-now"
	}
	w.State, w.Reason, w.Attempt, w.ConsecutiveFailures = v1.WebhookState_WEBHOOK_STATE_ACTIVE, v1.WebhookReason_WEBHOOK_REASON_UNSPECIFIED, 0, 0
	return &v1.ResumeWebhookResponse{Webhook: proto.CloneOf(w)}, nil
}

// SkipWebhookEvent moves a webhook from the place given past one event of
// type study_settled.
func (h webhookHandler) SkipWebhookEvent(_ context.Context, req *v1.SkipWebhookEventRequest) (*v1.SkipWebhookEventResponse, error) {
	s := h.s
	err := s.beginWebhookChange(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	w, err := s.webhook(req.GetTenant(), req.GetName())
	if err != nil {
		return nil, err
	}
	if req.GetCursor() == "" {
		return nil, fault.New(fault.Invalid, "cursor: is required")
	}
	if req.GetCursor() != w.GetCursor() {
		return nil, fault.New(fault.Precondition, "the webhook's place in the feed is not the cursor given: it moved since it was read; read it again")
	}
	w.Cursor += "+1"
	return &v1.SkipWebhookEventResponse{Webhook: proto.CloneOf(w), SkippedType: v1.EventType_EVENT_TYPE_STUDY_SETTLED, SkippedCursor: w.GetCursor()}, nil
}

// TestWebhook answers a delivery taken with 204, unless the webhook's URL
// says "refuses", which is answered 500.
func (h webhookHandler) TestWebhook(_ context.Context, req *v1.TestWebhookRequest) (*v1.TestWebhookResponse, error) {
	s := h.s
	err := s.beginWebhookChange(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	w, err := s.webhook(req.GetTenant(), req.GetName())
	if err != nil {
		return nil, err
	}
	return hookTest(w.GetUrl()), nil
}

// hookTest is the fake's test delivery to a URL: taken with 204, unless the
// URL says "refuses" (answered 500), "closed" (a refused connection) or
// "silent" (no answer in time), or "forbidden" (a destination the
// installation's rules do not allow); "closed" and "silent" are answered
// unreachable, "forbidden" as a refused destination.
func hookTest(url string) *v1.TestWebhookResponse {
	res := &v1.TestWebhookResponse{Delivered: true, Code: 204, Phrase: "delivered", Duration: durationpb.New(12 * time.Millisecond), WebhookId: "evt_test"}
	if strings.Contains(url, "refuses") {
		res.Delivered, res.Code, res.Phrase = false, 500, "the endpoint answered an error"
	}
	if strings.Contains(url, "closed") {
		res.Delivered, res.Code, res.Unreachable = false, 0, true
		res.Phrase = "the endpoint refused the connection: nothing accepts connections at that address and port"
	}
	if strings.Contains(url, "forbidden") {
		res.Delivered, res.Code, res.DestinationRefused = false, 0, true
		res.Phrase = "the host resolves to no address webhook.destinations allows"
	}
	if strings.Contains(url, "silent") {
		res.Delivered, res.Code, res.Unreachable = false, 0, true
		res.Phrase = "the endpoint could not be reached in time"
	}
	return res
}

// ListWebhookDeliveries answers a delivery log of two attempts at the
// webhook's place, newest first: a delivery after a failure, or, for a URL
// that says "refuses", two failures.
func (h webhookHandler) ListWebhookDeliveries(_ context.Context, req *v1.ListWebhookDeliveriesRequest) (*v1.ListWebhookDeliveriesResponse, error) {
	s := h.s
	err := s.beginHook(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	w, err := s.webhook(req.GetTenant(), req.GetName())
	if err != nil {
		return nil, err
	}
	now := s.now()
	newest := &v1.WebhookDelivery{AttemptTime: timestamppb.New(now), Code: 204, Phrase: "delivered", Latency: durationpb.New(31 * time.Millisecond),
		EventCursor: w.GetCursor(), WebhookId: "evt_fakewebhookid00000000000a"}
	if strings.Contains(w.GetUrl(), "refuses") {
		newest.Code, newest.Phrase = 500, "the endpoint answered an error"
	}
	older := &v1.WebhookDelivery{AttemptTime: timestamppb.New(now.Add(-5 * time.Second)), Phrase: "the endpoint could not be reached in time",
		Latency: durationpb.New(10 * time.Second), EventCursor: w.GetCursor(), WebhookId: "evt_fakewebhookid00000000000a"}
	return &v1.ListWebhookDeliveriesResponse{Deliveries: []*v1.WebhookDelivery{newest, older}}, nil
}
