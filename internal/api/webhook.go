// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/events"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The audit details a webhook's requests record.
const (
	// detailFromNow is whether a resume starts from the feed's place now.
	detailFromNow = "from_now"
	// detailDelivered is whether a test delivery was answered 2xx.
	detailDelivered = "delivered"
	// detailEventTypes are the event types a request names.
	detailEventTypes = "event_types"
)

// webhookService is WebhookService: a tenant's webhooks, kept in its store,
// toward the destinations the installation allows. Delivering them is the
// part of the server that delivers (WebhookDeliveries); a handler stores
// what it is to do and tells it.
type webhookService struct{ c *core }

var _ nopacsv1connect.WebhookServiceHandler = webhookService{}

// feedName is the name the feed of a webhook request's scope is woken
// under: the tenant's, or the installation's (events.InstallationFeed).
func feedName(tenantName string) string {
	if tenantName == "" {
		return events.InstallationFeed
	}
	return tenantName
}

// newWebhookSecret makes a secret and seals it for version of the
// webhook's row (place.WebhookSecretContext); a decision on the
// installation names no tenant, so its secret is sealed for the
// installation's webhooks.
func (c *core) newWebhookSecret(d access.Decision, name string, version int) (secret.WebhookSecret, []byte, error) {
	sec, err := secret.MakeWebhookSecret()
	if err != nil {
		return secret.WebhookSecret{}, nil, err
	}
	ref, _ := d.Tenant()
	sealed, err := place.SealWebhookSecret(c.keys, ref.ID, name, version, sec)
	if err != nil {
		return secret.WebhookSecret{}, nil, err
	}
	return sec, sealed, nil
}

// CreateWebhook makes a webhook at the feed's place now, toward a URL the
// installation allows, with a secret sealed for its row and answered once.
func (s webhookService) CreateWebhook(ctx context.Context, req *v1.CreateWebhookRequest) (*v1.CreateWebhookResponse, error) {
	return racing(ctx, req.GetIdempotencyKey(), req, s.serveCreateWebhook)
}

// serveCreateWebhook serves CreateWebhook once; racing serves it again after a
// race lost to another request with its idempotency key.
func (s webhookService) serveCreateWebhook(ctx context.Context, req *v1.CreateWebhookRequest) (*v1.CreateWebhookResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.WebhookServiceCreateWebhookProcedure)
	if err != nil {
		return nil, err
	}
	p, st, guard, err := c.webhookScope(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	// The mark is judged before the request is validated, so a caller who
	// may not set it learns nothing from the shape of its request.
	if req.GetAllowIdentified() {
		if guard, err = c.webhookMarkGuard(d, req.GetTenant(), messageWebhookMarkNotAdmin); err != nil {
			return nil, c.webhookMarkRefused(d, st, req.GetTenant(), err)
		}
	}
	// A request sent again with its idempotency key is answered the webhook
	// the first made, without its secret: that was answered once and is
	// not kept to be shown again.
	var first string
	if d, first, err = c.keyedCreate(ctx, d, st, req, req.GetIdempotencyKey(), req.GetValidateOnly()); err != nil {
		return nil, c.failIn(d, st, err)
	} else if first != "" {
		out, err := lookupWebhook(ctx, p, req.GetTenant(), first)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		c.record(d, st, master.OutcomeDone, "", repeatFacts(first))
		return &v1.CreateWebhookResponse{Webhook: webhookFor(d, out)}, nil
	}
	if err := webhookName("name", req.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if _, err := tenant.ParseWebhookURL(req.GetUrl()); err != nil {
		return nil, c.failIn(d, st, fieldOf("url", err))
	}
	types, err := webhookTypes("event_types", req.GetEventTypes())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	format, err := webhookFormatOf("format", req.GetFormat())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	mode, err := webhookModeOf("mode", req.GetMode())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := installationWebhookFormat(req.GetTenant(), format, mode, req.GetAllowIdentified()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	credential, err := c.sealWebhookCredential(d, "credential", req.GetName(), req.GetCredential())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := tenant.ValidateWebhookDelivery(req.GetUrl(), types, format, mode, credential); err != nil {
		return nil, c.failIn(d, st, err)
	}
	// The read lock of where data may go, so a change of
	// webhook.destinations that would take this URL away waits for the
	// webhook, and then finds it (settings_rules.go).
	c.places.RLock()
	release := runlockOnce(&c.places)
	defer release()
	if err := c.allowWebhook(ctx, "url", req.GetUrl()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if req.GetValidateOnly() {
		return s.validateCreate(ctx, d, p, st, guard, req, types, format, mode, credential, release)
	}
	cursor, err := p.EventCursor(ctx)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	sec, sealed, err := c.newWebhookSecret(d, req.GetName(), 1)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := p.AddWebhook(ctx, tenant.NewWebhook{Name: req.GetName(), URL: req.GetUrl(), EventTypes: types, Format: format, Mode: mode,
		SealedCredential: credential, AllowIdentified: req.GetAllowIdentified(), Cursor: cursor, Sealed: sealed, Now: c.now()},
		changeEntry(d, urlDigestFacts(c.auditURLDigest(req.GetUrl()))), guard)
	if err != nil {
		return nil, c.failIn(d, st, webhookAddError(err, req.GetTenant(), req.GetName()))
	}
	c.webhooks.WebhooksChanged(req.GetTenant())
	return &v1.CreateWebhookResponse{Webhook: webhookFor(d, out), Secret: sec.Text()}, nil
}

// validateCreate ends a CreateWebhook asked with validate_only: the store
// checks the webhook in, as the add would, and undoes it (validating); the
// installation's webhooks, whose store takes no Guard, are checked for a
// name held instead. Then one test delivery is made to it, signed with a
// secret made for it alone, and answered; no secret is.
func (s webhookService) validateCreate(ctx context.Context, d access.Decision, p webhookHost, st tenant.Store, guard tenant.Guard,
	req *v1.CreateWebhookRequest, types []tenant.EventType, format tenant.WebhookFormat, mode tenant.WebhookMode, credential []byte,
	release func()) (*v1.CreateWebhookResponse, error) {
	c := s.c
	if guard == nil {
		if _, err := lookupWebhook(ctx, p, req.GetTenant(), req.GetName()); err == nil {
			return nil, c.failIn(d, st, fault.New(fault.Conflict, "the installation has a webhook named "+req.GetName()))
		} else if fault.KindOf(err) != fault.NotFound {
			return nil, c.failIn(d, st, err)
		}
	} else {
		cursor, err := p.EventCursor(ctx)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		// A secret is sealed for the check alone, as the add seals one; it
		// is dropped with the undone change and never answered.
		_, sealed, err := c.newWebhookSecret(d, req.GetName(), 1)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		_, err = p.AddWebhook(ctx, tenant.NewWebhook{Name: req.GetName(), URL: req.GetUrl(), EventTypes: types, Format: format, Mode: mode,
			SealedCredential: credential, AllowIdentified: req.GetAllowIdentified(), Cursor: cursor, Sealed: sealed, Now: c.now()},
			changeEntry(d, urlDigestFacts(c.auditURLDigest(req.GetUrl()))), validating(guard))
		if err = checked(err); err != nil {
			return nil, c.failIn(d, st, webhookAddError(err, req.GetTenant(), req.GetName()))
		}
	}
	w := tenant.Webhook{Name: req.GetName(), URL: req.GetUrl(), EventTypes: types, Format: format, Mode: mode,
		SealedCredential: credential, AllowIdentified: req.GetAllowIdentified()}
	// The endpoint may take the call's deadline to answer: the lock of
	// where data may go is not held through it.
	release()
	test, err := c.testCandidateWebhook(ctx, req.GetTenant(), w, true)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	facts := validatedFacts(c.webhookDestination(req.GetUrl()), test.GetDelivered())
	facts.Details[detailDelivered] = strconv.FormatBool(test.GetDelivered())
	c.recordValidated(d, st, facts)
	return &v1.CreateWebhookResponse{Webhook: webhookFor(d, w), Test: test}, nil
}

// webhookDestination returns the audit details of a test delivery to url:
// where it went, as a change records a webhook's URL (its origin and a
// keyed digest of the rest, auditURL), never a token the URL may hold.
func (c *core) webhookDestination(url string) map[string]string {
	return map[string]string{"url": c.auditURL(url)}
}

// testCandidateWebhook makes one test delivery to a webhook not saved and
// answers it as TestWebhook does.
func (c *core) testCandidateWebhook(ctx context.Context, tenantName string, w tenant.Webhook, fresh bool) (*v1.TestWebhookResponse, error) {
	res, err := c.webhooks.TestCandidate(ctx, tenantName, w, fresh)
	if err != nil {
		return nil, err
	}
	return &v1.TestWebhookResponse{Delivered: res.Delivered, Code: int32(res.Code), Phrase: res.Phrase, //nolint:gosec // G115: an HTTP status is below 1000.
		Duration: durationpb.New(res.Duration), WebhookId: res.ID, Unreachable: res.Unreachable, DestinationRefused: res.Refused}, nil
}

// GetWebhook answers one webhook of a tenant, never its secret.
func (s webhookService) GetWebhook(ctx context.Context, req *v1.GetWebhookRequest) (*v1.GetWebhookResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.WebhookServiceGetWebhookProcedure)
	if err != nil {
		return nil, err
	}
	p, st, _, err := c.webhookScope(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := webhookName("name", req.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := lookupWebhook(ctx, p, req.GetTenant(), req.GetName())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.done(d, st)
	return &v1.GetWebhookResponse{Webhook: webhookFor(d, out)}, nil
}

// ListWebhooks answers a page of a tenant's webhooks, ordered by name.
func (s webhookService) ListWebhooks(ctx context.Context, req *v1.ListWebhooksRequest) (*v1.ListWebhooksResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.WebhookServiceListWebhooksProcedure)
	if err != nil {
		return nil, err
	}
	p, st, _, err := c.webhookScope(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	items, next, err := p.ListWebhooks(ctx, page)
	if err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	c.done(d, st)
	out := &v1.ListWebhooksResponse{Webhooks: make([]*v1.Webhook, 0, len(items)), NextPageToken: next}
	for _, it := range items {
		out.Webhooks = append(out.Webhooks, webhookFor(d, it))
	}
	return out, nil
}

// UpdateWebhook changes the URL or the event types of a webhook, under the
// rules CreateWebhook applies to them.
func (s webhookService) UpdateWebhook(ctx context.Context, req *v1.UpdateWebhookRequest) (*v1.UpdateWebhookResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.WebhookServiceUpdateWebhookProcedure)
	if err != nil {
		return nil, err
	}
	p, st, guard, err := c.webhookScope(ctx, d, req.GetTenant(), maskDetails(req.GetUpdateMask().GetPaths()))
	if err != nil {
		return nil, err
	}
	in := req.GetWebhook()
	if in == nil {
		return nil, c.failIn(d, st, invalid("webhook", "is required: its name names the webhook to change"))
	}
	if err := webhookName("webhook.name", in.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	paths, err := webhookMask.paths(req.GetUpdateMask())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if slices.Contains(paths, string(tenant.WebhookFieldAllowIdentified)) {
		if guard, err = c.webhookMarkGuard(d, req.GetTenant(), messageWebhookMarkNotAdmin); err != nil {
			return nil, c.webhookMarkRefused(d, st, req.GetTenant(), err)
		}
	}
	change := tenant.WebhookChange{Name: in.GetName(), Now: c.now()}
	// A change with IfUpdated set is made only while the stored webhook has
	// it (tenant.WebhookChange.Apply), in the store's transaction.
	if change.IfUpdated, err = etagTime(req.GetEtag()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	for _, path := range paths {
		f := tenant.WebhookField(path)
		change.Fields = append(change.Fields, f)
		switch f {
		case tenant.WebhookFieldURL:
			if _, err := tenant.ParseWebhookURL(in.GetUrl()); err != nil {
				return nil, c.failIn(d, st, fieldOf("webhook.url", err))
			}
			change.URL = in.GetUrl()
		case tenant.WebhookFieldEventTypes:
			if change.EventTypes, err = webhookTypes("webhook.event_types", in.GetEventTypes()); err != nil {
				return nil, c.failIn(d, st, err)
			}
		case tenant.WebhookFieldFormat:
			if change.Format, err = webhookFormatOf("webhook.format", in.GetFormat()); err != nil {
				return nil, c.failIn(d, st, err)
			}
		case tenant.WebhookFieldMode:
			if change.Mode, err = webhookModeOf("webhook.mode", in.GetMode()); err != nil {
				return nil, c.failIn(d, st, err)
			}
		case tenant.WebhookFieldCredential:
			if change.SealedCredential, err = c.sealWebhookCredential(d, "webhook.credential", in.GetName(), in.GetCredential()); err != nil {
				return nil, c.failIn(d, st, err)
			}
		case tenant.WebhookFieldAllowIdentified:
			change.AllowIdentified = in.GetAllowIdentified()
		}
	}
	c.places.RLock()
	releasePlaces := runlockOnce(&c.places)
	defer releasePlaces()
	if change.URL != "" {
		if err := c.allowWebhook(ctx, "webhook.url", change.URL); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	c.before.Lock()
	beforeHeld := true
	releaseBefore := func() {
		if beforeHeld {
			beforeHeld = false
			c.before.Unlock()
		}
	}
	defer releaseBefore()
	stored, err := lookupWebhook(ctx, p, req.GetTenant(), in.GetName())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if stored.AllowIdentified && change.URL != "" && change.URL != stored.URL {
		// Where a marked webhook sends is the mark's, as for a sender.
		if guard, err = c.webhookMarkGuard(d, req.GetTenant(), messageWebhookRedirectNotAdmin); err != nil {
			return nil, c.webhookMarkRefused(d, st, req.GetTenant(), err)
		}
	}
	after, err := change.Apply(stored)
	if err != nil {
		return nil, c.failIn(d, st, fieldOf("webhook", err))
	}
	if err := installationWebhookFormat(req.GetTenant(), after.Format, after.Mode, after.AllowIdentified); err != nil {
		return nil, c.failIn(d, st, err)
	}
	// A URL may embed a token in its path or query: the entry keeps its
	// origin and a keyed digest of the rest (auditURL).
	bm, am := webhookMessage(stored), webhookMessage(after)
	bm.Url, am.Url = c.auditURL(bm.GetUrl()), c.auditURL(am.GetUrl())
	facts := access.Facts{Details: changeDetails(req.GetUpdateMask().GetPaths(), nil, changesOf(bm, am, in, paths))}
	if req.GetValidateOnly() {
		// The store checks the change and undoes it; the installation's
		// webhooks take no Guard, and their change was checked above.
		if guard != nil {
			if _, err := p.SetWebhook(ctx, change, changeEntry(d, facts), validating(guard)); checked(err) != nil {
				return nil, c.failIn(d, st, fieldOf("webhook", checked(err)))
			}
		}
		// The endpoint may take the call's deadline to answer: neither the
		// lock of the values before a change nor that of where data may go
		// is held through it.
		releaseBefore()
		releasePlaces()
		test, err := c.testCandidateWebhook(ctx, req.GetTenant(), after, false)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		details := c.webhookDestination(after.URL)
		maps.Copy(details, maskDetails(req.GetUpdateMask().GetPaths()))
		vf := validatedFacts(details, test.GetDelivered())
		vf.Details[detailDelivered] = strconv.FormatBool(test.GetDelivered())
		c.recordValidated(d, st, vf)
		return &v1.UpdateWebhookResponse{Webhook: webhookFor(d, after), Test: test}, nil
	}
	out, err := p.SetWebhook(ctx, change, changeEntry(d, facts), guard)
	if fault.KindOf(err) == fault.NotFound {
		err = fault.Wrap(fault.NotFound, err, messageNoWebhook(req.GetTenant()))
	}
	if err != nil {
		return nil, c.failIn(d, st, fieldOf("webhook", err))
	}
	c.webhooks.WebhooksChanged(req.GetTenant())
	return &v1.UpdateWebhookResponse{Webhook: webhookFor(d, out)}, nil
}

// DeleteWebhook removes a webhook and its secrets.
func (s webhookService) DeleteWebhook(ctx context.Context, req *v1.DeleteWebhookRequest) (*v1.DeleteWebhookResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.WebhookServiceDeleteWebhookProcedure)
	if err != nil {
		return nil, err
	}
	p, st, guard, err := c.webhookScope(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := webhookName("name", req.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := p.RemoveWebhook(ctx, req.GetName(), changeEntry(d, access.Facts{}), guard)
	if fault.KindOf(err) == fault.NotFound {
		err = fault.Wrap(fault.NotFound, err, messageNoWebhook(req.GetTenant()))
	}
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.webhooks.WebhooksChanged(req.GetTenant())
	return &v1.DeleteWebhookResponse{Webhook: webhookFor(d, out)}, nil
}

// RotateWebhookSecret makes the webhook's next secret, sealed for its row
// and version, and answers it once.
func (s webhookService) RotateWebhookSecret(ctx context.Context, req *v1.RotateWebhookSecretRequest) (*v1.RotateWebhookSecretResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.WebhookServiceRotateWebhookSecretProcedure)
	if err != nil {
		return nil, err
	}
	p, st, guard, err := c.webhookScope(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := webhookName("name", req.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	overlap, err := webhookOverlap(req.GetOverlap())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	stored, err := lookupWebhook(ctx, p, req.GetTenant(), req.GetName())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	version := 1
	if len(stored.Secrets) > 0 {
		version = stored.Secrets[0].Version + 1
	}
	sec, sealed, err := c.newWebhookSecret(d, req.GetName(), version)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := p.RotateWebhookSecret(ctx, tenant.WebhookRotation{Name: req.GetName(), Version: version, Sealed: sealed, Overlap: overlap,
		Now: c.now()}, changeEntry(d, access.Facts{}), guard)
	if fault.KindOf(err) == fault.NotFound {
		err = fault.Wrap(fault.NotFound, err, messageNoWebhook(req.GetTenant()))
	}
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.webhooks.WebhooksChanged(req.GetTenant())
	return &v1.RotateWebhookSecretResponse{Webhook: webhookFor(d, out), Secret: sec.Text()}, nil
}

// webhookOverlap returns a rotation's overlap: whole seconds, 0 to 7 days;
// defaultWebhookOverlap when the request names none.
func webhookOverlap(d *durationpb.Duration) (overlap time.Duration, err error) {
	if d == nil {
		return defaultWebhookOverlap, nil
	}
	if d.CheckValid() != nil || d.GetNanos() != 0 || d.GetSeconds() < 0 || d.GetSeconds() > int64(tenant.MaxWebhookOverlap/time.Second) {
		return 0, invalid("overlap", "is a whole number of seconds from 0 to 7 days")
	}
	return d.AsDuration(), nil
}

// PauseWebhook pauses an active webhook, keeping its place.
func (s webhookService) PauseWebhook(ctx context.Context, req *v1.PauseWebhookRequest) (*v1.PauseWebhookResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.WebhookServicePauseWebhookProcedure)
	if err != nil {
		return nil, err
	}
	p, st, guard, err := c.webhookScope(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := webhookName("name", req.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := p.PauseWebhook(ctx, req.GetName(), c.now(), changeEntry(d, access.Facts{}), guard)
	if fault.KindOf(err) == fault.NotFound {
		err = fault.Wrap(fault.NotFound, err, messageNoWebhook(req.GetTenant()))
	}
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.wakeFeed(feedName(req.GetTenant()))
	c.webhooks.WebhooksChanged(req.GetTenant())
	return &v1.PauseWebhookResponse{Webhook: webhookFor(d, out)}, nil
}

// ResumeWebhook makes a webhook active again, from its place or from now.
func (s webhookService) ResumeWebhook(ctx context.Context, req *v1.ResumeWebhookRequest) (*v1.ResumeWebhookResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.WebhookServiceResumeWebhookProcedure)
	if err != nil {
		return nil, err
	}
	p, st, guard, err := c.webhookScope(ctx, d, req.GetTenant(), map[string]string{detailFromNow: strconv.FormatBool(req.GetFromNow())})
	if err != nil {
		return nil, err
	}
	if err := webhookName("name", req.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	fromNow := ""
	if req.GetFromNow() {
		if fromNow, err = p.EventCursor(ctx); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	out, err := p.ResumeWebhook(ctx, req.GetName(), fromNow, c.now(), changeEntry(d, access.Facts{}), guard)
	if fault.KindOf(err) == fault.NotFound {
		err = fault.Wrap(fault.NotFound, err, messageNoWebhook(req.GetTenant()))
	}
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.wakeFeed(feedName(req.GetTenant()))
	c.webhooks.WebhooksChanged(req.GetTenant())
	return &v1.ResumeWebhookResponse{Webhook: webhookFor(d, out)}, nil
}

// SkipWebhookEvent moves a webhook past the one event it would deliver
// next, from the place the caller read.
func (s webhookService) SkipWebhookEvent(ctx context.Context, req *v1.SkipWebhookEventRequest) (*v1.SkipWebhookEventResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.WebhookServiceSkipWebhookEventProcedure)
	if err != nil {
		return nil, err
	}
	p, st, guard, err := c.webhookScope(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := webhookName("name", req.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if req.GetCursor() == "" {
		return nil, c.failIn(d, st, invalid("cursor", "is required: the webhook's place as read (Webhook.cursor)"))
	}
	feed := p
	stored, err := lookupWebhook(ctx, p, req.GetTenant(), req.GetName())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if stored.Cursor != req.GetCursor() {
		return nil, c.failIn(d, st, precondition("the webhook's place in the feed is not the cursor given: it moved since it was read; read it again"))
	}
	page, err := feed.ReadEvents(ctx, stored.Cursor, tenant.WebhookDeliveredTypes(stored), 1)
	switch {
	case errors.Is(err, tenant.ErrCursorExpired):
		return nil, c.failIn(d, st, precondition("the webhook's place is not one the feed can read from now; resume it, from now if it expired"))
	case err != nil:
		return nil, c.failIn(d, st, err)
	case len(page.Events) == 0:
		return nil, c.failIn(d, st, precondition("no event follows the webhook's place: there is nothing to skip"))
	}
	ev := page.Events[0]
	out, err := p.SkipWebhookEvent(ctx, req.GetName(), stored.Cursor, ev.Cursor, ev.Type, c.now(), changeEntry(d, access.Facts{}), guard)
	if fault.KindOf(err) == fault.NotFound {
		err = fault.Wrap(fault.NotFound, err, messageNoWebhook(req.GetTenant()))
	}
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.webhooks.WebhooksChanged(req.GetTenant())
	return &v1.SkipWebhookEventResponse{Webhook: webhookFor(d, out), SkippedCursor: ev.Cursor,
		SkippedType: v1.EventType(word("EVENT_TYPE_", string(ev.Type), v1.EventType_value))}, nil
}

// TestWebhook makes one test delivery through the part of the server that
// delivers, and answers what the endpoint said; it records nothing on the
// webhook.
func (s webhookService) TestWebhook(ctx context.Context, req *v1.TestWebhookRequest) (*v1.TestWebhookResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.WebhookServiceTestWebhookProcedure)
	if err != nil {
		return nil, err
	}
	p, st, _, err := c.webhookScope(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := webhookName("name", req.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if _, err := lookupWebhook(ctx, p, req.GetTenant(), req.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	res, err := c.webhooks.TestWebhook(ctx, req.GetTenant(), req.GetName())
	if fault.KindOf(err) == fault.NotFound {
		err = fault.Wrap(fault.NotFound, err, messageNoWebhook(req.GetTenant()))
	}
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if res.Refused {
		// The installation's rules do not allow the delivery: a state that
		// forbids the test, not an endpoint that did not answer.
		return nil, c.failIn(d, st, fault.New(fault.Precondition, res.Phrase))
	}
	if res.Unreadable {
		// The server could not read its own setting: its fault, which
		// changing the webhook does not mend and a try again may.
		return nil, c.failIn(d, st, fault.New(fault.Unavailable, res.Phrase))
	}
	c.record(d, st, master.OutcomeDone, "", access.Facts{Details: map[string]string{detailDelivered: strconv.FormatBool(res.Delivered)}})
	return &v1.TestWebhookResponse{Delivered: res.Delivered, Code: int32(res.Code), Phrase: res.Phrase, //nolint:gosec // G115: an HTTP status is below 1000.
		Duration: durationpb.New(res.Duration), WebhookId: res.ID, Unreachable: res.Unreachable}, nil
}
